package doctor

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Step is one thing that was checked for a site.
type Step struct {
	Check  string `json:"check"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Diagnosis is the result of looking at one site.
type Diagnosis struct {
	Domain string `json:"domain"`
	// Cause is the most likely reason in one sentence.
	Cause string `json:"cause"`
	// Healthy is true when nothing explains a failure.
	Healthy bool   `json:"healthy"`
	Steps   []Step `json:"checks"`
	// Status is what the site answered to the test request, 0 for no answer.
	Status int `json:"http_status"`
	// LastChange is when the config was last replaced, if a backup shows it.
	LastChange *time.Time `json:"config_changed_at,omitempty"`
}

// commonPorts are tried when an upstream refuses its configured port, because
// an app that moved to another port is a frequent cause of a 502.
var commonPorts = []string{"80", "3000", "3001", "4000", "5000", "5173", "8000", "8080", "8081", "8888", "9000"}

// probeAddrs is where the test request goes. Tests replace it.
var probeAddrs = map[string]string{"http": "127.0.0.1:80", "https": "127.0.0.1:443"}

// Diagnose follows a request from nginx to the upstream and reports the first
// thing that breaks. path is the page to ask for, "/" when empty.
func (s *Service) Diagnose(ctx context.Context, st site.Site, path string) Diagnosis {
	d := Diagnosis{Domain: st.Domain}
	step := func(check string, ok bool, format string, args ...any) bool {
		d.Steps = append(d.Steps, Step{check, ok, fmt.Sprintf(format, args...)})
		return ok
	}
	blame := func(format string, args ...any) {
		if d.Cause == "" {
			d.Cause = fmt.Sprintf(format, args...)
		}
	}
	if backups, err := s.Nginx.Backups(st.Conf); err == nil && len(backups) > 0 {
		d.LastChange = &backups[0].SavedAt
	}

	configErr := s.Nginx.Test(ctx)
	if err := configErr; err != nil {
		step("nginx config", false, "%s", apperror.Describe(err))
		blame("nginx rejects its config, so changes do not load: %s", firstError(apperror.Describe(err)))
	} else {
		step("nginx config", true, "valid")
	}
	if st.Problem != "" {
		step("site config", false, "%s: %s", st.File, st.Problem)
		blame("the config file of this site cannot be read: %s", st.Problem)
	}
	if !step("site enabled", st.Enabled, "%s", map[bool]string{true: "enabled", false: "disabled"}[st.Enabled]) {
		blame("the site is disabled, so nginx answers with its default site")
	}

	if st.Type == site.TypeProxy {
		s.checkUpstream(ctx, st, step, blame)
	}
	if st.Root != "" {
		if entries, err := os.ReadDir(st.Root); err != nil {
			step("document root", false, "%s: %v", st.Root, errors.Unwrap(err))
			blame("the document root %s cannot be read", st.Root)
		} else if len(entries) == 0 {
			step("document root", false, "%s is empty", st.Root)
			blame("the document root %s is empty", st.Root)
		} else {
			step("document root", true, "%s has %d entries", st.Root, len(entries))
		}
	}
	placeholder := false
	if st.SSL() {
		cert := s.SSL.Describe(st)
		switch {
		case cert.ExpiresAt == nil:
			step("certificate", false, "cannot read %s", cert.CertPath)
		case cert.Expired:
			step("certificate", false, "expired on %s", cert.ExpiresAt.Format(time.DateOnly))
		case cert.SelfSigned:
			// A working site with a job left to do, not a broken one.
			step("certificate", true, "self-signed placeholder, so browsers warn until a real one is issued")
			placeholder = true
		default:
			note := ""
			if cert.Imported {
				note = ", imported by hand, so nothing renews it"
			}
			step("certificate", true, "valid until %s%s", cert.ExpiresAt.Format(time.DateOnly), note)
		}
	}

	if st.Enabled {
		s.probe(ctx, st, path, &d, step, blame)
	}
	running := d.Status > 0 || s.Nginx.IsRunning()
	step("nginx process", running, "%s", map[bool]string{true: "running", false: "not running"}[running])
	// Whatever else is wrong, this comes first. A rejected config is the
	// reason nginx does not start.
	if !running && d.Status == 0 && configErr == nil {
		d.Cause = "nginx is not running"
	}
	if d.Cause == "" && d.Status > 0 {
		for _, c := range d.Steps {
			if !c.OK {
				blame("the site answers, but its %s needs attention: %s", c.Check, c.Detail)
			}
		}
	}
	if d.Cause == "" {
		for _, c := range d.Steps {
			if !c.OK {
				blame("%s: %s", c.Check, c.Detail)
			}
		}
	}
	if d.Cause == "" {
		d.Healthy = true
		d.Cause = "nothing is wrong right now; the logs show earlier errors"
		if placeholder {
			d.Cause = "the site works, but with a self-signed placeholder certificate, so browsers warn"
		}
	}
	return d
}

func (s *Service) checkUpstream(ctx context.Context, st site.Site, step func(string, bool, string, ...any) bool, blame func(string, ...any)) {
	host, port, ok := upstreamAddress(st.Upstream)
	if !ok {
		step("upstream", true, "%s is defined elsewhere in the nginx config, not tested", st.Upstream)
		return
	}
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(lookup, "ip", host)
	if err != nil {
		step("upstream name", false, "%s does not resolve", host)
		blame("the upstream host %s does not resolve: the container is stopped, renamed, or on another Docker network", host)
		return
	}
	err = dial(ctx, host, port, 2*time.Second)
	if err == nil {
		step("upstream", true, "%s:%s accepts connections", host, port)
		return
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		step("upstream", false, "%s:%s does not answer: %v", host, port, err)
		blame("%s does not answer on port %s", host, port)
		return
	}
	hint := ""
	if ips[0].IsPrivate() || ips[0].IsLoopback() {
		if open := openPorts(ctx, host, port); len(open) > 0 {
			hint = "; it does answer on port " + strings.Join(open, " and ")
		}
	}
	step("upstream", false, "%s:%s refuses connections%s", host, port, hint)
	blame("%s is up but nothing listens on port %s%s", host, port, hint)
}

// openPorts lists which common ports of host accept a connection.
func openPorts(ctx context.Context, host, except string) []string {
	open := make([]bool, len(commonPorts))
	var wg sync.WaitGroup
	for i, port := range commonPorts {
		if port == except {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			open[i] = dial(ctx, host, port, 500*time.Millisecond) == nil
		}()
	}
	wg.Wait()
	var out []string
	for i, ok := range open {
		if ok {
			out = append(out, commonPorts[i])
		}
	}
	return out
}

// probe asks the local nginx for a page of the site.
func (s *Service) probe(ctx context.Context, st site.Site, path string, d *Diagnosis, step func(string, bool, string, ...any) bool, blame func(string, ...any)) {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	scheme := "http"
	if st.SSL() {
		scheme = "https"
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, probeAddrs[scheme])
			},
			// The request never leaves this machine, and the certificate has
			// a check of its own.
			TLSClientConfig: &tls.Config{ServerName: st.Domain, InsecureSkipVerify: true}, //nolint:gosec
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+st.Domain+path, nil)
	if err != nil {
		step("test request", false, "%s is not a valid path", path)
		return
	}
	req.Header.Set("User-Agent", "gosite-doctor")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		step("test request", false, "GET %s through nginx got no answer: %v", path, errors.Unwrap(err))
		blame("nginx does not answer for this site")
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	d.Status = resp.StatusCode
	detail := fmt.Sprintf("GET %s answers %d in %d ms", path, resp.StatusCode, time.Since(start).Milliseconds())
	if to := resp.Header.Get("Location"); to != "" {
		detail += ", redirects to " + to
	}
	step("test request", resp.StatusCode < 400, "%s", detail)
	switch code := resp.StatusCode; {
	case code < 400:
	case code == http.StatusForbidden && st.Root != "" && !hasIndex(st.Root):
		blame("%s has no index file, so nginx answers 403", st.Root)
	case code == http.StatusForbidden:
		blame("the site answers 403: look for a deny or auth rule in its config, or files nginx may not read")
	case code == http.StatusNotFound:
		blame("the site answers 404 for %s", path)
	case code == http.StatusBadGateway:
		blame("nginx reaches the upstream but gets no valid HTTP answer from it")
	case code == http.StatusGatewayTimeout:
		blame("the upstream accepts connections but does not answer in time")
	case code >= 500 && st.Type == site.TypeProxy:
		blame("the app behind the proxy itself answers %d, so look at the app's own log", code)
	default:
		blame("the site answers %d", code)
	}
}

func hasIndex(root string) bool {
	found, _ := filepath.Glob(filepath.Join(root, "index.*"))
	return len(found) > 0
}

// firstError picks the line of nginx -t output that names the problem.
func firstError(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if i := strings.Index(line, "[emerg]"); i >= 0 {
			line = line[i+len("[emerg]"):]
			if _, rest, ok := strings.Cut(line, ": "); ok && strings.Contains(line[:len(line)-len(rest)], "#") {
				line = rest
			}
			return strings.TrimSpace(line)
		}
	}
	return output
}
