package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/linediff"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/ssl"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

const (
	changeTimeout = 2 * time.Minute
	certTimeout   = 10 * time.Minute
)

// certWait is how long issue_certificate waits before it answers "running",
// because clients give up on a call after about a minute.
var certWait = 45 * time.Second

func (s *session) addChangeTools() {
	siteWrite := []string{scopeSitesWrite}
	types := map[string][]any{"type": {"static", "proxy"}}
	add(s, tool{
		name: "create_site", title: "Create a website", needs: siteWrite, changes: true, harmless: true, enums: types,
		about: "Add a website: a reverse proxy to an app (upstream) or a static folder (root). Writes the nginx config from the standard template and starts with a self-signed certificate; follow with issue_certificate.",
	}, s.createSite)
	add(s, tool{
		name: "update_site", title: "Change a website", needs: siteWrite, changes: true, enums: types,
		about: "Change the upstream, folder, domain, or type of a website, or enable or disable it. Keeps the rest of its config. For any other directive use edit_site_config.",
	}, s.updateSite)
	add(s, tool{
		name: "edit_site_config", title: "Edit the nginx config of a website", needs: []string{scopeSitesWrite, scopeNginxManage}, changes: true,
		about: "Replace exact pieces of a website's nginx config. Read it first with get_site include=config. nginx tests the result; a config it rejects is never used.",
	}, s.editConfig)
	add(s, tool{
		name: "restore_site_config", title: "Undo a website change", needs: siteWrite, changes: true,
		about: "Bring back a saved version of a website's config, also of a deleted website. Without version it takes the one before the current.",
	}, s.restoreConfig)
	add(s, tool{
		name: "delete_site", title: "Delete a website", needs: siteWrite, changes: true,
		about: "Remove a website from nginx. Its files stay on disk and its config stays saved, so restore_site_config can bring it back.",
	}, s.deleteSite)
	add(s, tool{
		name: "issue_certificate", title: "Get a certificate", needs: []string{scopeSSLWrite}, changes: true, harmless: true, outside: true,
		about: "Get or renew a Let's Encrypt certificate. DNS of the domain must already point to this server and port 80 must be reachable. Let's Encrypt limits failed tries, so test with staging=true when unsure.",
	}, s.issueCertificate)
	add(s, tool{
		name: "reload_nginx", title: "Reload nginx", needs: []string{scopeNginxManage}, changes: true, harmless: true,
		about: "Test the config, then load it without dropping connections. Other tools reload by themselves; use this after a file was changed by hand.",
	}, s.reloadNginx)
	add(s, tool{
		name: "restart_container", title: "Restart a container", needs: []string{scopeDockerManage}, changes: true,
		about: "Restart one Docker container. The app is unavailable while it starts.",
	}, s.restartContainer)
}

// confirmCode ties a confirmation to one exact change: the tool, its
// arguments, and the state before and after. If anything differs on the second
// call the code differs too, and the caller sees a new preview.
func confirmCode(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

type preview struct {
	Changed bool     `json:"changed"`
	Confirm string   `json:"confirm"`
	Next    string   `json:"next"`
	Would   string   `json:"would"`
	Notes   []string `json:"notes,omitempty"`
}

func previewOf(code, given, would string, notes []string) preview {
	p := preview{Confirm: code, Would: would, Notes: notes,
		Next: "Nothing was changed. Show this to the user, then repeat the call with this confirm code."}
	if given != "" {
		p.Next = "Nothing was changed: the confirm code does not match, because the arguments or the config changed since the preview. Check this new preview."
	}
	return p
}

type changeDoc struct {
	Changed  bool     `json:"changed"`
	Did      string   `json:"did"`
	Site     *siteRow `json:"site,omitempty"`
	Reloaded bool     `json:"nginx_reloaded"`
	Notes    []string `json:"notes,omitempty"`
	Undo     string   `json:"undo,omitempty"`
}

// siteChange previews a change to a site or, with the right code, makes it.
// run must behave the same both times apart from writing. toggles says that the
// change is more than what the diff shows.
func (s *session) siteChange(ctx context.Context, toolName, action, target, confirm, verb string, toggles bool, run func(ctx context.Context, dryRun bool) (website.Result, error)) (reply, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	res, err := run(ctx, true)
	if err != nil {
		return reply{}, err
	}
	diff := linediff.Diff(res.Before, res.Config)
	if diff == "" && !toggles {
		return reply{data: changeDoc{Did: "nothing, the website is already like that"}}, nil
	}
	state := map[bool]string{true: "enabled", false: "disabled"}[res.Site.Enabled]
	code := confirmCode(toolName, target, verb, state, res.Before, res.Config)
	if confirm != code {
		return reply{data: previewOf(code, confirm, verb, res.Warnings), text: diff}, nil
	}
	res, err = run(ctx, false)
	s.record(ctx, action, "site", target, err, verb)
	if err != nil {
		return reply{}, err
	}
	doc := changeDoc{Changed: true, Did: verb, Reloaded: res.Reloaded, Notes: res.Warnings}
	if action != "site.delete" {
		r := s.row(res.Site)
		doc.Site = &r
	}
	switch {
	case action == "site.update" && res.Site.Domain != target:
		doc.Undo = "update_site with site=" + res.Site.Domain + " and domain=" + target
	case len(res.Backups) > 0:
		doc.Undo = "restore_site_config with site=" + res.Site.Domain
	}
	return reply{data: doc, text: linediff.Diff(res.Before, res.Config)}, nil
}

func (s *session) folder(root string) string {
	if root != "" && !filepath.IsAbs(root) {
		return filepath.Join(s.WebRoot, root)
	}
	return root
}

type createSiteInput struct {
	Domain   string `json:"domain"`
	Type     string `json:"type"`
	Upstream string `json:"upstream,omitempty" jsonschema:"for proxy: http://container:port"`
	Root     string `json:"root,omitempty" jsonschema:"for static: folder inside the web root; the domain by default"`
	Disabled bool   `json:"disabled,omitempty" jsonschema:"write the config without serving it"`
	Confirm  string `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) createSite(ctx context.Context, in createSiteInput) (reply, error) {
	domain := strings.ToLower(strings.TrimSpace(in.Domain))
	new := website.CreateInput{Domain: domain, Type: in.Type, Active: !in.Disabled}
	verb := "create "
	if in.Type == site.TypeProxy {
		if in.Upstream == "" || in.Root != "" {
			return reply{}, invalid("a proxy website needs upstream, such as http://app:3000, and no root")
		}
		new.Upstream = in.Upstream
		verb += domain + " as a proxy to " + in.Upstream
	} else {
		if in.Upstream != "" {
			return reply{}, invalid("a static website has no upstream, use type=proxy")
		}
		new.Path = s.folder(orElse(in.Root, domain))
		verb += domain + " serving " + new.Path
	}
	if in.Disabled {
		verb += ", disabled"
	}
	return s.siteChange(ctx, "create_site", "site.create", domain, in.Confirm, verb, false, func(ctx context.Context, dry bool) (website.Result, error) {
		new.DryRun = dry
		res, err := s.Website.Create(ctx, new)
		if err == nil && in.Type == site.TypeProxy && dry {
			if host, port, open := s.Doctor.UpstreamAnswers(ctx, in.Upstream); !open {
				res.Warnings = append(res.Warnings, "nothing answers at "+host+":"+port+" right now, so the website would return 502")
			}
		}
		return res, err
	})
}

type updateSiteInput struct {
	Site     string  `json:"site" jsonschema:"domain, alias, or config file name"`
	Upstream *string `json:"upstream,omitempty" jsonschema:"new proxy target"`
	Root     *string `json:"root,omitempty" jsonschema:"new folder"`
	Domain   *string `json:"domain,omitempty" jsonschema:"new main domain"`
	Type     *string `json:"type,omitempty"`
	Enabled  *bool   `json:"enabled,omitempty"`
	Confirm  string  `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) updateSite(ctx context.Context, in updateSiteInput) (reply, error) {
	st, err := s.Sites.Find(ctx, in.Site)
	if err != nil {
		return reply{}, err
	}
	want := st.Type
	var parts []string
	say := func(name string, v *string) {
		if v != nil {
			parts = append(parts, name+" to "+*v)
		}
	}
	if in.Type != nil {
		want = *in.Type
	}
	if in.Root != nil {
		if want == site.TypeProxy {
			return reply{}, invalid("%s is a reverse proxy and has no folder; set upstream, or add type=static", st.Domain)
		}
		p := s.folder(*in.Root)
		in.Root = &p
	}
	if in.Upstream != nil && want == site.TypeStatic {
		return reply{}, invalid("%s is a static website and has no upstream; set root, or add type=proxy", st.Domain)
	}
	say("domain", in.Domain)
	say("type", in.Type)
	say("upstream", in.Upstream)
	say("root", in.Root)
	if in.Enabled != nil {
		parts = append(parts, map[bool]string{true: "enabled", false: "disabled"}[*in.Enabled])
	}
	if len(parts) == 0 {
		return reply{}, invalid("nothing to change, give at least one of upstream, root, domain, type, enabled")
	}
	verb := "set " + st.Domain + " " + strings.Join(parts, ", ")
	toggles := in.Enabled != nil && *in.Enabled != st.Enabled
	return s.siteChange(ctx, "update_site", "site.update", st.Domain, in.Confirm, verb, toggles, func(ctx context.Context, dry bool) (website.Result, error) {
		res, err := s.Website.Update(ctx, st.ID, website.UpdateInput{
			Domain: in.Domain, Path: in.Root, Upstream: in.Upstream, Type: in.Type, Active: in.Enabled, DryRun: dry,
		})
		if err == nil && dry && in.Upstream != nil {
			if host, port, open := s.Doctor.UpstreamAnswers(ctx, *in.Upstream); !open {
				res.Warnings = append(res.Warnings, "nothing answers at "+host+":"+port+" right now")
			}
		}
		return res, err
	})
}

type configEdit struct {
	Find    string `json:"find" jsonschema:"exact text, long enough to occur once"`
	Replace string `json:"replace" jsonschema:"new text, empty to remove"`
}

type editConfigInput struct {
	Site    string       `json:"site" jsonschema:"domain, alias, or config file name"`
	Edits   []configEdit `json:"edits"`
	Confirm string       `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func applyEdits(config string, edits []configEdit) (string, error) {
	if len(edits) == 0 {
		return "", invalid("edits is empty")
	}
	for i, e := range edits {
		if strings.Contains(e.Find, redacted) || strings.Contains(e.Replace, redacted) {
			return "", invalid("edit %d contains %s, which stands for a hidden value. Pick text around it, or let the user edit that line in the panel", i+1, redacted)
		}
		switch n := strings.Count(config, e.Find); {
		case e.Find == "":
			return "", invalid("edit %d has an empty find", i+1)
		case n == 0:
			return "", invalid("edit %d: the config does not contain this text. It must match exactly, including spaces: %s", i+1, cut(e.Find, 200))
		case n > 1:
			return "", invalid("edit %d: this text occurs %d times, include more of the lines around it: %s", i+1, n, cut(e.Find, 200))
		}
		config = strings.Replace(config, e.Find, e.Replace, 1)
	}
	return config, nil
}

func (s *session) editConfig(ctx context.Context, in editConfigInput) (reply, error) {
	st, err := s.Sites.Find(ctx, in.Site)
	if err != nil {
		return reply{}, err
	}
	config, err := applyEdits(st.Content, in.Edits)
	if err != nil {
		return reply{}, err
	}
	hash := nginx.Hash(st.Content)
	return s.siteChange(ctx, "edit_site_config", "site.config.set", st.Domain, in.Confirm, "edit the config of "+st.Domain, false, func(ctx context.Context, dry bool) (website.Result, error) {
		return s.Website.UpdateNginxConfig(ctx, st.ID, website.ConfigInput{Config: config, IfMatch: hash, DryRun: dry})
	})
}

type restoreInput struct {
	Site    string `json:"site" jsonschema:"domain, alias, or config file name"`
	Version string `json:"version,omitempty" jsonschema:"from saved_versions of get_site include=history"`
	Enable  bool   `json:"enable,omitempty" jsonschema:"also serve it, for a deleted or disabled website"`
	Confirm string `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) restoreConfig(ctx context.Context, in restoreInput) (reply, error) {
	conf := strings.TrimSuffix(strings.TrimSpace(in.Site), ".conf")
	st, err := s.Sites.Find(ctx, in.Site)
	switch {
	case err == nil:
		conf = st.Conf
	case apperror.From(err).Code != apperror.CodeNotFound:
		return reply{}, err
	}
	verb := "restore " + conf + " to " + orElse(in.Version, "the version before the current")
	if in.Enable {
		verb += " and enable it"
	}
	return s.siteChange(ctx, "restore_site_config", "site.restore", conf, in.Confirm, verb, in.Enable && !st.Enabled, func(ctx context.Context, dry bool) (website.Result, error) {
		return s.Website.Restore(ctx, conf, in.Version, in.Enable, dry)
	})
}

type deleteSiteInput struct {
	Site    string `json:"site" jsonschema:"domain, alias, or config file name"`
	Confirm string `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) deleteSite(ctx context.Context, in deleteSiteInput) (reply, error) {
	st, err := s.Sites.Find(ctx, in.Site)
	if err != nil {
		return reply{}, err
	}
	verb := "delete " + st.Domain
	if st.Root != "" {
		verb += ", keeping the files in " + st.Root
	}
	return s.siteChange(ctx, "delete_site", "site.delete", st.Domain, in.Confirm, verb, true, func(ctx context.Context, dry bool) (website.Result, error) {
		return s.Website.Delete(ctx, st.ID, false, dry)
	})
}

type issueInput struct {
	Site    string `json:"site" jsonschema:"domain, alias, or config file name"`
	Aliases bool   `json:"include_aliases,omitempty" jsonschema:"cover the aliases too; each needs DNS"`
	Staging bool   `json:"staging,omitempty" jsonschema:"use the Let's Encrypt test environment; browsers do not trust the result"`
	Confirm string `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) issueCertificate(ctx context.Context, in issueInput) (reply, error) {
	st, err := s.Sites.Find(ctx, in.Site)
	if err != nil {
		return reply{}, err
	}
	opt := ssl.IssueOptions{AllNames: in.Aliases, Staging: in.Staging}
	command, err := ssl.CertbotCommand(st, opt)
	if err != nil {
		return reply{}, err
	}
	names := []string{st.Domain}
	if in.Aliases {
		names = append(names, st.Aliases...)
	}
	verb := "get a certificate for " + strings.Join(names, ", ")
	code := confirmCode("issue_certificate", command, nginx.Hash(st.Content))
	if in.Confirm != code {
		notes := []string{"runs: " + command}
		if r := s.row(st); r.Cert == "valid" {
			notes = append(notes, "the current certificate is still valid")
		}
		return reply{data: previewOf(code, in.Confirm, verb, notes)}, nil
	}

	type outcome struct {
		run sqlite.JobRun
		err error
	}
	done := make(chan outcome, 1)
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), certTimeout)
		defer cancel()
		run, err := s.SSL.PrepareCertbot(ctx, st.ID, opt)
		if err == nil {
			s.Worker.Run(ctx, run.ID, nil)
			run, err = s.Jobs.FindByID(context.WithoutCancel(ctx), run.ID)
		}
		if err == nil && run.Status != sqlite.JobStatusOK {
			err = apperror.New(apperror.CodeJobFailed, orElse(run.Error, "certbot "+run.Status))
		}
		s.record(ctx, "ssl.issue", "ssl", st.Domain, err, verb)
		done <- outcome{run, err}
	}()
	select {
	case o := <-done:
		if o.err != nil {
			// certbot's own words name the reason, which the job error does not.
			return reply{}, apperror.New(apperror.From(o.err).Code, apperror.Describe(o.err)+"\n"+tail(o.run.Output, 25))
		}
		if st, err = s.Sites.Get(ctx, st.ID); err != nil {
			return reply{}, err
		}
		r := s.row(st)
		return reply{data: changeDoc{Changed: true, Did: verb, Site: &r, Reloaded: true}}, nil
	case <-time.After(certWait):
		return reply{data: map[string]any{"changed": false, "running": true, "next": "certbot is still working. Call get_site in a minute to see the certificate."}}, nil
	}
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func (s *session) reloadNginx(ctx context.Context, _ noInput) (reply, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	err := s.Nginx.ReloadStrict(ctx)
	s.record(ctx, "nginx.reload", "nginx", "", err, "reload nginx")
	return reply{data: changeDoc{Changed: true, Did: "reload nginx", Reloaded: true}}, err
}

type restartInput struct {
	Container string `json:"container" jsonschema:"container name"`
	Confirm   string `json:"confirm,omitempty" jsonschema:"leave out to see the change; pass the code from that answer to make it"`
}

func (s *session) restartContainer(ctx context.Context, in restartInput) (reply, error) {
	list, err := s.Docker.List(ctx)
	if err != nil {
		return reply{}, err
	}
	for _, c := range list {
		if c.Name != in.Container && !(len(in.Container) >= 12 && strings.HasPrefix(c.ID, in.Container)) {
			continue
		}
		if host, _ := os.Hostname(); host != "" && strings.HasPrefix(c.ID, host) {
			return reply{}, invalid("%s is gosite itself; restarting it would cut this connection and every website. Ask the user to do it", c.Name)
		}
		verb := "restart " + c.Name
		code := confirmCode("restart_container", c.ID)
		if in.Confirm != code {
			return reply{data: previewOf(code, in.Confirm, verb, []string{"it is now: " + c.Status})}, nil
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
		defer cancel()
		err := s.Docker.Restart(ctx, c.ID)
		s.record(ctx, "docker.restart", "container", c.Name, err, verb)
		return reply{data: changeDoc{Changed: true, Did: verb}}, err
	}
	return reply{}, apperror.New(apperror.CodeNotFound, "no container named "+in.Container+", see list_containers")
}
