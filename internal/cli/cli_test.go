package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jahrulnr/gosite/internal/config"
	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/linediff"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lab struct {
	t   *testing.T
	cfg config.Config
	*testutil.TestStack
}

type reply struct {
	exit   int
	stdout string
	stderr string
	OK     bool           `json:"ok"`
	DryRun bool           `json:"dry_run"`
	Data   map[string]any `json:"data"`
	Error  struct {
		Code     string `json:"code"`
		Message  string `json:"message"`
		Hint     string `json:"hint"`
		ExitCode int    `json:"exit_code"`
	} `json:"error"`
	Warnings []string `json:"warnings"`
}

func newLab(t *testing.T) *lab {
	st := testutil.SetupTestStack(t)
	old := newCommandRunner
	newCommandRunner = func() contracts.CommandRunner { return st.Cmd }
	t.Cleanup(func() { newCommandRunner = old })
	migrations, err := filepath.Abs("../../migrations")
	require.NoError(t, err)
	return &lab{t: t, TestStack: st, cfg: config.Config{
		AppEnv: "local", AppVersion: "test", Storage: st.Storage, WebPath: st.WebRoot,
		Database: filepath.Join(st.Storage, "db.sqlite"), EtcDir: filepath.Join(st.Root, "etc"),
		MigrationsDir: migrations, ControlSocket: filepath.Join(st.Root, "s.sock"),
	}}
}

func (l *lab) input(stdin string, args ...string) reply {
	l.t.Helper()
	var out, errOut bytes.Buffer
	r := reply{exit: run(context.Background(), l.cfg, args, strings.NewReader(stdin), &out, &errOut)}
	r.stdout, r.stderr = out.String(), errOut.String()
	return r
}

func (l *lab) text(args ...string) reply { l.t.Helper(); return l.input("", args...) }

// json runs the command with --json and checks standard output is one document.
func (l *lab) json(args ...string) reply { l.t.Helper(); return l.jsonIn("", args...) }

func (l *lab) jsonIn(stdin string, args ...string) reply {
	l.t.Helper()
	r := l.input(stdin, append(args, "--json")...)
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	require.NoError(l.t, dec.Decode(&r), r.stdout+r.stderr)
	require.False(l.t, dec.More(), "more than one JSON document")
	if !r.OK && r.Data == nil {
		require.Equal(l.t, r.exit, r.Error.ExitCode)
	}
	return r
}

func (l *lab) ok(args ...string) reply {
	l.t.Helper()
	r := l.json(args...)
	require.Equal(l.t, ExitOK, r.exit, r.stdout)
	require.True(l.t, r.OK)
	return r
}

func (r reply) site() map[string]any { return r.Data["site"].(map[string]any) }

func TestSiteLifecycle(t *testing.T) {
	l := newLab(t)

	r := l.ok("site", "create", "Shop.Example.com", "--root", "shop", "--name", "My shop")
	assert.Equal(t, "shop.example.com", r.site()["domain"])
	assert.Equal(t, filepath.Join(l.WebRoot, "shop"), r.site()["path"])
	assert.Equal(t, true, r.site()["active"])
	assert.Equal(t, true, r.site()["ssl"])

	r = l.ok("site", "create", "api.example.com", "--proxy", "http://127.0.0.1:1", "--disabled")
	assert.Equal(t, "proxy", r.site()["type"])
	assert.Equal(t, false, r.site()["active"])

	r = l.ok("site", "list")
	assert.Len(t, r.Data["sites"], 2)

	// The panel's service sees exactly the same sites.
	sites, err := l.WebsiteSvc.List(context.Background())
	require.NoError(t, err)
	require.Len(t, sites, 2)

	// Hand edits survive an update.
	conf, err := l.ReadSite("shop.example.com")
	require.NoError(t, err)
	l.WriteSite(t, "shop.example.com", strings.Replace(conf, "server {", "# by hand\nserver {", 1))
	r = l.ok("site", "update", "shop.example.com", "--root", "shop2")
	assert.Contains(t, r.Data["diff"], "+")
	require.Len(t, r.Warnings, 1)
	assert.Contains(t, r.Warnings[0], "does not exist yet")
	conf, _ = l.ReadSite("shop.example.com")
	assert.Contains(t, conf, "# by hand")
	assert.Contains(t, conf, filepath.Join(l.WebRoot, "shop2"))

	r = l.ok("site", "disable", "shop.example.com")
	assert.Equal(t, false, r.site()["active"])
	r = l.ok("site", "enable", strconv.Itoa(int(r.site()["id"].(float64))))
	assert.Equal(t, true, r.site()["active"])
	assert.Contains(t, l.text("site", "enable", "shop.example.com").stdout, "already enabled")

	l.ok("site", "delete", "shop.example.com")
	assert.Equal(t, 3, l.json("site", "show", "shop.example.com").exit)
	assert.DirExists(t, filepath.Join(l.WebRoot, "shop"), "files stay")

	l.ok("site", "restore", "shop.example.com", "--enable")
	r = l.ok("site", "show", "shop.example.com")
	assert.Equal(t, true, r.Data["active"])
}

func TestDryRunChangesNothing(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	before := snapshotTree(t, l.Storage)

	r := l.ok("site", "create", "b.example.com", "--dry-run")
	assert.True(t, r.DryRun)
	assert.Contains(t, r.Data["diff"], "+server {")
	l.ok("site", "update", "a.example.com", "--domain", "c.example.com", "--dry-run")
	l.ok("site", "disable", "a.example.com", "--dry-run")
	l.ok("site", "delete", "a.example.com", "--files", "--dry-run")
	l.ok("ssl", "issue", "a.example.com", "--dry-run")
	l.ok("cron", "add", "--name", "x", "--every", "day", "--command", "true", "--dry-run")
	l.ok("nginx", "reload", "--dry-run")

	assert.Equal(t, before, snapshotTree(t, l.Storage))
	assert.DirExists(t, filepath.Join(l.WebRoot, "a.example.com"))
	assert.NoDirExists(t, filepath.Join(l.WebRoot, "b.example.com"))
	assert.Len(t, l.ok("cron", "list").Data["cronjobs"], 0)
}

func snapshotTree(t *testing.T, root string) map[string]string {
	out := map[string]string{}
	require.NoError(t, filepath.Walk(filepath.Join(root, "webconfig"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		out[p] = string(data)
		return err
	}))
	return out
}

func TestExitCodesAndErrors(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	l.ok("site", "create", "p.example.com", "--proxy", "http://127.0.0.1:1")

	for _, tc := range []struct {
		args []string
		exit int
		code string
	}{
		{[]string{"site", "frobnicate"}, ExitUsage, "USAGE"},
		{[]string{"nope"}, ExitUsage, "USAGE"},
		{[]string{"site", "show"}, ExitUsage, "USAGE"},
		{[]string{"site", "show", "a", "b"}, ExitUsage, "USAGE"},
		{[]string{"site", "list", "--wat"}, ExitUsage, "USAGE"},
		{[]string{"site", "create", "x.example.com", "--root", "x", "--proxy", "http://y"}, ExitUsage, "USAGE"},
		{[]string{"site", "update", "a.example.com"}, ExitUsage, "USAGE"},
		{[]string{"site", "update", "a.example.com", "--proxy", "http://x:1"}, ExitUsage, "USAGE"},
		{[]string{"site", "update", "p.example.com", "--root", "x"}, ExitUsage, "USAGE"},
		{[]string{"site", "delete", "a.example.com", "--files"}, ExitUsage, "USAGE"},
		{[]string{"cron", "run", "abc"}, ExitUsage, "USAGE"},
		{[]string{"site", "show", "missing.example.com"}, ExitNotFound, "NOT_FOUND"},
		{[]string{"site", "restore", "never.example.com"}, ExitNotFound, "NOT_FOUND"},
		{[]string{"cron", "delete", "99"}, ExitNotFound, "NOT_FOUND"},
		{[]string{"site", "create", "bad domain"}, ExitInvalid, "DOMAIN_INVALID"},
		{[]string{"site", "create", "x.example.com", "--root", "/etc"}, ExitInvalid, "PATH_INVALID"},
		{[]string{"cron", "add", "--name", "x", "--every", "never", "--command", "true"}, ExitInvalid, "CRON_INVALID"},
		{[]string{"site", "create", "a.example.com", "--root", "other"}, ExitConflict, "CONFLICT"},
		{[]string{"site", "config", "set", "a.example.com", "--file", "-", "--if-match", "stale"}, ExitConflict, "CONFIG_CHANGED"},
	} {
		r := l.jsonIn("server { listen 80; server_name a.example.com; }", tc.args...)
		assert.Equal(t, tc.exit, r.exit, "%v: %s", tc.args, r.stdout)
		assert.Equal(t, tc.code, r.Error.Code, "%v", tc.args)
		assert.NotEmpty(t, r.Error.Message)

		text := l.input("server { listen 80; server_name a.example.com; }", tc.args...)
		assert.Equal(t, tc.exit, text.exit)
		assert.Empty(t, text.stdout, "errors go to standard error")
		assert.Contains(t, text.stderr, "gosite: ")
	}
}

func TestRejectedConfigIsRolledBack(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	before, _ := l.ReadSite("a.example.com")
	l.Cmd.NginxTest = func(conf string) string {
		// The config under test includes a staged copy of the sites.
		main, _ := os.ReadFile(conf)
		for _, line := range strings.Split(string(main), "\n") {
			if !strings.Contains(line, "gosite-stage-") {
				continue
			}
			files, _ := filepath.Glob(strings.TrimSuffix(strings.Fields(line)[1], ";"))
			for _, f := range files {
				if data, _ := os.ReadFile(f); bytes.Contains(data, []byte("bogus_directive")) {
					return "nginx: [emerg] unknown directive \"bogus_directive\" in " + f + ":3"
				}
			}
		}
		return ""
	}
	got := l.ok("site", "config", "get", "a.example.com")
	assert.Equal(t, before, got.Data["config"])

	bad := strings.Replace(before, "server {", "server {\n  bogus_directive on;", 1)
	r := l.jsonIn(bad, "site", "config", "set", "a.example.com", "--file", "-", "--if-match", got.Data["hash"].(string))
	assert.Equal(t, ExitNginx, r.exit, r.stdout)
	assert.Contains(t, r.Error.Message, "bogus_directive")
	after, _ := l.ReadSite("a.example.com")
	assert.Equal(t, before, after)

	good := strings.Replace(before, "server {", "# note\nserver {", 1)
	r = l.jsonIn(good, "site", "config", "set", "a.example.com", "--file", "-", "--if-match", got.Data["hash"].(string))
	require.Equal(t, ExitOK, r.exit, r.stdout)
	assert.Contains(t, r.Data["diff"], "+# note")
	assert.NotEmpty(t, l.ok("site", "config", "backups", "a.example.com").Data["backups"])
}

func TestDoctorFindsRealProblems(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com", "--proxy", "http://127.0.0.1:1")
	l.WriteSite(t, "broken", "server { listen 80; server_name broken.example.com;")
	require.NoError(t, os.Symlink(filepath.Join(l.Nginx.Paths().SiteD, "gone.conf"), filepath.Join(l.Nginx.Paths().ActiveD, "gone.conf")))

	l.WriteSite(t, "old", "server {\n\t# gosite-repair: listen 443 quic reuseport;\n\tlisten 443 ssl;\n\tserver_name old.example.com;\n}\n")

	r := l.json("doctor")
	assert.Equal(t, ExitError, r.exit)
	assert.False(t, r.OK)
	checks := map[string]string{}
	for _, f := range r.Data["findings"].([]any) {
		m := f.(map[string]any)
		checks[m["check"].(string)+" "+str(m["subject"])] = m["level"].(string)
	}
	assert.Equal(t, "warning", checks["upstream a.example.com"], "%v", checks)
	assert.Equal(t, "warning", checks["http3 old.example.com"], "%v", checks)
	assert.NotContains(t, checks, "auto-repair old.example.com")
	assert.Equal(t, "warning", checks["server "], "%v", checks)
	assert.Equal(t, "warning", checks["site-config broken"], "a disabled broken file is only a warning: %v", checks)
	assert.Equal(t, "error", checks["site-config gone"], "%v", checks)
}

func str(v any) string { s, _ := v.(string); return s }

func TestCronCommands(t *testing.T) {
	l := newLab(t)
	r := l.ok("cron", "add", "--name", "backup", "--every", "day", "--command", "echo hi")
	id := strconv.Itoa(int(r.Data["id"].(float64)))
	l.ok("cron", "update", id, "--name", "nightly")
	jobs := l.ok("cron", "list").Data["cronjobs"].([]any)
	require.Len(t, jobs, 1)
	job := jobs[0].(map[string]any)
	assert.Equal(t, "nightly", job["name"])
	assert.Equal(t, "echo hi", job["command"], "values not given stay")
	r = l.ok("cron", "run", id)
	assert.Equal(t, "ok", r.Data["status"])
	l.ok("cron", "delete", id)
}

func TestChangesAreAudited(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	l.ok("site", "list")
	l.json("site", "create", "a.example.com", "--root", "zz")
	rows, err := l.DB.Query("SELECT user_email, action, resource_id, status FROM audit_logs ORDER BY id")
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var a, b, c, d string
		require.NoError(t, rows.Scan(&a, &b, &c, &d))
		got = append(got, strings.Join([]string{a, b, c, d}, " "))
	}
	assert.Equal(t, []string{"cli site.create a.example.com ok", "cli site.create a.example.com failed"}, got)
}

func TestNeverPrintsPrivateKeys(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	for _, args := range [][]string{{"site", "show", "a.example.com"}, {"ssl", "show", "a.example.com"}, {"ssl", "list"}} {
		r := l.ok(args...)
		assert.NotContains(t, r.stdout, "PRIVATE KEY")
	}
}

func TestOutsideTheContainer(t *testing.T) {
	l := newLab(t)
	l.cfg.Storage = filepath.Join(l.Root, "nowhere")
	r := l.json("site", "list")
	assert.Equal(t, ExitPermission, r.exit)
	assert.Equal(t, "PERMISSION_DENIED", r.Error.Code)
	assert.NotEmpty(t, r.Error.Hint)
}

func TestHelp(t *testing.T) {
	l := newLab(t)
	r := l.json("help")
	assert.Len(t, r.Data["commands"], len(commands()))
	assert.Equal(t, ExitOK, l.text("help", "site", "create").exit)
	assert.Contains(t, l.text("site", "create", "--help").stdout, "--proxy")
	assert.Contains(t, l.text("help", "site").stdout, "gosite site create")
	assert.Equal(t, ExitUsage, l.text().exit)
	for _, c := range commands() {
		assert.NotNil(t, c.run, c.name)
		assert.NotEmpty(t, c.summary, c.name)
	}
}

func TestParseMixed(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	assert.Equal(t, ExitOK, l.text("site", "show", "--json", "a.example.com").exit)
	assert.Equal(t, ExitOK, l.text("site", "show", "a.example.com", "--json").exit)
	assert.Equal(t, ExitNotFound, l.text("site", "show", "--", "--json").exit)
}

func TestDiff(t *testing.T) {
	assert.Empty(t, linediff.Diff("a\nb\n", "a\nb\n"))
	assert.Equal(t, "@@ line 1 @@\n a\n-b\n+c\n d\n", linediff.Diff("a\nb\nd\n", "a\nc\nd\n"))
	assert.Equal(t, "@@ line 1 @@\n+a\n+b\n", linediff.Diff("", "a\nb\n"))
	assert.Equal(t, "@@ line 1 @@\n-a\n-b\n", linediff.Diff("a\nb\n", ""))
}
