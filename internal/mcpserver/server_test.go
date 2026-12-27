package mcpserver

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/internal/observability/grafanalite"
	"github.com/jahrulnr/gosite/internal/observability/splunklite"
	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/cron"
	"github.com/jahrulnr/gosite/internal/service/docker"
	"github.com/jahrulnr/gosite/internal/service/doctor"
	"github.com/jahrulnr/gosite/internal/service/logs"
	"github.com/jahrulnr/gosite/internal/service/system"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDocker struct {
	list      []contracts.ContainerSummary
	logs      string
	restarted []string
}

func (f *fakeDocker) ListContainers(context.Context) ([]contracts.ContainerSummary, error) {
	return f.list, nil
}
func (f *fakeDocker) RestartContainer(_ context.Context, id string) error {
	f.restarted = append(f.restarted, id)
	return nil
}
func (f *fakeDocker) StopContainer(context.Context, string) error { return nil }
func (f *fakeDocker) ContainerLogs(context.Context, string, int) (string, error) {
	return f.logs, nil
}

type lab struct {
	t       *testing.T
	stack   *testutil.TestStack
	svc     *Service
	docker  *fakeDocker
	metrics *sqlite.TrafficMetricsRepository
	history *sqlite.AuditRepository
	logDir  string
}

func newLab(t *testing.T) *lab {
	st := testutil.SetupTestStack(t)
	l := &lab{t: t, stack: st, docker: &fakeDocker{}, logDir: filepath.Join(st.Storage, "logs"),
		metrics: sqlite.NewTrafficMetricsRepository(st.DB), history: sqlite.NewAuditRepository(st.DB)}
	require.NoError(t, os.MkdirAll(l.logDir, 0o755))
	l.svc = &Service{
		Nginx: st.Nginx, Sites: st.Sites, SSL: st.SSLSvc, Jobs: st.JobRepo, Worker: st.Worker,
		Website: website.NewService(st.Sites, st.Nginx, st.WebRoot, website.WithAutoRepair(false)),
		Cron:    cron.NewService(sqlite.NewCronJobRepository(st.DB), st.JobRepo, st.Worker),
		Logs:    logs.NewService(l.logDir, st.Sites),
		Doctor:  &doctor.Service{Nginx: st.Nginx, Sites: st.Sites, SSL: st.SSLSvc},
		Metrics: grafanalite.NewService(l.metrics), System: system.NewService(l.logDir, nil, system.CommandAdapter{Runner: st.Cmd}),
		Docker: docker.NewService(l.docker), Audit: splunklite.NewAuditWriter(l.history), History: l.history,
		WebRoot: st.WebRoot, Version: "1.2.3",
	}
	return l
}

var everything = append(append([]string{}, ReadScopes...), ChangeScopes...)

func (l *lab) client(scopes ...string) *mcp.ClientSession {
	l.t.Helper()
	a, b := mcp.NewInMemoryTransports()
	srv := l.svc.NewServer(Access{Scopes: scopes, Actor: "mcp:test", Meta: map[string]any{"token_id": "t1"}})
	ss, err := srv.Connect(context.Background(), a, nil)
	require.NoError(l.t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), b, nil)
	require.NoError(l.t, err)
	l.t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })
	return cs
}

func (l *lab) try(cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	l.t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(l.t, err)
	assert.Nil(l.t, res.StructuredContent)
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.(*mcp.TextContent).Text)
	}
	return strings.Join(parts, "\n"), !res.IsError
}

func (l *lab) call(cs *mcp.ClientSession, tool string, args map[string]any) string {
	l.t.Helper()
	out, ok := l.try(cs, tool, args)
	require.True(l.t, ok, out)
	return out
}

func (l *lab) fails(cs *mcp.ClientSession, tool string, args map[string]any) string {
	l.t.Helper()
	out, ok := l.try(cs, tool, args)
	require.False(l.t, ok, out)
	return out
}

var codePattern = regexp.MustCompile(`"confirm":"(\w+)"`)

// confirm runs both steps of a change.
func (l *lab) confirm(cs *mcp.ClientSession, tool string, args map[string]any) (preview, done string) {
	l.t.Helper()
	preview = l.call(cs, tool, args)
	code := codePattern.FindStringSubmatch(preview)
	require.NotNil(l.t, code, preview)
	again := map[string]any{"confirm": code[1]}
	for k, v := range args {
		again[k] = v
	}
	return preview, l.call(cs, tool, again)
}

func (l *lab) config(domain string) string {
	data, err := os.ReadFile(filepath.Join(l.stack.Storage, "webconfig/site.d", domain+".conf"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	require.NoError(l.t, err)
	return string(data)
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	res, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestToolsFollowScopes(t *testing.T) {
	l := newLab(t)
	assert.Equal(t, []string{"container_logs", "diagnose_site", "get_site", "list_containers", "list_cron_jobs", "list_sites",
		"read_guide", "search_logs", "server_overview", "traffic_summary"}, toolNames(t, l.client(ReadScopes...)))
	assert.Equal(t, []string{"read_guide"}, toolNames(t, l.client("plugins:read")))
	assert.NotContains(t, toolNames(t, l.client(scopeSitesRead, scopeSitesWrite)), "edit_site_config", "raw config text also needs nginx:manage")
	assert.Len(t, toolNames(t, l.client(everything...)), 18)

	out := l.call(l.client(scopeSitesRead), "server_overview", nil)
	assert.Contains(t, out, "read-only")
	assert.Contains(t, out, "search_logs needs logs:read")
	assert.NotContains(t, out, "cpu_percent")
}

func TestToolDefinitions(t *testing.T) {
	res, err := newLab(t).client(everything...).ListTools(context.Background(), nil)
	require.NoError(t, err)
	raw, err := json.Marshal(res.Tools)
	require.NoError(t, err)
	assert.Less(t, len(raw), 14_000, "every agent pays for this in each conversation")
	assert.NotContains(t, string(raw), `"null"`)
	for _, tool := range res.Tools {
		schema := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		_, confirm := props["confirm"]
		a := tool.Annotations
		assert.Equal(t, a.ReadOnlyHint, !contains(changeTools, tool.Name), tool.Name)
		assert.Equal(t, confirm, !a.ReadOnlyHint && tool.Name != "reload_nginx", tool.Name)
		assert.NotNil(t, a.DestructiveHint, tool.Name)
	}
}

var changeTools = []string{"create_site", "update_site", "edit_site_config", "restore_site_config", "delete_site", "issue_certificate", "reload_nginx", "restart_container"}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestChangeNeedsMatchingCode(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	args := map[string]any{"domain": "a.example.com", "type": "proxy", "upstream": "http://127.0.0.1:1"}

	first := l.call(cs, "create_site", args)
	assert.Contains(t, first, `"changed":false`)
	assert.Contains(t, first, "+	server_name a.example.com;")
	assert.Contains(t, first, "nothing answers at 127.0.0.1:1")
	assert.Empty(t, l.config("a.example.com"))

	args["confirm"] = "000000000000"
	assert.Contains(t, l.call(cs, "create_site", args), "does not match")
	assert.Empty(t, l.config("a.example.com"))

	// The code is for one exact change.
	args["confirm"] = codePattern.FindStringSubmatch(first)[1]
	args["upstream"] = "http://127.0.0.1:2"
	assert.Contains(t, l.call(cs, "create_site", args), "does not match")
	assert.Empty(t, l.config("a.example.com"))

	args["upstream"] = "http://127.0.0.1:1"
	assert.Contains(t, l.call(cs, "create_site", args), `"changed":true`)
	assert.Contains(t, l.config("a.example.com"), "http://127.0.0.1:1")

	rows, err := l.history.List(context.Background(), sqlite.AuditFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 1, "a preview is not a change")
	assert.Equal(t, "mcp:test", rows[0].UserEmail)
	assert.Equal(t, "site.create", rows[0].Action)
	assert.Contains(t, rows[0].MetaJSON, `"token_id":"t1"`)
}

func TestConfirmExpiresWhenTheFileChanges(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	l.confirm(cs, "create_site", map[string]any{"domain": "a.example.com", "type": "static"})
	args := map[string]any{"site": "a.example.com", "edits": []any{map[string]any{"find": "index index.html;", "replace": "index home.html;"}}}
	code := codePattern.FindStringSubmatch(l.call(cs, "edit_site_config", args))[1]

	path := filepath.Join(l.stack.Storage, "webconfig/site.d/a.example.com.conf")
	require.NoError(t, os.WriteFile(path, []byte("# mine\n"+l.config("a.example.com")), 0o644))
	args["confirm"] = code
	assert.Contains(t, l.call(cs, "edit_site_config", args), "does not match")
	assert.NotContains(t, l.config("a.example.com"), "home.html")
}

func TestEditAndUndo(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	l.confirm(cs, "create_site", map[string]any{"domain": "a.example.com", "type": "static"})
	before := l.config("a.example.com")

	preview, done := l.confirm(cs, "edit_site_config", map[string]any{"site": "a.example.com",
		"edits": []any{map[string]any{"find": "index index.html;", "replace": "index index.html;\n\tclient_max_body_size 50m;"}}})
	assert.Contains(t, preview, "+	client_max_body_size 50m;")
	assert.Contains(t, done, "restore_site_config")
	assert.Contains(t, l.config("a.example.com"), "50m")
	history := l.call(cs, "get_site", map[string]any{"site": "a.example.com", "include": []any{"history"}})
	assert.Contains(t, history, "saved_versions")
	assert.Contains(t, history, `"action":"site.config.set"`)

	l.confirm(cs, "restore_site_config", map[string]any{"site": "a.example.com"})
	assert.Equal(t, before, l.config("a.example.com"))

	l.confirm(cs, "delete_site", map[string]any{"site": "a.example.com"})
	assert.Empty(t, l.config("a.example.com"))
	assert.DirExists(t, filepath.Join(l.stack.WebRoot, "a.example.com"))
	assert.Contains(t, l.call(cs, "get_site", map[string]any{"site": "a.example.com"}), `"deleted":true`)
	l.confirm(cs, "restore_site_config", map[string]any{"site": "a.example.com", "enable": true})
	assert.Equal(t, before, l.config("a.example.com"))
}

func TestApplyEdits(t *testing.T) {
	for _, tc := range []struct {
		edits []configEdit
		want  string
	}{
		{nil, "edits is empty"},
		{[]configEdit{{"", "x"}}, "empty find"},
		{[]configEdit{{"nope", "x"}}, "does not contain"},
		{[]configEdit{{"a;", "x"}}, "occurs 2 times"},
		{[]configEdit{{"token [redacted];", "x"}}, "hidden value"},
		{[]configEdit{{"b;", "[redacted]"}}, "hidden value"},
	} {
		_, err := applyEdits("a; a; b;", tc.edits)
		require.Error(t, err)
		assert.Contains(t, err.Error(), tc.want)
	}
	got, err := applyEdits("a; b;", []configEdit{{"b;", "c;"}, {"c;", "d;"}})
	require.NoError(t, err)
	assert.Equal(t, "a; d;", got)
}

func TestUpdateSite(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	l.confirm(cs, "create_site", map[string]any{"domain": "a.example.com", "type": "proxy", "upstream": "http://127.0.0.1:1"})
	assert.Contains(t, l.fails(cs, "update_site", map[string]any{"site": "a.example.com"}), "nothing to change")
	assert.Contains(t, l.fails(cs, "update_site", map[string]any{"site": "a.example.com", "root": "x"}), "has no folder")
	assert.Contains(t, l.call(cs, "update_site", map[string]any{"site": "a.example.com", "upstream": "http://127.0.0.1:1"}), "already like that")
	assert.Contains(t, l.fails(cs, "update_site", map[string]any{"site": "gone", "enabled": false}), "list_sites")

	_, done := l.confirm(cs, "update_site", map[string]any{"site": "a.example.com", "enabled": false})
	assert.Contains(t, done, `"enabled":false`)
	_, done = l.confirm(cs, "update_site", map[string]any{"site": "a.example.com", "domain": "b.example.com"})
	assert.Contains(t, done, "domain=a.example.com", "undoing a rename is another rename")
}

func TestIssueCertificate(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	l.confirm(cs, "create_site", map[string]any{"domain": "a.example.com", "type": "static"})
	assert.Contains(t, l.call(cs, "issue_certificate", map[string]any{"site": "a.example.com", "staging": true}), "--test-cert -d a.example.com")

	args := map[string]any{"site": "a.example.com"}
	args["confirm"] = codePattern.FindStringSubmatch(l.call(cs, "issue_certificate", args))[1]
	l.stack.Cmd.ShellFail = "DNS problem: NXDOMAIN looking up A"
	assert.Contains(t, l.fails(cs, "issue_certificate", args), "NXDOMAIN", "certbot's own words name the reason")
}

func TestRestartContainer(t *testing.T) {
	l := newLab(t)
	host, err := os.Hostname()
	require.NoError(t, err)
	l.docker.list = []contracts.ContainerSummary{{ID: "abcdef123456789", Name: "my_app.1", State: "running", Status: "Up"}, {ID: host + "ff", Name: "gosite"}}
	cs := l.client(everything...)
	assert.Contains(t, l.fails(cs, "restart_container", map[string]any{"container": "gosite"}), "gosite itself")
	assert.Contains(t, l.fails(cs, "restart_container", map[string]any{"container": "app"}), "list_containers")
	l.call(cs, "restart_container", map[string]any{"container": "my_app.1"})
	assert.Empty(t, l.docker.restarted)
	l.confirm(cs, "restart_container", map[string]any{"container": "my_app.1"})
	assert.Equal(t, []string{"abcdef123456789"}, l.docker.restarted)
}

func TestNothingLeaksSecrets(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	l.confirm(cs, "create_site", map[string]any{"domain": "a.example.com", "type": "proxy", "upstream": "http://127.0.0.1:1"})
	path := filepath.Join(l.stack.Storage, "webconfig/site.d/a.example.com.conf")
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(l.config("a.example.com"), "proxy_set_header Host $host;",
		"proxy_set_header Host $host;\n\t\tproxy_set_header Authorization \"Bearer s3cr3t-value-1\";", 1)), 0o644))
	now := time.Now().UTC().Format("02/Jan/2006:15:04:05 +0000")
	require.NoError(t, os.WriteFile(filepath.Join(l.logDir, "access-a.example.com.log"),
		[]byte(`src="1.2.3.4" time_local="`+now+`" status="500" http_user_agent="x token=s3cr3t-value-2" uri_query="password=s3cr3t-value-3" uri_path="/a" http_method="GET" request_time="0.5"`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(l.logDir, "error-a.example.com.log"),
		[]byte(time.Now().Format("2006/01/02 15:04:05")+` [error] 1#1: *1 boom api_key=s3cr3t-value-4, client: 1.2.3.4, server: a, request: "GET /x?token=s3cr3t-value-5 HTTP/1.1"`+"\n"), 0o644))
	_, err := l.svc.Cron.Create(context.Background(), cron.CreateInput{Name: "b", Payload: "PGPASSWORD=s3cr3t-value-6 dump", RunEvery: "day"})
	require.NoError(t, err)
	l.docker.list = []contracts.ContainerSummary{{ID: "abc", Name: "app", State: "running"}}
	l.docker.logs = "DB_PASSWORD: s3cr3t-value-7\npostgres://u:s3cr3t-value-8@db/x\n\x1b[31mred\x1b[0m\u202e\n"

	site := map[string]any{"site": "a.example.com"}
	edit := map[string]any{"site": "a.example.com", "edits": []any{map[string]any{"find": "proxy_set_header X-Real-IP $remote_addr;", "replace": ""}}}
	for name, args := range map[string]map[string]any{
		"server_overview": nil, "list_sites": nil, "diagnose_site": site, "list_cron_jobs": nil, "traffic_summary": nil,
		"get_site": {"site": "a.example.com", "include": []any{"config", "history"}}, "search_logs": site,
		"container_logs": {"container": "app"}, "edit_site_config": edit, "delete_site": site,
	} {
		out := l.call(cs, name, args)
		assert.NotContains(t, out, "s3cr3t", name)
		assert.NotContains(t, out, "\x1b", name)
		assert.NotContains(t, out, "\u202e", name)
	}
	assert.NotContains(t, l.call(cs, "search_logs", map[string]any{"site": "a.example.com", "log": "error"}), "s3cr3t")
	out := l.call(cs, "search_logs", map[string]any{"site": "a.example.com", "group_by": "path", "status": "5xx"})
	assert.True(t, strings.HasPrefix(out, `{"note":"`), "the warning comes before the text")
	assert.Contains(t, out, `{"value":"/a","count":1`)

	// A config with a hidden value can still be edited around it.
	l.confirm(cs, "edit_site_config", edit)
	assert.Contains(t, l.config("a.example.com"), "s3cr3t-value-1")
}

func TestListSitesPagesAndFilters(t *testing.T) {
	l := newLab(t)
	cs := l.client(everything...)
	for _, d := range []string{"a.example.com", "b.example.com", "c.example.com"} {
		l.confirm(cs, "create_site", map[string]any{"domain": d, "type": "static"})
	}
	out := l.call(cs, "list_sites", map[string]any{"limit": 2})
	assert.Contains(t, out, `"total":3`)
	assert.Contains(t, out, `"next_offset":2`)
	assert.NotContains(t, out, "c.example.com")
	assert.Contains(t, l.call(cs, "list_sites", map[string]any{"offset": 2}), "c.example.com")
	assert.Contains(t, l.call(cs, "list_sites", map[string]any{"offset": 99}), `"sites":[]`)
	assert.Contains(t, l.call(cs, "list_sites", map[string]any{"search": "B.EX"}), `"total":1`)
	assert.Contains(t, l.call(cs, "list_sites", map[string]any{"state": "disabled"}), `"total":0`)
	assert.Contains(t, l.call(cs, "list_sites", map[string]any{"cert_expires_within_days": 30}), `"cert":"unreadable"`, "a certificate nobody can read needs a look")
	assert.Contains(t, l.fails(cs, "list_sites", map[string]any{"bogus": 1}), "bogus")
}

func TestTrafficSummary(t *testing.T) {
	l := newLab(t)
	ts := time.Now().UTC().Add(-time.Minute)
	for _, b := range []sqlite.TrafficBucket{{Site: "busy", Requests: 100, S2xx: 100}, {Site: "broken", Requests: 10, S5xx: 5}} {
		b.BucketTS = ts
		require.NoError(t, l.metrics.UpsertBucket(context.Background(), b))
	}
	cs := l.client(ReadScopes...)
	assert.Regexp(t, `"sites":\[\{"site":"busy"`, l.call(cs, "traffic_summary", nil))
	assert.Regexp(t, `"sites":\[\{"site":"broken","requests":10,"errors_5xx":5,"errors_4xx":0,"percent_5xx":50`, l.call(cs, "traffic_summary", map[string]any{"sort_by": "errors", "range": "1h"}))
}

func TestSkill(t *testing.T) {
	l := newLab(t)
	cs := l.client(ReadScopes...)
	caps := cs.InitializeResult().Capabilities
	assert.Contains(t, caps.Extensions, skillsExtension)
	require.NotNil(t, caps.Resources)

	entry := newSkillEntry()
	assert.Equal(t, skillName, entry.Frontmatter["name"])
	assert.LessOrEqual(t, len(entry.Frontmatter["description"].(string)), 1024)
	total := 0
	for i, r := range entry.Resources {
		res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: r.URI})
		require.NoError(t, err)
		assert.Equal(t, string(skill[i].data), res.Contents[0].Text)
		assert.Equal(t, r.Size, len(res.Contents[0].Text))
		total += r.Size
	}
	assert.Less(t, total, 20_000)
	assert.Contains(t, l.call(cs, "read_guide", map[string]any{"topic": "troubleshooting"}), "## 502")
	assert.Contains(t, l.call(cs, "read_guide", nil), "Pick the tool")

	// The guide names only tools that exist, and links only to its own files.
	known := append(toolNames(t, l.client(everything...)), "server_name")
	for _, f := range skill {
		for _, m := range regexp.MustCompile("`((?:list|get|search|create|update|edit|restore|delete|issue|reload|restart|diagnose|server|traffic|container|read)_[a-z_]+)`").FindAllStringSubmatch(string(f.data), -1) {
			assert.Contains(t, known, m[1], f.path)
		}
		for _, m := range regexp.MustCompile("references/[a-z]+\\.md").FindAllString(string(f.data), -1) {
			_, err := SkillFile(m)
			assert.NoError(t, err)
		}
	}

	var buf bytes.Buffer
	require.NoError(t, ExportSkill(&buf))
	var names []string
	for tr := tar.NewReader(&buf); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, h.Name)
	}
	assert.Contains(t, names, "gosite/SKILL.md")
	assert.Len(t, names, len(skill)+2)
}

func TestHandler(t *testing.T) {
	l := newLab(t)
	var used []string
	srv := httptest.NewServer(l.svc.Handler(func(r *http.Request) (Access, error) {
		if r.Header.Get("Authorization") != "Bearer good" {
			return Access{}, errors.New("bad token")
		}
		return Access{Scopes: ReadScopes, OnUse: func(tool string) { used = append(used, tool) }}, nil
	}))
	defer srv.Close()
	post := func(body string, header ...string) (int, string, http.Header) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for i := 0; i < len(header); i += 2 {
			if header[i] == "Host" {
				req.Host = header[i+1]
			}
			req.Header.Set(header[i], header[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data), res.Header
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`
	code, _, header := post(list)
	assert.Equal(t, 401, code)
	assert.Contains(t, header.Get("WWW-Authenticate"), "Bearer")

	code, body, _ := post(list, "Authorization", "Bearer good", "Host", "panel.example.com")
	assert.Equal(t, 200, code, "a proxy on the same machine passes on the public name")
	assert.Contains(t, body, `"skills":[{"uri":"skill://gosite/SKILL.md"`)
	assert.Contains(t, body, `"resultType":"complete"`)

	code, _, _ = post(list, "Authorization", "Bearer good", "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
	assert.Equal(t, 403, code)
	code, _, _ = post(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"a":"`+strings.Repeat("a", 2<<20)+`"}}}`, "Authorization", "Bearer good")
	assert.Equal(t, 413, code)

	_, body, _ = post(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sites","arguments":{}}}`, "Authorization", "Bearer good")
	assert.Contains(t, body, `total`)
	assert.Equal(t, []string{"list_sites"}, used)
}
