package ssl

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/infra/job"
	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Service manages SSL certificates and certbot jobs.
type Service struct {
	sites  *site.Registry
	jobs   *sqlite.JobRepository
	nginx  *nginx.Service
	worker *job.Worker
	hooks  contracts.HookBus
}

// Option configures SSL service dependencies.
type Option func(*Service)

// WithHookBus dispatches SSL lifecycle events to plugins.
func WithHookBus(hooks contracts.HookBus) Option {
	return func(s *Service) {
		if hooks != nil {
			s.hooks = hooks
		}
	}
}

// NewService returns an SSL service.
func NewService(sites *site.Registry, jobs *sqlite.JobRepository, ngx *nginx.Service, worker *job.Worker, opts ...Option) *Service {
	svc := &Service{sites: sites, jobs: jobs, nginx: ngx, worker: worker, hooks: contracts.NoopHookBus{}}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

// Status describes SSL state for a website. The private key never leaves the
// server.
type Status struct {
	Enabled   bool       `json:"enabled"`
	CertPath  string     `json:"cert_path,omitempty"`
	KeyPath   string     `json:"key_path,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Expired   bool       `json:"expired"`
	Issuer    string     `json:"issuer,omitempty"`
	DNSNames  []string   `json:"dns_names,omitempty"`
	// SelfSigned is true for the placeholder a new site starts with.
	SelfSigned bool `json:"self_signed"`
	// Imported is true for a certificate someone uploaded. certbot does not
	// know it, so nothing renews it.
	Imported  bool   `json:"imported"`
	PublicPEM string `json:"public_pem,omitempty"`
}

// ManualInput holds PEM content for manual SSL upload.
type ManualInput struct {
	Public  string
	Private string
}

// IssueOptions tunes a certbot run.
type IssueOptions struct {
	// AllNames also covers the site's other server names.
	AllNames bool
	// Staging uses the Let's Encrypt test environment.
	Staging bool
}

// CertbotCommand returns the command that would issue a certificate.
func CertbotCommand(st site.Site, opt IssueOptions) (string, error) {
	if !st.Enabled {
		return "", apperror.New(apperror.CodeConflict, "enable the site first; certbot only finds sites nginx is serving")
	}
	names := []string{st.Domain}
	if opt.AllNames {
		names = append(names, st.Aliases...)
	}
	args := []string{"certbot", "--non-interactive", "--agree-tos", "--register-unsafely-without-email", "--nginx", "--no-redirect"}
	if opt.Staging {
		args = append(args, "--test-cert")
	}
	for _, name := range names {
		// The names come from a file and end up in a shell command, so accept
		// nothing but plain hostnames.
		if !nginx.IsHostname(name) || !strings.Contains(name, ".") {
			return "", apperror.New(apperror.CodeDomainInvalid, fmt.Sprintf("certbot cannot issue a certificate for %q", name))
		}
		args = append(args, "-d", name)
	}
	return strings.Join(args, " "), nil
}

// PrepareCertbot gets the site ready and records a pending certbot job.
func (s *Service) PrepareCertbot(ctx context.Context, websiteID int64, opt IssueOptions) (sqlite.JobRun, error) {
	st, err := s.sites.Get(ctx, websiteID)
	if err != nil {
		return sqlite.JobRun{}, err
	}
	command, err := CertbotCommand(st, opt)
	if err != nil {
		return sqlite.JobRun{}, err
	}
	if _, err := s.hooks.Dispatch(ctx, "ssl.before_issue", map[string]any{
		"website_id": st.ID,
		"domain":     st.Domain,
	}); err != nil {
		return sqlite.JobRun{}, err
	}
	if err := s.prepareForCertbot(ctx, st); err != nil {
		return sqlite.JobRun{}, err
	}
	run, err := s.jobs.Create(ctx, sqlite.JobRun{
		JobType: job.TypeCertbot,
		Name:    st.Domain,
		Status:  sqlite.JobStatusPending,
		Output:  command,
	})
	if err != nil {
		return sqlite.JobRun{}, apperror.Wrap(apperror.CodeDatabase, "enqueue certbot job", err)
	}
	return run, nil
}

// EnqueueCertbot prepares a certbot job and hands it to the worker.
func (s *Service) EnqueueCertbot(ctx context.Context, websiteID int64) (sqlite.JobRun, error) {
	run, err := s.PrepareCertbot(ctx, websiteID, IssueOptions{})
	if err == nil && s.worker != nil {
		s.worker.Enqueue(run.ID)
	}
	return run, err
}

// GetCertbotJob returns a certbot job by id.
func (s *Service) GetCertbotJob(ctx context.Context, jobID int64) (sqlite.JobRun, error) {
	job, err := s.jobs.FindByID(ctx, jobID)
	if err != nil {
		return sqlite.JobRun{}, apperror.Wrap(apperror.CodeNotFound, "job not found", err)
	}
	return job, nil
}

// UpdateManual stores an uploaded certificate and points the site at it.
//
// Uploads get a directory of their own. Writing over the paths already in the
// config could replace the shared self-signed pair or follow certbot's links
// into its archive.
func (s *Service) UpdateManual(ctx context.Context, websiteID int64, in ManualInput) error {
	public := strings.TrimSpace(strings.ReplaceAll(in.Public, "\r", "")) + "\n"
	private := strings.TrimSpace(strings.ReplaceAll(in.Private, "\r", "")) + "\n"
	if err := ValidatePair(public, private); err != nil {
		return err
	}
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	st, err := s.sites.Get(ctx, websiteID)
	if err != nil {
		return err
	}
	dir := s.manualDir(st.Domain)
	cert, key := filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")
	content, err := s.nginx.SetCertificate(st.SiteInfo, cert, key)
	if err != nil {
		return err
	}
	undo, err := writePair(dir, []byte(public), []byte(private))
	if err != nil {
		return apperror.Wrap(apperror.CodeInternal, "write certificate", err)
	}
	if err := s.write(ctx, st.Conf, content); err != nil {
		undo()
		return err
	}
	_, _ = s.hooks.Dispatch(ctx, "ssl.after_renew", map[string]any{
		"website_id": st.ID,
		"domain":     st.Domain,
		"manual":     true,
	})
	return nil
}

func (s *Service) manualDir(domain string) string {
	return filepath.Join(s.nginx.Paths().Storage, "webconfig/ssl/manual", domain)
}

func (s *Service) write(ctx context.Context, conf, content string) error {
	_, err := s.nginx.Apply(ctx, nginx.Change{Write: map[string]string{conf: content}}, nginx.ChangeOptions{TestDisabled: true})
	return err
}

// writePair stores a certificate and key, returning a function that puts the
// previous pair back.
func writePair(dir string, cert, key []byte) (undo func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	files := []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{filepath.Join(dir, "fullchain.pem"), cert, 0o644},
		{filepath.Join(dir, "privkey.pem"), key, 0o600},
	}
	var steps []func()
	undo = func() {
		for _, step := range steps {
			step()
		}
	}
	for _, f := range files {
		old, readErr := os.ReadFile(f.path)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			undo()
			return nil, readErr
		}
		steps = append(steps, func() {
			if readErr != nil {
				_ = os.Remove(f.path)
				return
			}
			_ = os.WriteFile(f.path, old, f.mode)
		})
		if err := os.WriteFile(f.path, f.data, f.mode); err != nil {
			undo()
			return nil, err
		}
	}
	return undo, nil
}

// GetStatus returns the certificate state of a website.
func (s *Service) GetStatus(ctx context.Context, websiteID int64) (Status, error) {
	st, err := s.sites.Get(ctx, websiteID)
	if err != nil {
		return Status{}, err
	}
	return s.Describe(st), nil
}

// Describe reads the certificate a site uses.
func (s *Service) Describe(st site.Site) Status {
	if !st.SSL() {
		return Status{}
	}
	status := Status{
		Enabled:    true,
		CertPath:   st.CertPath,
		KeyPath:    st.KeyPath,
		SelfSigned: s.nginx.IsPlaceholderCertificate(st.CertPath),
		Imported:   filepath.Dir(filepath.Dir(st.CertPath)) == filepath.Dir(s.manualDir("x")),
	}
	data, err := os.ReadFile(st.CertPath)
	if err != nil {
		return status
	}
	status.PublicPEM = string(data)
	if cert, err := parseCert(data); err == nil {
		status.ExpiresAt = &cert.NotAfter
		status.Expired = time.Now().After(cert.NotAfter)
		status.Issuer = cert.Issuer.CommonName
		status.DNSNames = cert.DNSNames
	}
	return status
}

// ExpiringCert describes a site certificate nearing expiry.
type ExpiringCert struct {
	WebsiteID int64     `json:"website_id"`
	Domain    string    `json:"domain"`
	ExpiresAt time.Time `json:"expires_at"`
	DaysLeft  int       `json:"days_left"`
	Expired   bool      `json:"expired"`
}

// ListExpiring returns enabled SSL sites expiring within withinDays.
func (s *Service) ListExpiring(ctx context.Context, withinDays int) ([]ExpiringCert, error) {
	if withinDays <= 0 {
		withinDays = 30
	}
	sites, err := s.sites.List(ctx)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().AddDate(0, 0, withinDays)
	var out []ExpiringCert
	for _, site := range sites {
		status := s.Describe(site)
		if status.ExpiresAt == nil {
			continue
		}
		exp := *status.ExpiresAt
		if exp.After(deadline) && !status.Expired {
			continue
		}
		daysLeft := int(time.Until(exp).Hours() / 24)
		out = append(out, ExpiringCert{
			WebsiteID: site.ID,
			Domain:    site.Domain,
			ExpiresAt: exp,
			DaysLeft:  daysLeft,
			Expired:   status.Expired,
		})
	}
	return out, nil
}

// ParseCertExpiry parses PEM and returns notAfter and whether cert is expired.
func ParseCertExpiry(pemData []byte) (time.Time, bool, error) {
	cert, err := parseCert(pemData)
	if err != nil {
		return time.Time{}, false, err
	}
	return cert.NotAfter, time.Now().After(cert.NotAfter), nil
}

func parseCert(pemData []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemData)
	if block == nil {
		return nil, apperror.New(apperror.CodeSSLInvalid, "invalid pem certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, apperror.Wrap(apperror.CodeSSLInvalid, "parse certificate", err)
	}
	return cert, nil
}

// ValidatePair checks that a PEM certificate and key belong together.
func ValidatePair(public, private string) error {
	if !strings.Contains(public, "BEGIN CERTIFICATE") {
		return apperror.New(apperror.CodeSSLInvalid, "invalid public certificate")
	}
	if !strings.Contains(private, "BEGIN") || !strings.Contains(private, "PRIVATE KEY") {
		return apperror.New(apperror.CodeSSLInvalid, "invalid private key")
	}
	if _, err := tls.X509KeyPair([]byte(public), []byte(private)); err != nil {
		return apperror.Wrap(apperror.CodeSSLInvalid, "certificate and private key do not belong together", err)
	}
	return nil
}

// prepareForCertbot frees live/<domain> so certbot can create its lineage
// there. The site keeps a working certificate meanwhile: the shared
// self-signed pair, or the uploaded one after it moves to its own directory.
func (s *Service) prepareForCertbot(ctx context.Context, st site.Site) error {
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	paths := s.nginx.Paths()
	liveDir := filepath.Join(paths.Storage, "webconfig/ssl/live", st.Domain)
	if !holdsPlainPair(liveDir) {
		return nil
	}
	liveCert, liveKey := filepath.Join(liveDir, "cert.pem"), filepath.Join(liveDir, "key.pem")

	cert, key := filepath.Join(paths.SSLDefaultDir, "cert.pem"), filepath.Join(paths.SSLDefaultDir, "key.pem")
	if !s.nginx.IsPlaceholderCertificate(liveCert) {
		// Older versions stored uploaded certificates here.
		certPEM, err := os.ReadFile(liveCert)
		if err != nil {
			return apperror.Wrap(apperror.CodeInternal, "read uploaded certificate", err)
		}
		keyPEM, err := os.ReadFile(liveKey)
		if err != nil {
			return apperror.Wrap(apperror.CodeInternal, "read uploaded key", err)
		}
		dir := s.manualDir(st.Domain)
		if _, err := os.Stat(filepath.Join(dir, "fullchain.pem")); err != nil {
			if _, err := writePair(dir, certPEM, keyPEM); err != nil {
				return apperror.Wrap(apperror.CodeInternal, "keep uploaded certificate", err)
			}
		}
		cert, key = filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")
	}

	if sslPathsEqual(st.CertPath, liveCert) || sslPathsEqual(st.KeyPath, liveKey) {
		content, err := s.nginx.SetCertificate(st.SiteInfo, cert, key)
		if err != nil {
			return err
		}
		if err := s.write(ctx, st.Conf, content); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(liveDir); err != nil {
		return apperror.Wrap(apperror.CodeInternal, "prepare certbot ssl storage", err)
	}
	return nil
}

func sslPathsEqual(a, b string) bool {
	if a == b {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// holdsPlainPair reports whether liveDir holds cert.pem and key.pem written by
// gosite, as opposed to a certbot lineage.
func holdsPlainPair(liveDir string) bool {
	if _, err := os.Lstat(filepath.Join(liveDir, "fullchain.pem")); err == nil {
		return false
	}
	for _, name := range []string{"cert.pem", "key.pem"} {
		if info, err := os.Lstat(filepath.Join(liveDir, name)); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}
