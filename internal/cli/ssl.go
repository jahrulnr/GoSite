package cli

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/ssl"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

type certDoc struct {
	Domain     string     `json:"domain"`
	Active     bool       `json:"active"`
	CertPath   string     `json:"cert_path"`
	Issuer     string     `json:"issuer,omitempty"`
	DNSNames   []string   `json:"dns_names,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at"`
	DaysLeft   *int       `json:"days_left"`
	Expired    bool       `json:"expired"`
	SelfSigned bool       `json:"self_signed"`
	Imported   bool       `json:"imported"`
}

func newCertDoc(st site.Site, s ssl.Status) certDoc {
	d := certDoc{Domain: st.Domain, Active: st.Enabled, CertPath: s.CertPath, Issuer: s.Issuer, DNSNames: s.DNSNames,
		ExpiresAt: s.ExpiresAt, Expired: s.Expired, SelfSigned: s.SelfSigned, Imported: s.Imported}
	if s.ExpiresAt != nil {
		days := int(time.Until(*s.ExpiresAt).Hours() / 24)
		d.DaysLeft = &days
	}
	return d
}

func sslList(c *call) (output, error) {
	within := -1
	if v := c.set("expiring"); v != nil {
		n, err := strconv.Atoi(*v)
		if err != nil || n < 0 {
			return output{}, usagef("--expiring must be a number of days")
		}
		within = n
	}
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	sites, err := s.sites.List(c.ctx)
	if err != nil {
		return output{}, err
	}
	docs := []certDoc{}
	var rows [][]string
	for _, st := range sites {
		if !st.SSL() {
			continue
		}
		d := newCertDoc(st, s.ssl.Describe(st))
		if within >= 0 && (d.DaysLeft == nil || *d.DaysLeft > within) {
			continue
		}
		docs = append(docs, d)
		expires, note := "unreadable", ""
		if d.ExpiresAt != nil {
			expires = d.ExpiresAt.Format(time.DateOnly) + " (" + strconv.Itoa(*d.DaysLeft) + " days)"
		}
		if d.SelfSigned {
			note = "self-signed placeholder"
		}
		if d.Imported {
			note = "imported by hand, nothing renews it"
		}
		rows = append(rows, []string{d.Domain, expires, d.Issuer, note})
	}
	return output{data: map[string]any{"certificates": docs}, text: func(w io.Writer) {
		table(w, "DOMAIN|EXPIRES|ISSUER|NOTE", rows)
	}}, nil
}

func sslShow(c *call) (output, error) {
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	if !st.SSL() {
		return output{}, apperror.New(apperror.CodeNotFound, st.Domain+" has no certificate")
	}
	d := newCertDoc(st, s.ssl.Describe(st))
	return output{data: d, text: func(w io.Writer) {
		fmt.Fprintf(w, "%s\ncertificate  %s\nissuer       %s\nself-signed  %t\n", d.Domain, d.CertPath, d.Issuer, d.SelfSigned)
		if d.ExpiresAt != nil {
			fmt.Fprintf(w, "expires      %s (%d days)\n", d.ExpiresAt.Format(time.DateOnly), *d.DaysLeft)
		}
	}}, nil
}

func sslIssue(c *call) (output, error) {
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	opt := ssl.IssueOptions{AllNames: c.on("all-names"), Staging: c.on("staging")}
	if c.dryRun {
		command, err := ssl.CertbotCommand(st, opt)
		if err != nil {
			return output{}, err
		}
		return say(map[string]string{"command": command}, "would run: %s", command), nil
	}
	run, err := s.ssl.PrepareCertbot(c.ctx, st.ID, opt)
	if err != nil {
		return output{}, err
	}
	if _, err := c.runJob(s, run.ID); err != nil {
		return output{}, err
	}
	st, err = s.sites.Get(c.ctx, st.ID)
	if err != nil {
		return output{}, err
	}
	d := newCertDoc(st, s.ssl.Describe(st))
	return say(d, "%s now uses %s", d.Domain, d.CertPath), nil
}

// runJob runs a job here, streaming its output to standard error so that
// standard output stays one clean document.
func (c *call) runJob(s *services, id int64) (sqlite.JobRun, error) {
	s.worker.Run(c.ctx, id, func(chunk string) { fmt.Fprint(c.stderr, chunk) })
	run, err := s.jobs.FindByID(c.ctx, id)
	if err != nil {
		return run, err
	}
	if run.Status != sqlite.JobStatusOK {
		msg := run.Error
		if msg == "" {
			msg = "job " + run.Status
		}
		return run, apperror.New(apperror.CodeJobFailed, msg)
	}
	return run, nil
}

func sslImport(c *call) (output, error) {
	cert, err := c.readFile("cert")
	if err != nil {
		return output{}, err
	}
	key, err := c.readFile("key")
	if err != nil {
		return output{}, err
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	if c.dryRun {
		if err := ssl.ValidatePair(cert, key); err != nil {
			return output{}, err
		}
		return say(map[string]bool{"valid": true}, "certificate and key belong together"), nil
	}
	if err := s.ssl.UpdateManual(c.ctx, st.ID, ssl.ManualInput{Public: cert, Private: key}); err != nil {
		return output{}, err
	}
	if st, err = s.sites.Get(c.ctx, st.ID); err != nil {
		return output{}, err
	}
	d := newCertDoc(st, s.ssl.Describe(st))
	return say(d, "%s now uses %s", d.Domain, d.CertPath), nil
}
