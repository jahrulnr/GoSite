package cli

import (
	"fmt"
	"io"

	"github.com/jahrulnr/gosite/internal/service/doctor"
)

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
	found, checked, err := s.doctor.Check(c.ctx)
	if err != nil {
		return output{}, err
	}
	out := output{data: map[string]any{"findings": found}, text: func(w io.Writer) {
		if len(found) == 0 {
			fmt.Fprintf(w, "no problems found, %d sites checked\n", checked)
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
		if f.Level == doctor.LevelError {
			out.exit = ExitError
		}
	}
	return out, nil
}

func siteDiagnose(c *call) (output, error) {
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	d := s.doctor.Diagnose(c.ctx, st, c.value("path"))
	out := output{data: d, text: func(w io.Writer) {
		fmt.Fprintf(w, "%s: %s\n", d.Domain, d.Cause)
		for _, step := range d.Steps {
			mark := "ok  "
			if !step.OK {
				mark = "FAIL"
			}
			fmt.Fprintf(w, "  %s  %-14s  %s\n", mark, step.Check, step.Detail)
		}
	}}
	if !d.Healthy {
		out.exit = ExitError
	}
	return out, nil
}
