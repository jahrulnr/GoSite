package nginx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jahrulnr/gosite/internal/infra/nginx/nginxconf"
	"github.com/jahrulnr/gosite/pkg/apperror"
)

// Site types derived from a config file.
const (
	SiteStatic = "static"
	SiteProxy  = "proxy"
	// SiteCustom is a config neither template describes, such as PHP-FPM, a
	// bare redirect, or a file that cannot be parsed.
	SiteCustom = "custom"
)

const (
	maxIncludeDepth = 5
	maxIncludeFiles = 50

	danglingLink = "active.d link points at a missing file"
)

// SiteInfo is what one site config file says, read straight from disk.
type SiteInfo struct {
	// Conf is the file name without .conf. It identifies the site.
	Conf string
	// File is the file nginx reads, or would read once the site is enabled.
	File    string
	Enabled bool
	// Domain is the main server_name; Aliases are the other names.
	Domain    string
	Aliases   []string
	Type      string
	Root      string
	Upstream  string
	CertPath  string
	KeyPath   string
	AccessLog string
	ErrorLog  string
	// Problem explains why the file could not be read or parsed.
	Problem string
	Content string
}

// SSL reports whether the site defines a certificate and key.
func (i SiteInfo) SSL() bool { return i.CertPath != "" && i.KeyPath != "" }

// includeLoader returns the files matched by an include pattern, in order.
type includeLoader func(pattern string) []includedFile

type includedFile struct {
	path, content string
}

type siteTree struct {
	servers []*nginxconf.Directive
	primary *nginxconf.Directive
	domain  string

	root     *nginxconf.Directive
	upstream *nginxconf.Directive
	// upstreamArg is the argument of upstream that holds the address.
	upstreamArg int
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// IsHostname reports whether name is a plain DNS name, with no wildcard,
// regex, variable, or shell metacharacter.
func IsHostname(name string) bool {
	return len(name) <= 253 && hostPattern.MatchString(name)
}

// describeSite reads a config file's content. It never fails: a file that
// cannot be parsed comes back as a custom site with Problem set.
func describeSite(conf, content string, load includeLoader) SiteInfo {
	info := SiteInfo{Conf: conf, Domain: conf, Type: SiteCustom, Content: content}
	tree, err := parseSite(conf, content, load)
	if err != nil {
		info.Problem = err.Error()
		return info
	}
	if tree.primary == nil {
		info.Problem = "no server block found"
		return info
	}
	info.Domain = tree.domain
	seen := map[string]bool{info.Domain: true, "": true, "_": true}
	for _, srv := range tree.servers {
		for _, name := range serverNames(srv) {
			if !seen[name] {
				seen[name] = true
				info.Aliases = append(info.Aliases, name)
			}
		}
	}
	info.Type = tree.siteType()
	info.Root = tree.root.Arg(0)
	if info.Type != SiteStatic {
		info.Upstream = tree.upstream.Arg(tree.upstreamArg)
	}
	info.CertPath, info.KeyPath = tree.certificate()
	info.AccessLog = logPath(nginxconf.First(tree.primary.Block, "access_log"))
	info.ErrorLog = logPath(nginxconf.First(tree.primary.Block, "error_log"))
	return info
}

func logPath(d *nginxconf.Directive) string {
	if p := d.Arg(0); filepath.IsAbs(p) && p != os.DevNull {
		return p
	}
	return ""
}

func parseSite(conf, content string, load includeLoader) (*siteTree, error) {
	dirs, err := nginxconf.Parse(content)
	if err != nil {
		return nil, err
	}
	budget := maxIncludeFiles
	dirs = expandIncludes(dirs, load, 0, &budget)

	tree := &siteTree{domain: conf}
	best := -1
	for _, d := range dirs {
		if d.Name != "server" || !d.IsBlock {
			continue
		}
		tree.servers = append(tree.servers, d)
		if score := scoreServer(d, conf); score > best {
			best, tree.primary = score, d
		}
	}
	if tree.primary == nil {
		return tree, nil
	}
	tree.domain = mainName(tree.primary, conf)
	tree.findContent()
	return tree, nil
}

// expandIncludes splices included files into the tree for reading only. The
// spliced directives carry their origin so edits never touch them.
func expandIncludes(dirs []*nginxconf.Directive, load includeLoader, depth int, budget *int) []*nginxconf.Directive {
	if load == nil || depth > maxIncludeDepth {
		return dirs
	}
	out := make([]*nginxconf.Directive, 0, len(dirs))
	for _, d := range dirs {
		if d.IsBlock {
			d.Block = expandIncludes(d.Block, load, depth, budget)
		}
		out = append(out, d)
		if d.Name != "include" || len(d.Args) != 1 {
			continue
		}
		for _, file := range load(d.Arg(0)) {
			if *budget <= 0 {
				break
			}
			*budget--
			included, err := nginxconf.Parse(file.content)
			if err != nil {
				continue
			}
			nginxconf.Walk(included, func(x *nginxconf.Directive) bool {
				x.Origin = file.path
				return true
			})
			out = append(out, expandIncludes(included, load, depth+1, budget)...)
		}
	}
	return out
}

func scoreServer(srv *nginxconf.Directive, conf string) int {
	score := 0
	for _, name := range serverNames(srv) {
		if name == conf {
			score += 4
			break
		}
	}
	nginxconf.Walk(srv.Block, func(d *nginxconf.Directive) bool {
		if d.Name == "root" || d.Name == "alias" || strings.HasSuffix(d.Name, "_pass") {
			score |= 2
		}
		return true
	})
	if listensSSL(srv) {
		score++
	}
	return score
}

func listensSSL(srv *nginxconf.Directive) bool {
	for _, d := range srv.Block {
		if d.Name != "listen" {
			continue
		}
		for _, a := range d.Args {
			if a.Value == "ssl" {
				return true
			}
		}
	}
	return false
}

func serverNames(srv *nginxconf.Directive) []string {
	var out []string
	for _, d := range srv.Block {
		if d.Name == "server_name" {
			for _, a := range d.Args {
				out = append(out, a.Value)
			}
		}
	}
	return out
}

func mainName(srv *nginxconf.Directive, conf string) string {
	names := serverNames(srv)
	for _, name := range names {
		if name == conf {
			return name
		}
	}
	for _, name := range names {
		if name != "_" && IsHostname(name) {
			return name
		}
	}
	return conf
}

// findContent locates the document root and upstream of the primary server.
func (t *siteTree) findContent() {
	t.root = nginxconf.First(t.primary.Block, "root")

	var mainLoc *nginxconf.Directive
	for _, d := range t.primary.Block {
		if d.Name == "location" && len(d.Args) > 0 && d.Args[len(d.Args)-1].Value == "/" {
			mainLoc = d
			break
		}
	}
	if mainLoc != nil {
		if t.root == nil {
			t.root = nginxconf.First(mainLoc.Block, "root")
		}
		if t.setUpstream(mainLoc.Block, [][]*nginxconf.Directive{mainLoc.Block, t.primary.Block}) {
			return
		}
	}
	for _, d := range t.primary.Block {
		if d.Name == "location" && t.setUpstream(d.Block, [][]*nginxconf.Directive{d.Block, t.primary.Block}) {
			return
		}
	}
}

// setUpstream records the proxy_pass target, following `set $x addr;
// proxy_pass $x;` because the shipped template is written that way.
func (t *siteTree) setUpstream(block []*nginxconf.Directive, scopes [][]*nginxconf.Directive) bool {
	pass := nginxconf.First(block, "proxy_pass")
	if pass == nil || len(pass.Args) == 0 {
		return false
	}
	t.upstream, t.upstreamArg = pass, 0
	target := pass.Arg(0)
	if !strings.HasPrefix(target, "$") {
		return true
	}
	name := regexp.MustCompile(`^\$\{?([A-Za-z0-9_]+)\}?`).FindStringSubmatch(target)
	if name == nil {
		return true
	}
	for _, scope := range scopes {
		for _, d := range scope {
			if d.Name == "set" && len(d.Args) == 2 && d.Arg(0) == "$"+name[1] {
				t.upstream, t.upstreamArg = d, 1
				return true
			}
		}
	}
	return true
}

func (t *siteTree) siteType() string {
	app := false
	nginxconf.Walk(t.primary.Block, func(d *nginxconf.Directive) bool {
		switch {
		case d.Name == "fastcgi_pass", d.Name == "uwsgi_pass", d.Name == "scgi_pass", d.Name == "grpc_pass",
			strings.Contains(d.Name, "_by_lua"):
			app = true
		}
		return !app
	})
	mainProxied := false
	for _, d := range t.primary.Block {
		if d.Name == "location" && len(d.Args) > 0 && d.Args[len(d.Args)-1].Value == "/" {
			mainProxied = nginxconf.First(d.Block, "proxy_pass") != nil
			break
		}
	}
	switch {
	case mainProxied:
		return SiteProxy
	case app:
		return SiteCustom
	case t.root != nil:
		return SiteStatic
	case t.upstream != nil:
		return SiteProxy
	default:
		return SiteCustom
	}
}

// certificate prefers the primary server, then any block for the same domain.
func (t *siteTree) certificate() (cert, key string) {
	for _, srv := range append([]*nginxconf.Directive{t.primary}, t.servers...) {
		if srv != t.primary && !hasName(srv, t.domain) {
			continue
		}
		c := nginxconf.First(srv.Block, "ssl_certificate")
		k := nginxconf.First(srv.Block, "ssl_certificate_key")
		if c != nil && k != nil {
			return c.Arg(0), k.Arg(0)
		}
	}
	return "", ""
}

func hasName(srv *nginxconf.Directive, domain string) bool {
	for _, name := range serverNames(srv) {
		if name == domain {
			return true
		}
	}
	return false
}

// SiteEdit lists the values to change. Nil fields stay as they are.
type SiteEdit struct {
	Domain   *string
	Root     *string
	Upstream *string
}

// editSite changes single values in place. Everything else in the file,
// comments included, is preserved byte for byte.
func editSite(conf, content string, load includeLoader, want SiteEdit) (string, error) {
	tree, err := parseSite(conf, content, load)
	if err != nil {
		return "", apperror.New(apperror.CodeConfigUnreadable, "site config cannot be parsed: "+err.Error())
	}
	if tree.primary == nil {
		return "", apperror.New(apperror.CodeConfigUnreadable, "site config has no server block")
	}
	var edits []nginxconf.Edit

	if want.Domain != nil && *want.Domain != tree.domain {
		edits = append(edits, tree.renameEdits(content, tree.domain, *want.Domain)...)
	}
	if want.Root != nil {
		if tree.root == nil {
			return "", customized("root")
		}
		more, err := replaceValue(tree, "root", 0, tree.root, 0, *want.Root)
		if err != nil {
			return "", err
		}
		edits = append(edits, more...)
	}
	if want.Upstream != nil {
		if tree.upstream == nil {
			return "", customized("proxy_pass")
		}
		more, err := replaceValue(tree, tree.upstream.Name, tree.upstreamArg, tree.upstream, tree.upstreamArg, *want.Upstream)
		if err != nil {
			return "", err
		}
		edits = append(edits, more...)
	}
	out, err := nginxconf.Apply(content, edits)
	if err != nil {
		return "", apperror.Wrap(apperror.CodeConfig, "edit site config", err)
	}

	// Read the result back: if it does not say what was asked for, the file is
	// written in a way this editor does not understand.
	newConf := conf
	if want.Domain != nil && conf == tree.domain {
		newConf = *want.Domain
	}
	got := describeSite(newConf, out, load)
	if got.Problem != "" ||
		want.Domain != nil && got.Domain != *want.Domain ||
		want.Root != nil && got.Root != *want.Root ||
		want.Upstream != nil && got.Upstream != *want.Upstream {
		return "", apperror.New(apperror.CodeConfigCustomized, "this config is hand-written in a way that cannot be edited field by field; edit the nginx config directly")
	}
	return out, nil
}

func customized(directive string) error {
	return apperror.New(apperror.CodeConfigCustomized, fmt.Sprintf("the site config has no %s to change; edit the nginx config directly", directive))
}

// replaceValue changes every directive in the primary server that holds the
// same value as target, such as an /api location sharing the upstream.
func replaceValue(tree *siteTree, name string, arg int, target *nginxconf.Directive, targetArg int, value string) ([]nginxconf.Edit, error) {
	old := target.Arg(targetArg)
	if old == value {
		return nil, nil
	}
	if target.Origin != "" {
		return nil, apperror.New(apperror.CodeConfigCustomized, fmt.Sprintf("%s is set in the included file %s; change it there", name, target.Origin))
	}
	var edits []nginxconf.Edit
	nginxconf.Walk(tree.primary.Block, func(d *nginxconf.Directive) bool {
		if d.Origin == "" && d.Name == name && d.Arg(arg) == old && len(d.Args) > arg {
			edits = append(edits, nginxconf.Edit{Start: d.Args[arg].Start, End: d.Args[arg].End, Text: nginxconf.Quote(value)})
		}
		return true
	})
	return edits, nil
}

// renameEdits replaces the domain where the shipped templates put it. Log
// files follow, because log search maps a file name to its site.
func (t *siteTree) renameEdits(content, from, to string) []nginxconf.Edit {
	boundary := regexp.MustCompile(`(^|[^A-Za-z0-9.-])` + regexp.QuoteMeta(from) + `($|[^A-Za-z0-9-])`)
	logName := regexp.MustCompile(`(/(?:access|error)-)` + regexp.QuoteMeta(from) + `(\.log)$`)
	var edits []nginxconf.Edit
	replace := func(a nginxconf.Arg, re *regexp.Regexp) {
		raw := content[a.Start:a.End]
		if out := re.ReplaceAllString(raw, "${1}"+to+"${2}"); out != raw {
			edits = append(edits, nginxconf.Edit{Start: a.Start, End: a.End, Text: out})
		}
	}
	nginxconf.Walk(t.servers, func(d *nginxconf.Directive) bool {
		if d.Origin != "" {
			return false
		}
		switch d.Name {
		case "server_name":
			for _, a := range d.Args {
				if a.Value == from {
					edits = append(edits, nginxconf.Edit{Start: a.Start, End: a.End, Text: to})
				}
			}
		case "if", "return", "rewrite":
			for _, a := range d.Args {
				replace(a, boundary)
			}
		case "access_log", "error_log":
			if len(d.Args) > 0 {
				replace(d.Args[0], logName)
			}
		}
		return true
	})
	return edits
}

// setCertificate points every server block for the site's domain at cert and
// key, and adds a TLS listener when the site has none.
func setCertificate(conf, content string, load includeLoader, cert, key string) (string, error) {
	tree, err := parseSite(conf, content, load)
	if err != nil {
		return "", apperror.New(apperror.CodeConfigUnreadable, "site config cannot be parsed: "+err.Error())
	}
	if tree.primary == nil {
		return "", apperror.New(apperror.CodeConfigUnreadable, "site config has no server block")
	}
	values := map[string]string{"ssl_certificate": cert, "ssl_certificate_key": key}
	var edits []nginxconf.Edit
	var bare []*nginxconf.Directive
	done := false
	for _, srv := range tree.servers {
		if srv != tree.primary && !hasName(srv, tree.domain) {
			continue
		}
		seen := map[string]bool{}
		for _, d := range srv.Block {
			value, ok := values[d.Name]
			if !ok || len(d.Args) == 0 {
				continue
			}
			if d.Origin != "" {
				return "", apperror.New(apperror.CodeConfigCustomized, fmt.Sprintf("%s is set in the included file %s; change it there", d.Name, d.Origin))
			}
			if seen[d.Name] {
				// A second pair (RSA next to ECDSA) belongs to the old certificate.
				edits = append(edits, nginxconf.Edit{Start: d.Start, End: d.End})
				continue
			}
			seen[d.Name] = true
			edits = append(edits, nginxconf.Edit{Start: d.Args[0].Start, End: d.Args[0].End, Text: nginxconf.Quote(value)})
		}
		switch {
		case len(seen) == 2:
			done = true
		case len(seen) == 0 && listensSSL(srv):
			bare = append(bare, srv)
		case len(seen) == 1:
			return "", apperror.New(apperror.CodeConfigCustomized, "ssl_certificate and ssl_certificate_key must both be set; edit the nginx config directly")
		}
	}
	extra := ""
	if !done && len(bare) == 0 {
		bare = append(bare, tree.primary)
		extra = "listen 443 ssl;"
	}
	for _, srv := range bare {
		if srv.Origin != "" {
			return "", apperror.New(apperror.CodeConfigCustomized, "the server block is in the included file "+srv.Origin+"; change it there")
		}
		at, indent := insertionPoint(content, srv)
		var lines []string
		if extra != "" {
			lines = append(lines, extra)
		}
		lines = append(lines, "ssl_certificate "+nginxconf.Quote(cert)+";", "ssl_certificate_key "+nginxconf.Quote(key)+";")
		text := ""
		for _, l := range lines {
			text += "\n" + indent + l
		}
		edits = append(edits, nginxconf.Edit{Start: at, End: at, Text: text})
	}
	return nginxconf.Apply(content, edits)
}

// insertionPoint returns the offset after the last listen (or server_name)
// directive of srv and the indentation used there.
func insertionPoint(content string, srv *nginxconf.Directive) (int, string) {
	at, indent := -1, "\t"
	for _, d := range srv.Block {
		if d.Origin != "" || d.Name != "listen" && d.Name != "server_name" {
			continue
		}
		at = d.End
		lineStart := strings.LastIndexByte(content[:d.Start], '\n') + 1
		if lead := content[lineStart:d.Start]; strings.TrimSpace(lead) == "" {
			indent = lead
		}
	}
	if at < 0 {
		at = srv.Start + strings.IndexByte(content[srv.Start:], '{') + 1
	}
	return at, indent
}

// dropDuplicateReuseport removes reuseport from listeners another live file
// already declares with it. nginx accepts the option once per address and
// rejects the second as "duplicate listen options".
func dropDuplicateReuseport(content string, others []string) string {
	taken := map[string]bool{}
	for _, other := range others {
		dirs, err := nginxconf.Parse(other)
		if err != nil {
			continue
		}
		for _, l := range reuseportListeners(dirs) {
			taken[l.key] = true
		}
	}
	dirs, err := nginxconf.Parse(content)
	if err != nil {
		return content
	}
	var edits []nginxconf.Edit
	for _, l := range reuseportListeners(dirs) {
		if !taken[l.key] {
			taken[l.key] = true
			continue
		}
		start := l.arg.Start
		for start > 0 && (content[start-1] == ' ' || content[start-1] == '\t') {
			start--
		}
		edits = append(edits, nginxconf.Edit{Start: start, End: l.arg.End})
	}
	out, err := nginxconf.Apply(content, edits)
	if err != nil {
		return content
	}
	return out
}

type reuseportListener struct {
	key string
	arg nginxconf.Arg
}

func reuseportListeners(dirs []*nginxconf.Directive) []reuseportListener {
	var out []reuseportListener
	nginxconf.Walk(dirs, func(d *nginxconf.Directive) bool {
		if d.Name != "listen" || len(d.Args) == 0 {
			return d.IsBlock && (d.Name == "server" || d.Name == "http")
		}
		addr := strings.TrimPrefix(d.Arg(0), "*:")
		proto := "tcp"
		var found *nginxconf.Arg
		for i := range d.Args[1:] {
			switch a := &d.Args[1+i]; a.Value {
			case "quic":
				proto = "quic"
			case "reuseport":
				found = a
			}
		}
		if found != nil {
			out = append(out, reuseportListener{key: proto + " " + addr, arg: *found})
		}
		return false
	})
	return out
}

// SameShape reports whether two configs hold the same directives, ignoring
// comments, whitespace, certificate paths, and what certbot adds.
func SameShape(a, b string) bool {
	x, errA := shape(a)
	y, errB := shape(b)
	return errA == nil && errB == nil && x == y
}

func shape(content string) (string, error) {
	dirs, err := nginxconf.Parse(content)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var write func([]*nginxconf.Directive)
	write = func(dirs []*nginxconf.Directive) {
		for _, d := range dirs {
			switch {
			case d.Name == "ssl_certificate", d.Name == "ssl_certificate_key", d.Name == "ssl_dhparam",
				d.Name == "include" && strings.HasSuffix(d.Arg(0), "/options-ssl-nginx.conf"):
				continue
			}
			b.WriteString(d.Name)
			for _, a := range d.Args {
				if d.Name == "listen" && a.Value == "reuseport" {
					continue
				}
				b.WriteString("\x00" + a.Value)
			}
			if d.IsBlock {
				b.WriteString("{")
				write(d.Block)
				b.WriteString("}")
			}
			b.WriteString(";")
		}
	}
	write(dirs)
	return b.String(), nil
}

// loadInclude resolves an include the way nginx does: relative to the
// directory of nginx.conf, with glob support.
func (s *Service) loadInclude(pattern string) []includedFile {
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(filepath.Dir(s.paths.GlobalConf), pattern)
	}
	paths, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	var out []includedFile
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || len(out) >= maxIncludeFiles {
			continue
		}
		if data, err := os.ReadFile(p); err == nil {
			out = append(out, includedFile{path: p, content: string(data)})
		}
	}
	return out
}

// Sites reads every site config from site.d and active.d.
func (s *Service) Sites() ([]SiteInfo, error) {
	names, err := s.confNames()
	if err != nil {
		return nil, err
	}
	out := make([]SiteInfo, 0, len(names))
	for _, conf := range names {
		info, err := s.Site(conf)
		if errors.Is(err, os.ErrNotExist) {
			continue // removed while listing
		}
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

func (s *Service) confNames() ([]string, error) {
	seen := map[string]bool{}
	var names []string
	for _, dir := range []string{s.paths.SiteD, s.paths.ActiveD} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			// The include pattern is *.conf, and a glob skips dot files.
			conf, ok := strings.CutSuffix(e.Name(), ".conf")
			if !ok || conf == "" || strings.HasPrefix(conf, ".") || e.IsDir() || seen[conf] {
				continue
			}
			seen[conf] = true
			names = append(names, conf)
		}
	}
	return names, nil
}

// Site reads one site by its file name without .conf. It returns an error
// wrapping os.ErrNotExist when there is no such file.
func (s *Service) Site(conf string) (SiteInfo, error) {
	if !validConfName(conf) {
		return SiteInfo{}, fmt.Errorf("site %q: %w", conf, os.ErrNotExist)
	}
	sitePath := filepath.Join(s.paths.SiteD, conf+".conf")
	activePath := filepath.Join(s.paths.ActiveD, conf+".conf")

	file, enabled, dangling := sitePath, false, false
	if _, err := os.Lstat(activePath); err == nil {
		enabled = true
		// nginx reads whatever active.d points at, so that is the truth even
		// when site.d holds a different copy.
		if resolved, err := filepath.EvalSymlinks(activePath); err == nil {
			file = resolved
		} else {
			dangling = true
		}
		if same, err := sameFile(file, sitePath); err == nil && same {
			file = sitePath
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && dangling {
			return SiteInfo{Conf: conf, File: activePath, Enabled: true, Domain: conf, Type: SiteCustom, Problem: danglingLink}, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return SiteInfo{}, err
		}
		return SiteInfo{Conf: conf, File: file, Enabled: enabled, Domain: conf, Type: SiteCustom, Problem: err.Error()}, nil
	}
	info := describeSite(conf, string(data), s.loadInclude)
	info.File, info.Enabled = file, enabled
	if dangling {
		info.Problem = danglingLink
	}
	return info, nil
}

func sameFile(a, b string) (bool, error) {
	x, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	y, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(x, y), nil
}

func validConfName(conf string) bool {
	return conf != "" && !strings.HasPrefix(conf, ".") && !strings.ContainsAny(conf, "/\\\x00\n")
}

// EditSite returns the site's config with the given values changed in place.
func (s *Service) EditSite(info SiteInfo, want SiteEdit) (string, error) {
	return editSite(info.Conf, info.Content, s.loadInclude, want)
}

// SetCertificate returns the site's config using cert and key.
func (s *Service) SetCertificate(info SiteInfo, cert, key string) (string, error) {
	return setCertificate(info.Conf, info.Content, s.loadInclude, cert, key)
}
