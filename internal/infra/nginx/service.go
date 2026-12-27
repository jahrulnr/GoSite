package nginx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Paths holds nginx-related filesystem locations.
type Paths struct {
	Storage       string
	SiteD         string
	ActiveD       string
	Backups       string
	StaticTpl     string
	ProxyTpl      string
	NginxConf     string
	GlobalConf    string
	DefaultConf   string
	SSLDefaultDir string
}

// Service coordinates nginx config files, symlinks, and reload.
type Service struct {
	runner contracts.NginxRunner
	cmd    contracts.CommandRunner
	paths  Paths
	hooks  contracts.HookBus
}

// Option configures nginx service dependencies.
type Option func(*Service)

// WithHookBus dispatches nginx lifecycle events to plugins.
func WithHookBus(hooks contracts.HookBus) Option {
	return func(s *Service) {
		if hooks != nil {
			s.hooks = hooks
		}
	}
}

// NewService returns an nginx filesystem service.
func NewService(runner contracts.NginxRunner, cmd contracts.CommandRunner, paths Paths, opts ...Option) *Service {
	svc := &Service{runner: runner, cmd: cmd, paths: paths, hooks: contracts.NoopHookBus{}}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

// Paths returns configured filesystem locations.
func (s *Service) Paths() Paths {
	return s.paths
}

// TestConfig validates config content using a clone of the production nginx.conf.
// The site config is written to a temp file only — active.d / site.d are not modified.
func (s *Service) TestConfig(ctx context.Context, domain, content string) error {
	baseConf, err := os.ReadFile(s.paths.GlobalConf)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "read nginx.conf", err)
	}
	site, cleanup, err := writeTemp("", "gosite-site-test-*.conf", content)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "write temp site config", err)
	}
	defer cleanup()
	empty, cleanupEmpty, err := writeTemp("", "gosite-default-empty-*.conf", "# omitted during per-site nginx -t\n")
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "write temp default config", err)
	}
	defer cleanupEmpty()

	adjusted, err := s.redirectSites(string(baseConf), site)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, err.Error(), err)
	}
	adjusted = replaceHttpDIncludeForTest(adjusted, filepath.Dir(s.paths.DefaultConf), empty)
	return s.testMain(ctx, adjusted, site, filepath.Join(s.paths.SiteD, domain+".conf"))
}

// TestRawConfig validates a full nginx.conf (events/http at top level).
func (s *Service) TestRawConfig(ctx context.Context, content string) error {
	return s.testMain(ctx, content)
}

// TestDefaultConfig validates http.d/default.conf (a server block) inside a clone of the production nginx.conf.
func (s *Service) TestDefaultConfig(ctx context.Context, content string) error {
	baseConf, err := os.ReadFile(s.paths.GlobalConf)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "read nginx.conf", err)
	}
	tmp, cleanup, err := writeTemp("", "gosite-default-test-*.conf", content)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "write temp default config", err)
	}
	defer cleanup()
	adjusted := replaceHttpDIncludeForTest(string(baseConf), filepath.Dir(s.paths.DefaultConf), tmp)
	return s.testMain(ctx, adjusted, tmp, s.paths.DefaultConf)
}

// testMain runs nginx -t on content as the main config. The temp file sits
// next to nginx.conf because nginx resolves relative includes against the
// directory of the config it is given. rename pairs map temp paths to the
// real ones in error messages.
func (s *Service) testMain(ctx context.Context, content string, rename ...string) error {
	runner, ok := s.repairableRunner()
	if !ok {
		return s.runner.Test(ctx)
	}
	main, cleanup, err := writeTemp(filepath.Dir(s.paths.GlobalConf), ".gosite-test-*.conf", content)
	if err != nil {
		return apperror.Wrap(apperror.CodeNginxTestFailed, "write temp nginx conf", err)
	}
	defer cleanup()
	return s.testError(runner.TestWithConfig(ctx, main), append(rename, main, s.paths.GlobalConf)...)
}

// testError hides temp paths from nginx output, and lets local development
// continue on a machine without nginx.
func (s *Service) testError(err error, rename ...string) error {
	if err == nil {
		return nil
	}
	if _, local := s.runner.(*NoopReloadRunner); local && errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	appErr := apperror.From(err)
	return apperror.Wrap(appErr.Code, strings.NewReplacer(rename...).Replace(appErr.Message), appErr.Cause)
}

func writeTemp(dir, pattern, content string) (path string, cleanup func(), err error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", nil, err
	}
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", nil, err
	}
	return f.Name(), func() { _ = os.Remove(f.Name()) }, nil
}

func (s *Service) reloadPayload() map[string]string {
	return map[string]string{
		"global_config": s.paths.GlobalConf,
		"site_dir":      s.paths.SiteD,
		"active_dir":    s.paths.ActiveD,
	}
}

// Reload runs nginx -t with automatic repair, ensures nginx is running, then reloads.
func (s *Service) Reload(ctx context.Context) error {
	release, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	return s.reload(ctx)
}

// ReloadStrict reloads only when nginx -t passes. It never edits a config.
func (s *Service) ReloadStrict(ctx context.Context) error {
	release, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := s.Test(ctx); err != nil {
		return err
	}
	payload := s.reloadPayload()
	if _, err := s.hooks.Dispatch(ctx, "nginx.before_reload", payload); err != nil {
		return err
	}
	if err := s.EnsureRunning(ctx); err != nil {
		return err
	}
	if err := s.runner.Reload(ctx); err != nil {
		return err
	}
	_, _ = s.hooks.Dispatch(ctx, "nginx.after_reload", payload)
	return nil
}

// Test runs nginx -t on the live config.
func (s *Service) Test(ctx context.Context) error {
	return s.testError(s.runner.Test(ctx))
}

func (s *Service) reload(ctx context.Context) error {
	payload := s.reloadPayload()
	if _, err := s.hooks.Dispatch(ctx, "nginx.before_reload", payload); err != nil {
		return err
	}
	if _, err := s.TestAndRepair(ctx); err != nil {
		return err
	}
	if err := s.EnsureRunning(ctx); err != nil {
		return err
	}
	if err := s.runner.Reload(ctx); err != nil {
		return err
	}
	_, err := s.hooks.Dispatch(ctx, "nginx.after_reload", payload)
	return err
}

// EnsureRunning starts nginx when the master process is not running.
func (s *Service) EnsureRunning(ctx context.Context) error {
	if _, ok := s.runner.(*NoopReloadRunner); ok {
		return nil
	}
	r, ok := s.repairableRunner()
	if !ok {
		return nil
	}
	return r.Start(ctx)
}

// TestAndRepair runs nginx -t and applies safe automatic fixes.
func (s *Service) TestAndRepair(ctx context.Context) ([]RepairAction, error) {
	if r, ok := s.repairableRunner(); ok {
		return r.TestAndRepair(ctx, s.repairConfig())
	}
	if err := s.runner.Test(ctx); err != nil {
		return nil, err
	}
	return nil, nil
}

// Repair applies the documented automatic fixes until nginx -t passes.
func (s *Service) Repair(ctx context.Context) ([]RepairAction, error) {
	release, err := s.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.TestAndRepair(ctx)
}

// IsRunning reports whether the nginx master process is alive.
func (s *Service) IsRunning() bool {
	r, ok := s.repairableRunner()
	return ok && r.IsRunning()
}

// ServesSites reports whether nginx.conf includes the enabled sites.
func (s *Service) ServesSites() error {
	base, err := os.ReadFile(s.paths.GlobalConf)
	if err != nil {
		return err
	}
	_, err = s.redirectSites(string(base), "x/*.conf")
	return err
}

func (s *Service) repairableRunner() (*Runner, bool) {
	switch r := s.runner.(type) {
	case *Runner:
		return r, true
	case *NoopReloadRunner:
		return r.InnerRunner()
	default:
		return nil, false
	}
}

func (s *Service) repairConfig() RepairConfig {
	nginxDir := filepath.Dir(s.paths.GlobalConf)
	return RepairConfig{
		DefaultCert: filepath.Join(s.paths.SSLDefaultDir, "cert.pem"),
		DefaultKey:  filepath.Join(s.paths.SSLDefaultDir, "key.pem"),
		AllowPrefixes: []string{
			s.paths.SiteD,
			s.paths.ActiveD,
			s.paths.GlobalConf,
			s.paths.DefaultConf,
			nginxDir,
			filepath.Join(s.paths.Storage, "webconfig"),
			filepath.Join(s.paths.Storage, "nginx"),
		},
		MaxAttempts: 8,
	}
}

// ReadGlobalConfig reads nginx.conf.
func (s *Service) ReadGlobalConfig() (string, error) {
	data, err := os.ReadFile(s.paths.GlobalConf)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReadDefaultConfig reads http.d/default.conf.
func (s *Service) ReadDefaultConfig() (string, error) {
	data, err := os.ReadFile(s.paths.DefaultConf)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// UpdateGlobalConfig tests and writes nginx.conf, rolling back on failure.
func (s *Service) UpdateGlobalConfig(ctx context.Context, content string) error {
	return s.updateMain(ctx, s.paths.GlobalConf, "_nginx", content, s.TestRawConfig)
}

// UpdateDefaultConfig tests and writes default server config.
func (s *Service) UpdateDefaultConfig(ctx context.Context, content string) error {
	return s.updateMain(ctx, s.paths.DefaultConf, "_default", content, s.TestDefaultConfig)
}

func (s *Service) updateMain(ctx context.Context, path, backup, content string, test func(context.Context, string) error) error {
	release, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := test(ctx, content); err != nil {
		return err
	}
	restore, err := snapshot(path)
	if err != nil {
		return err
	}
	if original, err := os.ReadFile(path); err == nil && string(original) != content {
		if _, err := s.writeBackup(backup, original); err != nil {
			return fmt.Errorf("backup %s: %w", path, err)
		}
	}
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return err
	}
	if err := s.reload(ctx); err != nil {
		restore()
		return err
	}
	return nil
}

// DefaultSSLPaths returns default cert and key paths for a domain.
func (s *Service) DefaultSSLPaths(domain string) (cert, key string) {
	base := filepath.Join(s.paths.Storage, "webconfig/ssl/live", domain)
	return filepath.Join(base, "cert.pem"), filepath.Join(base, "key.pem")
}

// SiteCertificate returns the certificate and key a new vhost for domain
// should use: the certbot lineage when there is one, otherwise the pair in the
// domain's live directory. ready is false when neither exists yet.
func (s *Service) SiteCertificate(domain string) (cert, key string, ready bool) {
	dir := filepath.Join(s.paths.Storage, "webconfig/ssl/live", domain)
	chain, private := filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")
	if exists(chain) && exists(private) {
		return chain, private, true
	}
	cert, key = s.DefaultSSLPaths(domain)
	return cert, key, exists(cert) && exists(key)
}

// EnsureDomainSSL gives domain a copy of the default self-signed pair when it
// has no certificate. An existing certificate is never touched: certbot's
// cert.pem is a link into its archive, so writing to it would destroy the real
// certificate.
func (s *Service) EnsureDomainSSL(domain string) error {
	if _, _, ready := s.SiteCertificate(domain); ready {
		return nil
	}
	cert, key := s.DefaultSSLPaths(domain)
	for _, path := range []string{cert, key} {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link managed by certbot but the pair is incomplete", path)
		}
	}
	certPEM, err := os.ReadFile(filepath.Join(s.paths.SSLDefaultDir, "cert.pem"))
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(filepath.Join(s.paths.SSLDefaultDir, "key.pem"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cert), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(cert, certPEM, 0o644); err != nil {
		return err
	}
	return os.WriteFile(key, keyPEM, 0o600)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// replaceHttpDIncludeForTest swaps the http.d glob include with an absolute temp default config path.
func replaceHttpDIncludeForTest(baseConf, httpDDdir, defaultConfigPath string) string {
	httpGlob := filepath.ToSlash(filepath.Join(httpDDdir, "*.conf"))
	tmpDefault := filepath.ToSlash(defaultConfigPath)
	if strings.Contains(baseConf, httpGlob) {
		return strings.Replace(baseConf, httpGlob, tmpDefault, 1)
	}
	legacyGlob := "/etc/nginx/http.d/*.conf"
	if strings.Contains(baseConf, legacyGlob) {
		return strings.Replace(baseConf, legacyGlob, tmpDefault, 1)
	}
	return strings.Replace(baseConf, "http.d/*.conf", tmpDefault, 1)
}

// IsPlaceholderCertificate reports whether certPath holds the shared
// self-signed certificate rather than one issued for a site.
func (s *Service) IsPlaceholderCertificate(certPath string) bool {
	def, err := os.ReadFile(filepath.Join(s.paths.SSLDefaultDir, "cert.pem"))
	if err != nil {
		return false
	}
	got, err := os.ReadFile(certPath)
	return err == nil && string(got) == string(def)
}
