package cli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ask starts gosite mcp, sends requests one at a time, and returns the answers.
func (l *lab) ask(args []string, requests ...string) []string {
	l.t.Helper()
	in, toServer := io.Pipe()
	fromServer, out := io.Pipe()
	exit := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		exit <- run(context.Background(), l.cfg, args, in, out, &stderr)
		out.Close()
	}()
	lines := bufio.NewScanner(fromServer)
	lines.Buffer(nil, 1<<20)
	var answers []string
	hello := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	for _, r := range append([]string{hello, `{"jsonrpc":"2.0","method":"notifications/initialized"}`}, requests...) {
		_, err := io.WriteString(toServer, r+"\n")
		require.NoError(l.t, err)
		if strings.Contains(r, `"id"`) {
			require.True(l.t, lines.Scan())
			answers = append(answers, lines.Text())
		}
	}
	require.NoError(l.t, toServer.Close())
	assert.False(l.t, lines.Scan(), "standard output carries only answers")
	assert.Equal(l.t, ExitOK, <-exit)
	assert.Empty(l.t, stderr.String())
	return answers
}

func TestMCPOverStdio(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	const tools = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	got := l.ask([]string{"mcp"}, tools, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sites","arguments":{}}}`)
	assert.Contains(t, got[1], `"name":"diagnose_site"`)
	assert.NotContains(t, got[1], `"name":"delete_site"`)
	assert.Contains(t, got[2], "a.example.com")
	assert.Contains(t, l.ask([]string{"mcp", "--allow-changes"}, tools)[1], `"name":"delete_site"`)
}

func TestSkillCommands(t *testing.T) {
	l := newLab(t)
	assert.True(t, strings.HasPrefix(l.text("skill", "show").stdout, "---\nname: gosite\n"))
	assert.Contains(t, l.text("skill", "show", "certificates").stdout, "# Certificates")
	assert.Equal(t, ExitNotFound, l.text("skill", "show", "nope").exit)
	assert.Equal(t, ExitUsage, l.json("skill", "export").exit)
	h, err := tar.NewReader(strings.NewReader(l.text("skill", "export").stdout)).Next()
	require.NoError(t, err)
	assert.Equal(t, "gosite/", h.Name)
}

func TestSiteDiagnose(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com", "--proxy", "http://127.0.0.1:1")
	r := l.json("site", "diagnose", "a.example.com")
	assert.Equal(t, ExitError, r.exit, "it found a cause")
	assert.NotEmpty(t, r.Data["cause"])
	text := l.text("site", "diagnose", "a.example.com").stdout
	assert.Contains(t, text, "FAIL  upstream")
}

func TestTrafficAndLogSearch(t *testing.T) {
	l := newLab(t)
	l.ok("site", "create", "a.example.com")
	dir := filepath.Join(l.Storage, "logs")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	line := `src="1.1.1.1" time_local="` + time.Now().UTC().Format("02/Jan/2006:15:04:05 +0000") + `" status="502" uri_path="/cart" http_method="GET"` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "access-a.example.com.log"), []byte(line+line), 0o644))
	r := l.ok("site", "logs", "a.example.com", "--status", "5xx", "--since", "1h", "--group-by", "path")
	assert.EqualValues(t, 2, r.Data["matched"])
	assert.Contains(t, l.text("site", "logs", "a.example.com", "--status", "5xx", "--group-by", "path").stdout, "/cart")
	assert.Equal(t, ExitInvalid, l.json("site", "logs", "a.example.com", "--since", "soon").exit)

	require.NoError(t, sqlite.NewTrafficMetricsRepository(l.DB).UpsertBucket(context.Background(),
		sqlite.TrafficBucket{BucketTS: time.Now().UTC().Add(-time.Minute), Site: "a.example.com", Requests: 4, S5xx: 1}))
	r = l.ok("traffic", "--sort", "errors")
	assert.EqualValues(t, 25, r.Data["total"].(map[string]any)["percent_5xx"])
	assert.Contains(t, l.text("traffic", "--range", "1h").stdout, "25.0%")
	assert.Equal(t, ExitInvalid, l.json("traffic", "--range", "9y").exit)
}
