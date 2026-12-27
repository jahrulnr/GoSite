// Package website creates, edits, and removes websites by changing their nginx
// config files.
package website

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Service manages website lifecycle with nginx side effects.
type Service struct {
	sites      *site.Registry
	nginx      *nginx.Service
	webRoot    string
	hooks      contracts.HookBus
	autoRepair bool
}

// Option configures website service dependencies.
type Option func(*Service)

// WithHookBus dispatches website lifecycle events to plugins.
func WithHookBus(hooks contracts.HookBus) Option {
	return func(s *Service) {
		if hooks != nil {
			s.hooks = hooks
		}
	}
}

// WithAutoRepair controls whether a failing nginx -t may be repaired by
// commenting out the offending lines. The panel does this; the CLI only on
// request, because an agent should see the error instead.
func WithAutoRepair(on bool) Option {
	return func(s *Service) { s.autoRepair = on }
}

// NewService returns a website service.
func NewService(sites *site.Registry, ngx *nginx.Service, webRoot string, opts ...Option) *Service {
	svc := &Service{sites: sites, nginx: ngx, webRoot: webRoot, hooks: contracts.NoopHookBus{}, autoRepair: true}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

// CreateInput holds fields for website creation.
type CreateInput struct {
	Name     string
	Domain   string
	Path     string
	Type     string
	Upstream string
	Active   bool
	DryRun   bool
}

// UpdateInput holds the fields to change. Nil fields stay as they are.
type UpdateInput struct {
	Name     *string
	Domain   *string
	Path     *string
	Type     *string
	Upstream *string
	Active   *bool
	// Force allows a type change to replace a hand-written config.
	Force  bool
	DryRun bool
}

// Result describes a finished (or simulated) change.
type Result struct {
	Site site.Site
	// Before and Config are the file content around the change.
	Before   string
	Config   string
	Warnings []string
	nginx.ChangeResult
}

// ValidateResult is the outcome of domain/path validation.
type ValidateResult struct {
	Valid  bool   `json:"valid"`
	Reason string `json:"reason,omitempty"`
}

// ValidateInput holds fields for pre-save validation.
type ValidateInput struct {
	Domain    string
	Path      string
	Type      string
	Upstream  string
	Active    bool
	ExcludeID int64
}

func (s *Service) changeOptions(dryRun bool) nginx.ChangeOptions {
	return nginx.ChangeOptions{DryRun: dryRun, RepairSite: s.autoRepair, RepairOthers: s.autoRepair && !dryRun}
}

// Create validates and provisions a new website.
func (s *Service) Create(ctx context.Context, in CreateInput) (Result, error) {
	in.Domain = strings.ToLower(strings.TrimSpace(in.Domain))
	in.Upstream = strings.TrimSpace(in.Upstream)
	if in.Type == "" {
		in.Type = site.TypeStatic
	}
	if err := s.checkNew(ctx, in); err != nil {
		return Result{}, err
	}
	if !in.DryRun {
		if _, err := s.hooks.Dispatch(ctx, "site.before_create", map[string]any{
			"domain":   in.Domain,
			"path":     in.Path,
			"type":     in.Type,
			"upstream": in.Upstream,
			"active":   in.Active,
		}); err != nil {
			return Result{}, err
		}
	}

	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	sites, err := s.sites.List(ctx)
	if err != nil {
		return Result{}, err
	}
	if err := checkDomainFree(sites, in.Domain, ""); err != nil {
		return Result{}, err
	}
	if in.Type == site.TypeStatic {
		if err := checkPathFree(sites, in.Path, ""); err != nil {
			return Result{}, err
		}
	}

	cert, key, err := s.certificateFor(in.Domain, in.DryRun)
	if err != nil {
		return Result{}, err
	}
	content, err := s.render(in.Type, in.Domain, in.Path, in.Upstream, cert, key)
	if err != nil {
		return Result{}, err
	}
	cleanup := func() {}
	if in.Type == site.TypeStatic && !in.DryRun {
		if cleanup, err = s.ensureDocumentRoot(in.Path); err != nil {
			return Result{}, err
		}
	}

	change := nginx.Change{Write: map[string]string{in.Domain: content}}
	if in.Active {
		change.Enable = map[string]bool{in.Domain: true}
	}
	res := Result{Config: content}
	if res.ChangeResult, err = s.nginx.Apply(ctx, change, s.changeOptions(in.DryRun)); err != nil {
		cleanup()
		return Result{}, err
	}
	if in.DryRun {
		// The test borrowed the default certificate. Show the config as it
		// will be, with the site's own.
		cert, key, _ = s.nginx.SiteCertificate(in.Domain)
		if content, err = s.render(in.Type, in.Domain, in.Path, in.Upstream, cert, key); err != nil {
			return Result{}, err
		}
		res.Config = content
		res.Site = site.Site{Name: orDefault(in.Name, in.Domain), SiteInfo: nginx.SiteInfo{
			Conf: in.Domain, Domain: in.Domain, Type: in.Type, Root: in.Path, Upstream: in.Upstream, Enabled: in.Active,
			CertPath: cert, KeyPath: key, Content: content,
		}}
		return res, nil
	}
	// A row can outlive its file when someone deletes the file by hand. The
	// new site must not inherit that label.
	if err := s.sites.Forget(ctx, in.Domain); err != nil {
		return Result{}, err
	}
	if res.Site, err = s.finish(ctx, in.Domain, &in.Name); err != nil {
		return Result{}, err
	}
	res.Config = res.Site.Content
	return res, nil
}

// finish reads the site back from disk after a change, storing its label.
func (s *Service) finish(ctx context.Context, conf string, label *string) (site.Site, error) {
	got, err := s.sites.Read(ctx, conf)
	if err != nil || label == nil {
		return got, err
	}
	if err := s.sites.Label(ctx, conf, *label, got.Domain); err != nil {
		return got, err
	}
	return s.sites.Read(ctx, conf)
}

// Update changes the given fields of a website inside its existing config.
func (s *Service) Update(ctx context.Context, id int64, in UpdateInput) (Result, error) {
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	res := Result{Site: cur, Before: cur.Content, Config: cur.Content}
	edit, newType, err := s.planEdit(ctx, cur, in)
	if err != nil {
		return Result{}, err
	}

	conf := cur.Conf
	domain := cur.Domain
	if edit.Domain != nil {
		domain = *edit.Domain
		// The file follows the domain only when it was named after it and gosite
		// owns it. Anything else keeps the name its owner chose.
		if cur.Conf == cur.Domain && cur.File == filepath.Join(s.nginx.Paths().SiteD, cur.Conf+".conf") {
			conf = domain
		}
	}

	if newType != "" {
		res.Config, err = s.retype(cur, newType, domain, edit, in.Force, in.DryRun)
	} else if edit != (nginx.SiteEdit{}) {
		res.Config, err = s.nginx.EditSite(cur.SiteInfo, edit)
	}
	if err != nil {
		return Result{}, err
	}
	if domain != cur.Domain {
		var warning string
		if res.Config, warning, err = s.moveCertificate(cur, conf, domain, res.Config, in.DryRun); err != nil {
			return Result{}, err
		}
		if warning != "" {
			res.Warnings = append(res.Warnings, warning)
		}
	}
	if edit.Root != nil {
		if _, err := os.Stat(*edit.Root); errors.Is(err, os.ErrNotExist) {
			res.Warnings = append(res.Warnings, *edit.Root+" does not exist yet, so the site returns 404 until it does")
		}
	}

	active := cur.Enabled
	if in.Active != nil {
		active = *in.Active
	}
	change := nginx.Change{}
	if conf != cur.Conf {
		change.Write = map[string]string{conf: res.Config}
		change.Remove = []string{cur.Conf}
	} else if res.Config != cur.Content {
		change.Write = map[string]string{conf: res.Config}
	}
	if active != cur.Enabled || conf != cur.Conf && active {
		change.Enable = map[string]bool{conf: active}
	}
	changed := len(change.Write)+len(change.Enable) > 0
	if changed {
		if res.ChangeResult, err = s.nginx.Apply(ctx, change, s.changeOptions(in.DryRun)); err != nil {
			return Result{}, err
		}
	}
	if in.DryRun {
		return res, nil
	}
	if conf != cur.Conf {
		if err := s.sites.Rename(ctx, cur.Conf, conf); err != nil {
			return Result{}, err
		}
	}
	if res.Site, err = s.finish(ctx, conf, in.Name); err != nil {
		return Result{}, err
	}
	res.Config = res.Site.Content
	if len(change.Write) > 0 {
		s.notifyConfig(ctx, res.Site, false)
	}
	if active && !cur.Enabled {
		s.notifyEnabled(ctx, res.Site)
	}
	return res, nil
}

// planEdit turns the request into the edits that differ from the file.
func (s *Service) planEdit(ctx context.Context, cur site.Site, in UpdateInput) (edit nginx.SiteEdit, newType string, err error) {
	siteType := cur.Type
	if in.Type != nil && *in.Type != "" && *in.Type != cur.Type {
		if *in.Type != site.TypeStatic && *in.Type != site.TypeProxy {
			return edit, "", apperror.New(apperror.CodeValidation, "website type not valid")
		}
		siteType, newType = *in.Type, *in.Type
	}
	var sites []site.Site
	if in.Domain != nil || in.Path != nil {
		if sites, err = s.sites.List(ctx); err != nil {
			return edit, "", err
		}
	}
	if in.Domain != nil {
		domain := strings.ToLower(strings.TrimSpace(*in.Domain))
		if domain != cur.Domain {
			if err := checkDomain(ctx, domain); err != nil {
				return edit, "", err
			}
			if err := checkDomainFree(sites, domain, cur.Conf); err != nil {
				return edit, "", err
			}
			edit.Domain = &domain
		}
	}
	// The panel sends a made-up path for proxies and may send an old upstream
	// for static sites. Neither means anything there.
	if in.Path != nil && siteType != site.TypeProxy && *in.Path != cur.Root {
		path := *in.Path
		if err := validatePath(path, s.webRoot); err != nil {
			return edit, "", err
		}
		if err := checkPathFree(sites, path, cur.Conf); err != nil {
			return edit, "", err
		}
		edit.Root = &path
	}
	if in.Upstream != nil && siteType != site.TypeStatic {
		upstream := strings.TrimSpace(*in.Upstream)
		if upstream != cur.Upstream {
			if err := validateUpstream(upstream); err != nil {
				return edit, "", err
			}
			edit.Upstream = &upstream
		}
	}
	return edit, newType, nil
}

// retype writes a fresh config from the template of another type. It refuses
// to throw away directives the operator added.
func (s *Service) retype(cur site.Site, newType, domain string, edit nginx.SiteEdit, force, dryRun bool) (string, error) {
	if !force && !s.fromTemplate(cur) {
		return "", apperror.New(apperror.CodeConfigCustomized,
			"this config was edited by hand and changing the type would replace it; edit the nginx config directly, or force the change")
	}
	root, upstream := cur.Root, cur.Upstream
	if edit.Root != nil {
		root = *edit.Root
	}
	if edit.Upstream != nil {
		upstream = *edit.Upstream
	}
	if newType == site.TypeStatic {
		if err := validatePath(root, s.webRoot); err != nil {
			return "", err
		}
	} else if err := validateUpstream(upstream); err != nil {
		return "", err
	}
	cert, key := cur.CertPath, cur.KeyPath
	if !cur.SSL() {
		var err error
		if cert, key, err = s.certificateFor(domain, dryRun); err != nil {
			return "", err
		}
	}
	return s.render(newType, domain, root, upstream, cert, key)
}

// fromTemplate reports whether the config is still what gosite generated,
// certbot's additions aside.
func (s *Service) fromTemplate(cur site.Site) bool {
	if cur.Type == site.TypeCustom {
		return false
	}
	rendered, err := s.render(cur.Type, cur.Domain, cur.Root, cur.Upstream, cur.CertPath, cur.KeyPath)
	return err == nil && nginx.SameShape(rendered, cur.Content)
}

// moveCertificate swaps the self-signed placeholder for one of the new
// domain. A real certificate stays, since it cannot be reissued here.
func (s *Service) moveCertificate(cur site.Site, conf, domain, content string, dryRun bool) (string, string, error) {
	if !cur.SSL() {
		return content, "", nil
	}
	if !s.nginx.IsPlaceholderCertificate(cur.CertPath) {
		return content, fmt.Sprintf("the certificate still belongs to %s; issue one for %s", cur.Domain, domain), nil
	}
	cert, key, err := s.certificateFor(domain, dryRun)
	if err != nil {
		return "", "", err
	}
	info := cur.SiteInfo
	info.Conf, info.Content = conf, content
	out, err := s.nginx.SetCertificate(info, cert, key)
	return out, "", err
}

// certificateFor returns a usable pair for domain, creating the self-signed
// placeholder when needed. A dry run borrows the default pair instead.
func (s *Service) certificateFor(domain string, dryRun bool) (cert, key string, err error) {
	cert, key, ready := s.nginx.SiteCertificate(domain)
	if ready {
		return cert, key, nil
	}
	if dryRun {
		cert, key = s.nginx.DefaultSSLPaths("default")
		return cert, key, nil
	}
	if err := s.nginx.EnsureDomainSSL(domain); err != nil {
		return "", "", apperror.Wrap(apperror.CodeInternal, "provision ssl", err)
	}
	return cert, key, nil
}

// Delete removes a website's config, keeping a backup. clean also deletes the
// document root.
func (s *Service) Delete(ctx context.Context, id int64, clean, dryRun bool) (Result, error) {
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if clean && cur.Root != "" {
		sites, err := s.sites.List(ctx)
		if err != nil {
			return Result{}, err
		}
		if err := s.checkRemovable(cur, sites); err != nil {
			return Result{}, err
		}
	}
	res := Result{Site: cur, Before: cur.Content}
	if res.ChangeResult, err = s.nginx.Apply(ctx, nginx.Change{Remove: []string{cur.Conf}}, s.changeOptions(dryRun)); err != nil {
		return Result{}, err
	}
	if dryRun {
		return res, nil
	}
	if err := s.sites.Forget(ctx, cur.Conf); err != nil {
		return res, err
	}
	if clean && cur.Root != "" {
		if err := os.RemoveAll(cur.Root); err != nil {
			return res, apperror.Wrap(apperror.CodeInternal, "remove site path", err)
		}
	}
	return res, nil
}

// checkRemovable guards RemoveAll. The path now comes from a file anyone may
// have edited, so it must be a folder of its own below the web root.
func (s *Service) checkRemovable(cur site.Site, sites []site.Site) error {
	refuse := func(why string) error {
		return apperror.New(apperror.CodePathInvalid, "will not delete "+cur.Root+": "+why)
	}
	resolve := func(path string) string {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	inside := func(path, parent string) bool {
		rel, err := filepath.Rel(parent, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	root, webRoot := resolve(cur.Root), resolve(s.webRoot)
	if root == webRoot || !inside(root, webRoot) {
		return refuse("it is not a folder inside " + s.webRoot)
	}
	if root == resolve(filepath.Join(s.webRoot, "default")) {
		return refuse("it is the default site")
	}
	for _, other := range sites {
		if other.Conf == cur.Conf || other.Root == "" {
			continue
		}
		if o := resolve(other.Root); inside(o, root) || inside(root, o) {
			return refuse("it overlaps with the files of " + other.Domain)
		}
	}
	return nil
}

// Toggle flips the enabled state.
func (s *Service) Toggle(ctx context.Context, id int64) (Result, error) {
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	want := !cur.Enabled
	return s.Update(ctx, id, UpdateInput{Active: &want})
}

func (s *Service) notifyConfig(ctx context.Context, st site.Site, raw bool) {
	_, _ = s.hooks.Dispatch(ctx, "site.config_changed", map[string]any{
		"id":     st.ID,
		"domain": st.Domain,
		"type":   st.Type,
		"raw":    raw,
	})
}

func (s *Service) notifyEnabled(ctx context.Context, st site.Site) {
	_, _ = s.hooks.Dispatch(ctx, "site.after_enable", map[string]any{"id": st.ID, "domain": st.Domain})
}

// Validate applies the same rules as saving, without changing anything.
func (s *Service) Validate(ctx context.Context, in ValidateInput) ValidateResult {
	var err error
	if in.ExcludeID > 0 {
		_, err = s.Update(ctx, in.ExcludeID, UpdateInput{
			Domain: &in.Domain, Path: &in.Path, Type: &in.Type, Upstream: &in.Upstream, Active: &in.Active, DryRun: true,
		})
	} else {
		_, err = s.Create(ctx, CreateInput{
			Domain: in.Domain, Path: in.Path, Type: in.Type, Upstream: in.Upstream, Active: in.Active, DryRun: true,
		})
	}
	if err != nil {
		return ValidateResult{Reason: apperror.From(err).Message}
	}
	return ValidateResult{Valid: true}
}

// Get returns a website by id.
func (s *Service) Get(ctx context.Context, id int64) (site.Site, error) {
	return s.sites.Get(ctx, id)
}

// List returns all websites.
func (s *Service) List(ctx context.Context) ([]site.Site, error) {
	return s.sites.List(ctx)
}

// TestNginxConfig validates a config without writing or reloading.
func (s *Service) TestNginxConfig(ctx context.Context, id int64, config string) error {
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return err
	}
	return s.nginx.TestConfig(ctx, cur.Conf, normalizeNewlines(config))
}

// ConfigInput replaces a whole site config.
type ConfigInput struct {
	Config string
	// IfMatch is the hash of the version the caller edited. When set, a file
	// that changed in the meantime is not overwritten.
	IfMatch string
	DryRun  bool
}

// UpdateNginxConfig replaces the site config after testing it.
func (s *Service) UpdateNginxConfig(ctx context.Context, id int64, in ConfigInput) (Result, error) {
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if in.IfMatch != "" && in.IfMatch != nginx.Hash(cur.Content) {
		return Result{}, apperror.New(apperror.CodeConfigChanged, "this config changed on disk after you opened it; reload it and apply your edit again")
	}
	content := normalizeNewlines(in.Config)
	if strings.TrimSpace(content) == "" {
		return Result{}, apperror.New(apperror.CodeValidation, "config is empty; delete or disable the site instead")
	}
	res := Result{Site: cur, Before: cur.Content, Config: content}
	// The text is the operator's own, so report errors and never rewrite it.
	opt := nginx.ChangeOptions{DryRun: in.DryRun, TestDisabled: true, RepairOthers: s.autoRepair && !in.DryRun}
	if res.ChangeResult, err = s.nginx.Apply(ctx, nginx.Change{Write: map[string]string{cur.Conf: content}}, opt); err != nil {
		return Result{}, err
	}
	if in.DryRun {
		return res, nil
	}
	if res.Site, err = s.sites.Read(ctx, cur.Conf); err != nil {
		return Result{}, err
	}
	res.Config = res.Site.Content
	s.notifyConfig(ctx, res.Site, true)
	return res, nil
}

// Restore brings back a saved version of a config, also for a site that was
// deleted. An empty name picks the newest backup that differs from the file.
func (s *Service) Restore(ctx context.Context, conf, name string, enable, dryRun bool) (Result, error) {
	backups, err := s.nginx.Backups(conf)
	if err != nil {
		return Result{}, apperror.Wrap(apperror.CodeInternal, "list backups", err)
	}
	release, err := s.nginx.Lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	cur, err := s.nginx.Site(conf)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, apperror.Wrap(apperror.CodeConfig, "read site config", err)
	}
	if name == "" {
		for _, b := range backups {
			if !existed || b.Hash != nginx.Hash(cur.Content) {
				name = b.Name
				break
			}
		}
		if name == "" {
			return Result{}, apperror.New(apperror.CodeNotFound, "no backup to restore for this site")
		}
	}
	content, err := s.nginx.ReadBackup(conf, name)
	if err != nil {
		return Result{}, err
	}
	change := nginx.Change{Write: map[string]string{conf: content}}
	if enable {
		change.Enable = map[string]bool{conf: true}
	}
	res := Result{Before: cur.Content, Config: content}
	res.ChangeResult, err = s.nginx.Apply(ctx, change, nginx.ChangeOptions{DryRun: dryRun, TestDisabled: true, RepairOthers: s.autoRepair && !dryRun})
	if err != nil {
		return Result{}, err
	}
	if dryRun {
		res.Site = site.Site{Name: cur.Domain, SiteInfo: cur}
		return res, nil
	}
	if res.Site, err = s.sites.Read(ctx, conf); err != nil {
		return Result{}, err
	}
	s.notifyConfig(ctx, res.Site, true)
	if enable && !cur.Enabled {
		s.notifyEnabled(ctx, res.Site)
	}
	return res, nil
}

// GetNginxConfig returns the site config content.
func (s *Service) GetNginxConfig(ctx context.Context, id int64) (string, error) {
	cur, err := s.sites.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if cur.Content == "" && cur.Problem != "" {
		return "", apperror.New(apperror.CodeConfigUnreadable, cur.Problem)
	}
	return cur.Content, nil
}

func normalizeNewlines(s string) string { return strings.ReplaceAll(s, "\r", "") }

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func (s *Service) checkNew(ctx context.Context, in CreateInput) error {
	if err := checkDomain(ctx, in.Domain); err != nil {
		return err
	}
	switch in.Type {
	case site.TypeStatic:
		return validatePath(in.Path, s.webRoot)
	case site.TypeProxy:
		return validateUpstream(in.Upstream)
	default:
		return apperror.New(apperror.CodeValidation, "website type not valid")
	}
}

func checkDomain(ctx context.Context, domain string) error {
	invalid := apperror.New(apperror.CodeDomainInvalid, "domain not valid")
	// live/default holds the shared self-signed pair.
	if !nginx.IsHostname(domain) || domain == "default" {
		return invalid
	}
	if strings.Contains(domain, ".") {
		return nil
	}
	// A single label is fine only when it is a real local name.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(ctx, domain); err != nil {
		return invalid
	}
	return nil
}

// checkDomainFree rejects a domain that a config file already uses. Before
// this check, creating a site overwrote a hand-written file of the same name.
func checkDomainFree(sites []site.Site, domain, self string) error {
	for _, s := range sites {
		if s.Conf == self {
			continue
		}
		taken := s.Conf == domain || s.Domain == domain
		for _, a := range s.Aliases {
			taken = taken || a == domain
		}
		if taken {
			return apperror.New(apperror.CodeConflict, fmt.Sprintf("%s is already used by %s.conf", domain, s.Conf))
		}
	}
	return nil
}

func checkPathFree(sites []site.Site, path, self string) error {
	for _, s := range sites {
		if s.Conf != self && s.Root != "" && filepath.Clean(s.Root) == filepath.Clean(path) {
			return apperror.New(apperror.CodePathDuplicate, "path used by other website")
		}
	}
	return nil
}

// ensureDocumentRoot creates the folder and a welcome page. A folder that
// already has files is left alone. The returned function undoes the creation.
func (s *Service) ensureDocumentRoot(path string) (func(), error) {
	none := func() {}
	entries, err := os.ReadDir(path)
	if err == nil && len(entries) > 0 {
		return none, nil
	}
	created := errors.Is(err, os.ErrNotExist)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return none, apperror.Wrap(apperror.CodeInternal, "create site path", err)
	}
	index := filepath.Join(path, "index.html")
	page, err := os.ReadFile(filepath.Join(s.webRoot, "default", "index.html"))
	if err != nil {
		page = []byte("<html><body>Welcome</body></html>")
	}
	if err := os.WriteFile(index, page, 0o644); err != nil {
		return none, apperror.Wrap(apperror.CodeInternal, "create welcome page", err)
	}
	return func() {
		_ = os.Remove(index)
		if created {
			_ = os.Remove(path)
		}
	}, nil
}

func (s *Service) render(siteType, domain, path, upstream, cert, key string) (string, error) {
	data := nginx.SiteTemplateData{Domain: domain, Path: path, SSLCert: cert, SSLKey: key, Upstream: upstream}
	paths := s.nginx.Paths()
	render, tpl := nginx.RenderStatic, paths.StaticTpl
	if siteType == site.TypeProxy {
		render, tpl = nginx.RenderProxy, paths.ProxyTpl
	}
	content, err := render(tpl, data)
	if err != nil {
		return "", apperror.Wrap(apperror.CodeConfig, "render template", err)
	}
	return content, nil
}

func validatePath(path, webRoot string) error {
	if path == "" {
		return apperror.New(apperror.CodePathInvalid, "path not valid")
	}
	if strings.Contains(path, "..") {
		return apperror.New(apperror.CodePathTraversal, "path traversal rejected")
	}
	if strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r == 0x7f || strings.ContainsRune(`;{}"'\#$`, r) }) {
		return apperror.New(apperror.CodePathInvalid, "path has characters nginx cannot use")
	}
	clean := filepath.Clean(path)
	root := filepath.Clean(webRoot)
	if clean != root && !strings.HasPrefix(clean, root+string(filepath.Separator)) {
		return apperror.New(apperror.CodePathInvalid, "path outside web root")
	}
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return apperror.New(apperror.CodePathIsFile, "path is file")
	}
	return nil
}

func validateUpstream(upstream string) error {
	if upstream == "" {
		return apperror.New(apperror.CodeValidation, "upstream required for proxy type")
	}
	if strings.ContainsAny(upstream, " \t\r\n;{}\"'\\$") {
		return apperror.New(apperror.CodeValidation, "upstream not valid")
	}
	parsed, err := url.Parse(upstream)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return apperror.New(apperror.CodeValidation, "upstream not valid, use http://host:port")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return apperror.New(apperror.CodeValidation, "upstream scheme not supported, use http or https")
	}
	return nil
}

// FormatToggleMessage returns legacy-compatible toggle message.
func FormatToggleMessage(active bool) string {
	if active {
		return "Site actived successfully"
	}
	return "Site disabled successfully"
}

// DeleteMessage is the legacy delete success message.
const DeleteMessage = "Site deleted successfully"
