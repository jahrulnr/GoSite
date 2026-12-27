// Package doctor finds out what is wrong with the server or with one site. It
// only reads and probes. The command line and the MCP server share it.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/gosite/internal/control"
	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/ssl"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Finding levels.
const (
	LevelError   = "error"
	LevelWarning = "warning"
)

// Finding is one problem.
type Finding struct {
	Level   string `json:"level"`
	Check   string `json:"check"`
	Subject string `json:"subject,omitempty"`
	Message string `json:"message"`
	// Fix names the gosite command that helps, if one does.
	Fix string `json:"fix,omitempty"`
}

// Service runs the checks.
type Service struct {
	Nginx *nginx.Service
	Sites *site.Registry
	SSL   *ssl.Service
	// Server asks the running panel server for its version. Nil when the
	// caller is that server.
	Server func(context.Context) (control.Status, error)
	// Version is the version of the running binary.
	Version string
}

// Check looks at nginx, every site, and leftovers of older versions.
func (s *Service) Check(ctx context.Context) (found []Finding, checked int, err error) {
	sites, err := s.Sites.List(ctx)
	if err != nil {
		return nil, 0, err
	}
	found = []Finding{}
	add := func(level, check, subject, message, fix string) {
		found = append(found, Finding{level, check, subject, message, fix})
	}

	if err := s.Nginx.Test(ctx); err != nil {
		add(LevelError, "nginx-config", "", apperror.Describe(err), "fix the file named above, or run: gosite nginx repair")
	}
	if !s.Nginx.IsRunning() {
		add(LevelError, "nginx-process", "", "nginx is not running", "gosite nginx reload")
	}
	if err := s.Nginx.ServesSites(); err != nil {
		add(LevelError, "nginx-include", "", err.Error(), "add the include to the http block: gosite nginx config get global")
	}
	if s.Server != nil {
		if st, err := s.Server(ctx); err != nil {
			add(LevelWarning, "server", "", "the gosite server is not running, so cron jobs and plugins are not either", "")
		} else if st.Version != s.Version {
			add(LevelWarning, "server", "", "the server runs "+st.Version+" but this command is "+s.Version, "restart the container")
		}
	}

	owners := map[string][]string{}
	for _, st := range sites {
		s.checkSite(st, add)
		if st.Enabled && st.Problem == "" {
			for _, name := range append([]string{st.Domain}, st.Aliases...) {
				owners[name] = append(owners[name], st.Conf+".conf")
			}
		}
	}
	for _, st := range sites {
		if files := owners[st.Domain]; len(files) > 1 && files[0] == st.Conf+".conf" {
			add(LevelWarning, "duplicate-domain", st.Domain, "served by "+strings.Join(files, " and ")+"; nginx uses only one of them per port", "")
		}
	}
	checkUpstreams(ctx, sites, add)

	missing, err := s.Sites.Missing(ctx)
	if err != nil {
		return nil, 0, err
	}
	for _, m := range missing {
		add(LevelWarning, "missing-config", m.Conf, "an older gosite listed this site but it has no config file, so nginx never served it",
			"create it again: gosite site create "+m.Conf)
	}
	return found, len(sites), nil
}

// disabledQUIC matches the listener that older versions wrote with reuseport,
// which nginx allows once per address, and that the repair then disabled.
var disabledQUIC = regexp.MustCompile(`# gosite-repair: listen [^;]*quic reuseport;`)

func (s *Service) checkSite(st site.Site, add func(level, check, subject, message, fix string)) {
	level := LevelWarning
	if st.Enabled {
		level = LevelError
	}
	if st.Problem != "" {
		add(level, "site-config", st.Domain, st.File+": "+st.Problem, "gosite site config get "+st.Conf)
		return
	}
	repaired := strings.Count(st.Content, "# gosite-repair:")
	quic := len(disabledQUIC.FindAllString(st.Content, -1))
	if quic > 0 {
		add(LevelWarning, "http3", st.Domain, "HTTP/3 is off because an older repair commented out its listener",
			"in "+st.File+" change `# gosite-repair: listen 443 quic reuseport;` to `listen 443 quic;`")
	}
	if n := repaired - quic; n > 0 {
		add(LevelWarning, "auto-repair", st.Domain, fmt.Sprintf("the automatic repair commented out part of %s (%d places)", st.File, n),
			"review the lines marked gosite-repair")
	}
	if !st.Enabled {
		return
	}
	if st.Root != "" {
		if _, err := os.Stat(st.Root); errors.Is(err, os.ErrNotExist) {
			add(LevelWarning, "document-root", st.Domain, st.Root+" does not exist", "")
		}
	}
	if !st.SSL() {
		return
	}
	cert := s.SSL.Describe(st)
	issue, renew, note := "gosite ssl issue "+st.Conf, "certbot renew", ""
	if cert.Imported {
		renew = issue + ", or gosite ssl import " + st.Conf + " with a new one"
		note = "; it was imported by hand, so nothing renews it"
	}
	switch {
	case cert.ExpiresAt == nil:
		add(LevelError, "certificate", st.Domain, "cannot read "+cert.CertPath, issue)
	case cert.SelfSigned:
		add(LevelWarning, "certificate", st.Domain, "uses the self-signed placeholder, so browsers warn", issue)
	case cert.Expired:
		add(LevelError, "certificate", st.Domain, "expired on "+cert.ExpiresAt.Format(time.DateOnly)+note, issue)
	case time.Until(*cert.ExpiresAt) < 14*24*time.Hour:
		add(LevelWarning, "certificate", st.Domain, "expires on "+cert.ExpiresAt.Format(time.DateOnly)+note, renew)
	}
}

// checkUpstreams tries to connect to each enabled proxy target.
func checkUpstreams(ctx context.Context, sites []site.Site, add func(level, check, subject, message, fix string)) {
	errs := make([]error, len(sites))
	var wg sync.WaitGroup
	for i, st := range sites {
		if !st.Enabled || st.Type != site.TypeProxy {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = dialUpstream(ctx, st.Upstream)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			add(LevelWarning, "upstream", sites[i].Domain, sites[i].Upstream+" does not answer: "+err.Error(), "")
		}
	}
}

// upstreamAddress returns host and port of an upstream, or false when there is
// nothing to connect to: named upstream blocks and variables have no port.
func upstreamAddress(upstream string) (host, port string, ok bool) {
	u, err := url.Parse(upstream)
	if err != nil || u.Host == "" || strings.Contains(upstream, "$") || u.Port() == "" && !strings.Contains(u.Host, ".") {
		return "", "", false
	}
	port = u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return u.Hostname(), port, true
}

func dialUpstream(ctx context.Context, upstream string) error {
	host, port, ok := upstreamAddress(upstream)
	if !ok {
		return nil
	}
	return dial(ctx, host, port, 2*time.Second)
}

func dial(ctx context.Context, host, port string, timeout time.Duration) error {
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	return conn.Close()
}

// UpstreamAnswers reports whether something accepts connections at an
// upstream. It is true for upstreams that cannot be tested from here.
func (s *Service) UpstreamAnswers(ctx context.Context, upstream string) (host, port string, open bool) {
	host, port, ok := upstreamAddress(upstream)
	return host, port, !ok || dial(ctx, host, port, 2*time.Second) == nil
}
