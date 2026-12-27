package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/linediff"
	"github.com/jahrulnr/gosite/internal/observability/grafanalite"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/logs"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// siteDoc uses the field names of the HTTP API and adds file locations.
type siteDoc struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Domain   string   `json:"domain"`
	Aliases  []string `json:"aliases"`
	Type     string   `json:"type"`
	Path     string   `json:"path,omitempty"`
	Upstream string   `json:"upstream,omitempty"`
	SSL      bool     `json:"ssl"`
	Active   bool     `json:"active"`
	Conf     string   `json:"conf"`
	File     string   `json:"file"`
	Problem  string   `json:"problem,omitempty"`
}

func newSiteDoc(s site.Site) siteDoc {
	d := siteDoc{
		ID: s.ID, Name: s.Name, Domain: s.Domain, Aliases: s.Aliases, Type: s.Type, Path: s.Root, Upstream: s.Upstream,
		SSL: s.SSL(), Active: s.Enabled, Conf: s.Conf, File: s.File, Problem: s.Problem,
	}
	if d.Aliases == nil {
		d.Aliases = []string{}
	}
	return d
}

// changeDoc describes a change, or what a dry run would do.
type changeDoc struct {
	Site     siteDoc              `json:"site"`
	Changed  bool                 `json:"changed"`
	Reloaded bool                 `json:"reloaded"`
	Diff     string               `json:"diff,omitempty"`
	Backups  []string             `json:"backups,omitempty"`
	Repairs  []nginx.RepairAction `json:"repairs,omitempty"`
}

func (c *call) changed(verb string, res website.Result) output {
	c.warnings = append(c.warnings, res.Warnings...)
	doc := changeDoc{
		Site: newSiteDoc(res.Site), Reloaded: res.Reloaded, Backups: res.Backups, Repairs: res.Repairs,
		Diff: linediff.Diff(res.Before, res.Config),
	}
	doc.Changed = doc.Diff != "" || res.Reloaded
	return output{data: doc, text: func(w io.Writer) {
		fmt.Fprintf(w, "%s %s\n", verb, res.Site.Domain)
		if doc.Diff != "" {
			fmt.Fprint(w, doc.Diff)
		}
		for _, r := range res.Repairs {
			fmt.Fprintf(w, "repaired %s:%d %s: %s\n", r.File, r.Line, r.Reason, r.Fix)
		}
		for _, b := range res.Backups {
			fmt.Fprintln(w, "backup:", b)
		}
	}}
}

func (c *call) site() (*services, site.Site, error) {
	s, err := c.open(false)
	if err != nil {
		return nil, site.Site{}, err
	}
	st, err := s.sites.Find(c.ctx, c.args[0])
	return s, st, err
}

func siteList(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	sites, err := s.sites.List(c.ctx)
	if err != nil {
		return output{}, err
	}
	docs := make([]siteDoc, len(sites))
	rows := make([][]string, len(sites))
	for i, st := range sites {
		docs[i] = newSiteDoc(st)
		target := st.Upstream
		if target == "" {
			target = st.Root
		}
		state := "disabled"
		if st.Enabled {
			state = "enabled"
		}
		if st.Problem != "" {
			state += " (problem)"
		}
		tls := "no"
		if st.SSL() {
			tls = "yes"
		}
		rows[i] = []string{strconv.FormatInt(st.ID, 10), st.Domain, st.Type, state, tls, target}
		if st.Problem != "" {
			c.warn("%s: %s", st.File, st.Problem)
		}
	}
	return output{data: map[string]any{"sites": docs}, text: func(w io.Writer) {
		table(w, "ID|DOMAIN|TYPE|STATE|SSL|TARGET", rows)
	}}, nil
}

func siteShow(c *call) (output, error) {
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	doc := struct {
		siteDoc
		Certificate any    `json:"certificate"`
		AccessLog   string `json:"access_log,omitempty"`
		ErrorLog    string `json:"error_log,omitempty"`
		ConfigHash  string `json:"config_hash"`
	}{siteDoc: newSiteDoc(st), AccessLog: st.AccessLog, ErrorLog: st.ErrorLog, ConfigHash: nginx.Hash(st.Content)}
	if st.SSL() {
		doc.Certificate = newCertDoc(st, s.ssl.Describe(st))
	}
	return output{data: doc, text: func(w io.Writer) {
		rows := [][]string{{"id", strconv.FormatInt(st.ID, 10)}, {"name", st.Name}, {"aliases", strings.Join(st.Aliases, " ")}, {"type", st.Type},
			{"root", st.Root}, {"upstream", st.Upstream}, {"enabled", strconv.FormatBool(st.Enabled)}, {"file", st.File},
			{"certificate", st.CertPath}, {"access log", st.AccessLog}, {"error log", st.ErrorLog}, {"problem", st.Problem}}
		shown := rows[:0]
		for _, r := range rows {
			if r[1] != "" {
				shown = append(shown, r)
			}
		}
		table(w, "domain|"+st.Domain, shown)
	}}, nil
}

func siteCreate(c *call) (output, error) {
	in := website.CreateInput{Name: c.value("name"), Domain: c.args[0], Active: !c.on("disabled"), DryRun: c.dryRun}
	root, proxy := c.set("root"), c.set("proxy")
	switch {
	case root != nil && proxy != nil:
		return output{}, usagef("use --root for a static site or --proxy for a reverse proxy, not both")
	case proxy != nil:
		in.Type, in.Upstream = site.TypeProxy, *proxy
	case root != nil:
		in.Path = absolute(*root, c.cfg.WebPath)
	default:
		in.Path = filepath.Join(c.cfg.WebPath, strings.ToLower(in.Domain))
	}
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	res, err := s.website.Create(c.ctx, in)
	if err != nil {
		return output{}, err
	}
	return c.changed("created", res), nil
}

// absolute lets --root take a folder name inside the web root.
func absolute(path, webRoot string) string {
	if path != "" && !filepath.IsAbs(path) {
		return filepath.Join(webRoot, path)
	}
	return path
}

func siteUpdate(c *call) (output, error) {
	in := website.UpdateInput{
		Name: c.set("name"), Domain: c.set("domain"), Path: c.set("root"), Upstream: c.set("proxy"), Type: c.set("type"),
		Force: c.on("force"), DryRun: c.dryRun,
	}
	if in.Name == nil && in.Domain == nil && in.Path == nil && in.Upstream == nil && in.Type == nil {
		return output{}, usagef("nothing to change, give at least one of --domain --root --proxy --type --name")
	}
	if in.Path != nil {
		p := absolute(*in.Path, c.cfg.WebPath)
		in.Path = &p
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	// The panel ignores fields that do not fit the type. Someone who typed
	// them wants to know instead.
	want := st.Type
	if in.Type != nil {
		want = *in.Type
	}
	if in.Path != nil && want == site.TypeProxy {
		return output{}, usagef("%s is a reverse proxy and has no root, use --proxy, or add --type static", st.Domain)
	}
	if in.Upstream != nil && want == site.TypeStatic {
		return output{}, usagef("%s is a static site and has no upstream, use --root, or add --type proxy", st.Domain)
	}
	res, err := s.website.Update(c.ctx, st.ID, in)
	if err != nil {
		return output{}, err
	}
	return c.changed("updated", res), nil
}

func (c *call) setActive(active, repair bool) (output, error) {
	if _, err := c.open(repair); err != nil {
		return output{}, err
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	res, err := s.website.Update(c.ctx, st.ID, website.UpdateInput{Active: &active, DryRun: c.dryRun})
	if err != nil {
		return output{}, err
	}
	verb := "disabled"
	if active {
		verb = "enabled"
	}
	if st.Enabled == active {
		verb = "already " + verb
	}
	return c.changed(verb, res), nil
}

func siteEnable(c *call) (output, error)  { return c.setActive(true, c.on("repair")) }
func siteDisable(c *call) (output, error) { return c.setActive(false, false) }

func siteDelete(c *call) (output, error) {
	files := c.on("files")
	if files && !c.on("yes") && !c.dryRun {
		return output{}, usagef("--files deletes the document root for good, add --yes to confirm or --dry-run to look first")
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	res, err := s.website.Delete(c.ctx, st.ID, files, c.dryRun)
	if err != nil {
		return output{}, err
	}
	out := c.changed("deleted", res)
	if files && st.Root != "" {
		doc := out.data.(changeDoc)
		out.data = struct {
			changeDoc
			DeletedFiles string `json:"deleted_files"`
		}{doc, st.Root}
	}
	return out, nil
}

func configGet(c *call) (output, error) {
	_, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	return output{
		data: map[string]any{"file": st.File, "hash": nginx.Hash(st.Content), "config": st.Content, "problem": st.Problem},
		text: func(w io.Writer) { fmt.Fprint(w, st.Content) },
	}, nil
}

// readFile reads --file, with - meaning standard input.
func (c *call) readFile(flagName string) (string, error) {
	path := c.set(flagName)
	if path == nil || *path == "" {
		return "", usagef("--%s is required, use - for standard input", flagName)
	}
	if *path == "-" {
		data, err := io.ReadAll(io.LimitReader(c.stdin, 8<<20))
		return string(data), err
	}
	data, err := os.ReadFile(*path)
	if err != nil {
		return "", apperror.New(apperror.CodeInvalidInput, err.Error())
	}
	return string(data), nil
}

func configSet(c *call) (output, error) {
	content, err := c.readFile("file")
	if err != nil {
		return output{}, err
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	res, err := s.website.UpdateNginxConfig(c.ctx, st.ID, website.ConfigInput{Config: content, IfMatch: c.value("if-match"), DryRun: c.dryRun})
	if err != nil {
		return output{}, err
	}
	return c.changed("updated", res), nil
}

// confOf accepts the name of a deleted site, which no longer resolves.
func (c *call) confOf() (*services, string, error) {
	s, st, err := c.site()
	if err == nil {
		return s, st.Conf, nil
	}
	if s != nil && apperror.From(err).Code == apperror.CodeNotFound {
		return s, strings.TrimSuffix(c.args[0], ".conf"), nil
	}
	return nil, "", err
}

func configBackups(c *call) (output, error) {
	s, conf, err := c.confOf()
	if err != nil {
		return output{}, err
	}
	list, err := s.nginx.Backups(conf)
	if err != nil {
		return output{}, err
	}
	if list == nil {
		list = []nginx.Backup{}
	}
	return output{data: map[string]any{"conf": conf, "backups": list}, text: func(w io.Writer) {
		rows := make([][]string, len(list))
		for i, b := range list {
			rows[i] = []string{b.Name, b.SavedAt.Local().Format(time.DateTime), b.Hash}
		}
		table(w, "BACKUP|SAVED|HASH", rows)
	}}, nil
}

func siteRestore(c *call) (output, error) {
	s, conf, err := c.confOf()
	if err != nil {
		return output{}, err
	}
	res, err := s.website.Restore(c.ctx, conf, c.value("backup"), c.on("enable"), c.dryRun)
	if err != nil {
		return output{}, err
	}
	return c.changed("restored", res), nil
}

func siteLogs(c *call) (output, error) {
	lines := 100
	if v := c.set("lines"); v != nil {
		n, err := strconv.Atoi(*v)
		if err != nil || n < 1 {
			return output{}, usagef("--lines must be a positive number")
		}
		lines = n
	}
	s, st, err := c.site()
	if err != nil {
		return output{}, err
	}
	kind := "access"
	if c.on("error") {
		kind = "error"
	}
	if c.set("status") != nil || c.set("contains") != nil || c.set("since") != nil || c.set("group-by") != nil {
		return c.searchLogs(s, logs.SearchInput{
			Domain: st.Domain, Type: kind, Status: c.value("status"), Contains: c.value("contains"), GroupBy: c.value("group-by"), Limit: lines,
		})
	}
	res, err := s.logs.Tail(c.ctx, logs.TailInput{Domain: st.Domain, Type: kind, Tail: lines})
	if err != nil {
		return output{}, err
	}
	if res.Lines == nil {
		res.Lines = []string{}
	}
	return output{data: map[string]any{"file": res.Path, "lines": res.Lines}, text: func(w io.Writer) {
		for _, l := range res.Lines {
			fmt.Fprintln(w, l)
		}
	}}, nil
}

func (c *call) searchLogs(s *services, in logs.SearchInput) (output, error) {
	var err error
	if in.Since, err = logs.ParseSince(c.value("since")); err != nil {
		return output{}, err
	}
	res, err := s.logs.Search(c.ctx, in)
	if err != nil {
		return output{}, err
	}
	if res.Partial {
		c.warn("only the end of %s was searched", res.Path)
	}
	doc := struct {
		File    string       `json:"file"`
		From    *time.Time   `json:"from"`
		Scanned int          `json:"lines_read"`
		Matched int          `json:"matched"`
		Groups  []logs.Group `json:"groups,omitempty"`
		Entries []logs.Entry `json:"entries,omitempty"`
	}{res.Path, res.From, res.Scanned, res.Matched, res.Groups, res.Entries}
	return output{data: doc, text: func(w io.Writer) {
		when := func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.Local().Format(time.DateTime)
		}
		var rows [][]string
		if in.GroupBy != "" {
			for _, g := range res.Groups {
				rows = append(rows, []string{strconv.Itoa(g.Count), g.Value, when(g.Last)})
			}
			table(w, "COUNT|"+strings.ToUpper(in.GroupBy)+"|LAST", rows)
			return
		}
		for _, e := range res.Entries {
			rows = append(rows, []string{when(e.Time), strconv.Itoa(e.Status), e.Client, e.Method, e.Path, e.Message + e.Agent})
		}
		table(w, "TIME|STATUS|CLIENT|METHOD|PATH|MESSAGE", rows)
	}}, nil
}

func runTraffic(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	span := c.value("range")
	if span == "" {
		span = "24h"
	}
	all, sites, err := grafanalite.NewService(sqlite.NewTrafficMetricsRepository(s.db)).Ranking(c.ctx, span, c.value("sort"))
	if err != nil {
		return output{}, err
	}
	return output{data: map[string]any{"range": span, "total": all, "sites": sites}, text: func(w io.Writer) {
		var rows [][]string
		for _, t := range append(sites, all) {
			rows = append(rows, []string{t.Site, strconv.Itoa(t.Requests), strconv.Itoa(t.S5xx), strconv.Itoa(t.S4xx),
				strconv.FormatFloat(t.Percent, 'f', 1, 64) + "%", strconv.Itoa(t.Bytes)})
		}
		table(w, "SITE|REQUESTS|5XX|4XX|5XX SHARE|BYTES", rows)
	}}, nil
}

func siteExportLegacy(c *call) (output, error) {
	s, err := c.open(false)
	if err != nil {
		return output{}, err
	}
	if c.dryRun {
		sites, err := s.sites.List(c.ctx)
		return output{data: map[string]any{"exported": len(sites)}}, err
	}
	n, err := s.sites.ExportLegacy(c.ctx, c.cfg.WebPath)
	if err != nil {
		return output{}, err
	}
	return output{data: map[string]any{"exported": n}, text: func(w io.Writer) {
		fmt.Fprintf(w, "exported %d sites, an older gosite can start from this database now\n", n)
	}}, nil
}
