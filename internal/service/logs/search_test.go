package logs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type noSites struct{}

func (noSites) List(context.Context) ([]site.Site, error) { return nil, nil }

func search(t *testing.T, name, content string, in SearchInput) SearchResult {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	in.Domain = "a"
	res, err := NewService(dir, noSites{}).Search(context.Background(), in)
	require.NoError(t, err)
	return res
}

const accessLog = `src="1.1.1.1" time_local="27/Dec/2026:10:00:00 +0000" status="200" http_user_agent="A \"q\"" uri_path="/" http_method="GET" request_time="0.011"
src="2.2.2.2" time_local="27/Dec/2026:11:00:00 +0000" status="502" http_user_agent="-" uri_path="/cart" uri_query="id=7" http_method="POST" request_time="1.5"
3.3.3.3 - - [27/Dec/2026:12:00:00 +0000] "GET /cart?x=1 HTTP/1.1" 500 12 "-" "curl/8"
not a log line
`

func TestSearchAccess(t *testing.T) {
	res := search(t, "access-a.log", accessLog, SearchInput{})
	require.Len(t, res.Entries, 4)
	assert.Equal(t, 4, res.Scanned)
	assert.Equal(t, "not a log line", res.Entries[0].Message, "newest first")
	assert.Equal(t, Entry{Time: res.Entries[1].Time, Client: "3.3.3.3", Method: "GET", Path: "/cart", Status: 500, Agent: "curl/8"}, res.Entries[1])
	assert.Equal(t, 1500, res.Entries[2].Millis)
	assert.Equal(t, `A \"q\"`, res.Entries[3].Agent)

	res = search(t, "access-a.log", accessLog, SearchInput{Status: "5xx", GroupBy: "path"})
	assert.Equal(t, 2, res.Matched)
	require.Len(t, res.Groups, 1)
	assert.Equal(t, 2, res.Groups[0].Count)
	assert.Equal(t, 12, res.Groups[0].Last.UTC().Hour())

	assert.Equal(t, 1, search(t, "access-a.log", accessLog, SearchInput{Status: "502"}).Matched)
	assert.Equal(t, 1, search(t, "access-a.log", accessLog, SearchInput{Contains: "ID=7"}).Matched)
	since := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	assert.Equal(t, 3, search(t, "access-a.log", accessLog, SearchInput{Since: since}).Matched)
	assert.Len(t, search(t, "access-a.log", accessLog, SearchInput{Limit: 1}).Entries, 1)
	assert.Zero(t, search(t, "access-a.log", "", SearchInput{}).Scanned)
}

func TestSearchErrorsCountsTheSameCauseOnce(t *testing.T) {
	line := func(client, page string) string {
		return `2026/12/27 10:00:00 [error] 31#31: *9 connect() failed (111: Connection refused) while connecting to upstream, client: ` + client +
			`, server: a, request: "GET ` + page + `?t=1 HTTP/2.0", upstream: "http://10.0.0.5:3000` + page + `", host: "a"` + "\n"
	}
	res := search(t, "error-a.log", line("1.1.1.1", "/a")+line("2.2.2.2", "/b")+"stray\n", SearchInput{Type: "error", GroupBy: "message"})
	require.Len(t, res.Groups, 2)
	assert.Equal(t, 2, res.Groups[0].Count)
	assert.Equal(t, "connect() failed (111: Connection refused) while connecting to upstream, upstream http://10.0.0.5:3000", res.Groups[0].Value)
	res = search(t, "error-a.log", line("1.1.1.1", "/a"), SearchInput{Type: "error"})
	assert.Equal(t, "/a", res.Entries[0].Path)
	assert.Equal(t, "1.1.1.1", res.Entries[0].Client)
}

func TestSearchReadsOnlyTheEnd(t *testing.T) {
	line := `src="1.1.1.1" status="200" uri_path="/` + strings.Repeat("x", 1000) + `" http_method="GET"` + "\n"
	res := search(t, "access-a.log", strings.Repeat(line, scanBytes/len(line)+500), SearchInput{GroupBy: "status"})
	assert.True(t, res.Partial)
	assert.InDelta(t, scanBytes/len(line), res.Scanned, 2)
	assert.Len(t, res.Groups, 1, "the cut line is dropped")
}

func TestSearchRejectsBadInput(t *testing.T) {
	s := NewService(t.TempDir(), noSites{})
	for _, in := range []SearchInput{{Status: "abc"}, {Status: "9xx"}, {Status: "500", Type: "error"}, {GroupBy: "cookie"}, {Type: "other"}, {Domain: "none"}} {
		_, err := s.Search(context.Background(), in)
		assert.Error(t, err, in)
	}
	_, err := s.Search(context.Background(), SearchInput{Domain: "../../etc/passwd"})
	assert.ErrorContains(t, err, "no log file")
}
