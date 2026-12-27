package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/gosite/internal/service/site"
)

type finding struct {
	Level   string `json:"level"` // error, warning, or info
	Check   string `json:"check"`
	Subject string `json:"subject,omitempty"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

func runStatus(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	sites, err := s.sites.List(c.ctx)
	if err != nil {
		return output{}, err
	}
	doc := struct {
		Version       string `json:"version"`
		ServerRunning bool   `json:"server_running"`
		ServerVersion string `json:"server_version,omitempty"`
		NginxRunning  bool   `json:"nginx_running"`
		NginxValid    bool   `json:"nginx_config_valid"`
		NginxError    string `json:"nginx_error,omitempty"`
		Sites         int    `json:"sites"`
		Enabled       int    `json:"sites_enabled"`
		Problems      int    `json:"sites_with_problems"`
		Storage       string `json:"storage"`
		WebRoot       string `json:"web_root"`
	}{Version: c.cfg.AppVersion, NginxRunning: s.nginx.IsRunning(), Sites: len(sites), Storage: c.cfg.Storage, WebRoot: c.cfg.WebPath}
	if st, err := s.control.Status(c.ctx); err == nil {
		doc.ServerRunning, doc.ServerVersion = true, st.Version
	}
	if err := s.nginx.Test(c.ctx); err != nil {
		_, _, doc.NginxError = classify(err)
	} else {
		doc.NginxValid = true
	}
	for _, st := range sites {
		if st.Enabled {
			doc.Enabled++
		}
		if st.Problem != "" {
			doc.Problems++
		}
	}
	return output{data: doc, text: func(w io.Writer) {
		server := "not running"
		if doc.ServerRunning {
			server = "running " + doc.ServerVersion
		}
		ngx := "not running"
		if doc.NginxRunning {
			ngx = "running"
		}
		valid := "valid"
		if !doc.NginxValid {
			valid = "INVALID: " + doc.NginxError
		}
		table(w, "gosite|"+doc.Version, [][]string{{"server", server}, {"nginx", ngx}, {"config", valid},
			{"sites", fmt.Sprintf("%d (%d enabled, %d with problems)", doc.Sites, doc.Enabled, doc.Problems)}, {"web root", doc.WebRoot}})
	}}, nil
}

func runDoctor(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	sites, err := s.sites.List(c.ctx)
	if err != nil {
		return output{}, err
	}
	found := []finding{}
	add := func(level, check, subject, message, fix string) {
		found = append(found, finding{level, check, subject, message, fix})
	}

	if err := s.nginx.Test(c.ctx); err != nil {
		_, _, msg := classify(err)
		add("error", "nginx-config", "", msg, "fix the file named above, or run: gosite nginx repair")
	}
	if !s.nginx.IsRunning() {
		add("error", "nginx-process", "", "nginx is not running", "gosite nginx reload")
	}
	if err := s.nginx.ServesSites(); err != nil {
		add("error", "nginx-include", "", err.Error(), "add the include to the http block: gosite nginx config get global")
	}
	if st, err := s.control.Status(c.ctx); err != nil {
		add("warning", "server", "", "the gosite server is not running, so cron jobs and plugins are not either", "")
	} else if st.Version != c.cfg.AppVersion {
		add("warning", "server", "", "the server runs "+st.Version+" but this command is "+c.cfg.AppVersion, "restart the container")
	}

	owners := map[string][]string{}
	for _, st := range sites {
		checkSite(s, st, add)
		if st.Enabled && st.Problem == "" {
			for _, name := range append([]string{st.Domain}, st.Aliases...) {
				owners[name] = append(owners[name], st.Conf+".conf")
			}
		}
	}
	for _, st := range sites {
		if files := owners[st.Domain]; len(files) > 1 && files[0] == st.Conf+".conf" {
			add("warning", "duplicate-domain", st.Domain, "served by "+strings.Join(files, " and ")+"; nginx uses only one of them per port", "")
		}
	}
	checkUpstreams(sites, add)

	missing, err := s.sites.Missing(c.ctx)
	if err != nil {
		return output{}, err
	}
	for _, m := range missing {
		add("warning", "missing-config", m.Conf, "an older gosite listed this site but it has no config file, so nginx never served it",
			"create it again: gosite site create "+m.Conf)
	}

	out := output{data: map[string]any{"findings": found}, text: func(w io.Writer) {
		if len(found) == 0 {
			fmt.Fprintf(w, "no problems found, %d sites checked\n", len(sites))
		}
		for _, f := range found {
			subject := ""
			if f.Subject != "" {
				subject = f.Subject + ": "
			}
			fmt.Fprintf(w, "%-7s  %s%s\n", f.Level, subject, f.Message)
			if f.Fix != "" {
				fmt.Fprintf(w, "         fix: %s\n", f.Fix)
			}
		}
	}}
	for _, f := range found {
		if f.Level == "error" {
			out.exit = ExitError
		}
	}
	return out, nil
}

// disabledQUIC matches the listener that older versions wrote with reuseport,
// which nginx allows once per address, and that the repair then disabled.
var disabledQUIC = regexp.MustCompile(`# gosite-repair: listen [^;]*quic reuseport;`)

func checkSite(s *services, st site.Site, add func(level, check, subject, message, fix string)) {
	level := "warning"
	if st.Enabled {
		level = "error"
	}
	if st.Problem != "" {
		add(level, "site-config", st.Domain, st.File+": "+st.Problem, "gosite site config get "+st.Conf)
		return
	}
	repaired := strings.Count(st.Content, "# gosite-repair:")
	quic := len(disabledQUIC.FindAllString(st.Content, -1))
	if quic > 0 {
		add("warning", "http3", st.Domain, "HTTP/3 is off because an older repair commented out its listener",
			"in "+st.File+" change `# gosite-repair: listen 443 quic reuseport;` to `listen 443 quic;`")
	}
	if n := repaired - quic; n > 0 {
		add("warning", "auto-repair", st.Domain, fmt.Sprintf("the automatic repair commented out part of %s (%d places)", st.File, n),
			"review the lines marked gosite-repair")
	}
	if !st.Enabled {
		return
	}
	if st.Root != "" {
		if _, err := os.Stat(st.Root); errors.Is(err, os.ErrNotExist) {
			add("warning", "document-root", st.Domain, st.Root+" does not exist", "")
		}
	}
	if !st.SSL() {
		return
	}
	cert := s.ssl.Describe(st)
	issue := "gosite ssl issue " + st.Conf
	switch {
	case cert.ExpiresAt == nil:
		add("error", "certificate", st.Domain, "cannot read "+cert.CertPath, issue)
	case cert.SelfSigned:
		add("warning", "certificate", st.Domain, "uses the self-signed placeholder, so browsers warn", issue)
	case cert.Expired:
		add("error", "certificate", st.Domain, "expired on "+cert.ExpiresAt.Format(time.DateOnly), issue)
	case time.Until(*cert.ExpiresAt) < 14*24*time.Hour:
		add("warning", "certificate", st.Domain, "expires on "+cert.ExpiresAt.Format(time.DateOnly), "certbot renew")
	}
}

// checkUpstreams tries to connect to each enabled proxy target.
func checkUpstreams(sites []site.Site, add func(level, check, subject, message, fix string)) {
	errs := make([]error, len(sites))
	var wg sync.WaitGroup
	for i, st := range sites {
		if !st.Enabled || st.Type != site.TypeProxy {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = dialUpstream(st.Upstream)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			add("warning", "upstream", sites[i].Domain, sites[i].Upstream+" does not answer: "+err.Error(), "")
		}
	}
}

func dialUpstream(upstream string) error {
	u, err := url.Parse(upstream)
	// Named upstream blocks and variables have no port to try.
	if err != nil || u.Host == "" || strings.Contains(upstream, "$") || u.Port() == "" && !strings.Contains(u.Host, ".") {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443"}[u.Scheme]
		if port == "" {
			port = "80"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 2*time.Second)
	if err != nil {
		return err
	}
	return conn.Close()
}
