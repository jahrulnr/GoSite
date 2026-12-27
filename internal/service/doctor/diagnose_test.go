package doctor_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/gosite/internal/service/doctor"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// diagnose creates a site, lets change edit its config, and diagnoses it
// against a stand-in for nginx that answers with status.
func diagnose(t *testing.T, in website.CreateInput, status int, change func(st *testutil.TestStack)) doctor.Diagnosis {
	t.Helper()
	st := testutil.SetupTestStack(t)
	in.Domain = "a.example.com"
	if in.Type == "" {
		in.Path = filepath.Join(st.WebRoot, "a")
	}
	_, err := st.WebsiteSvc.Create(context.Background(), in)
	require.NoError(t, err)
	if change != nil {
		change(st)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "a.example.com", r.Host)
		w.WriteHeader(status)
	}))
	srv.StartTLS()
	defer srv.Close()
	defer doctor.SetProbeAddr("https", srv.Listener.Addr().String())()
	found, err := st.Sites.Find(context.Background(), "a.example.com")
	require.NoError(t, err)
	d := (&doctor.Service{Nginx: st.Nginx, Sites: st.Sites, SSL: st.SSLSvc}).Diagnose(context.Background(), found, "x")
	assert.NotEmpty(t, d.Cause)
	return d
}

func TestDiagnoseUpstreamOnAnotherPort(t *testing.T) {
	app, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer app.Close()
	_, port, _ := net.SplitHostPort(app.Addr().String())
	defer doctor.SetCommonPorts(port)()
	d := diagnose(t, website.CreateInput{Type: "proxy", Upstream: "http://127.0.0.1:1", Active: true}, 502, nil)
	assert.Contains(t, d.Cause, "nothing listens on port 1")
	assert.Contains(t, d.Cause, "it does answer on port "+port)
	assert.Equal(t, 502, d.Status)
	assert.False(t, d.Healthy)
}

func TestDiagnoseCauses(t *testing.T) {
	app, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer app.Close()
	proxy := website.CreateInput{Type: "proxy", Upstream: "http://" + app.Addr().String(), Active: true}
	gone := website.CreateInput{Type: "proxy", Upstream: "http://no-such-host.invalid:3000", Active: true}
	static := website.CreateInput{Active: true}
	page := func(st *testutil.TestStack) {
		require.NoError(t, os.WriteFile(filepath.Join(st.WebRoot, "a/index.html"), []byte("x"), 0o644))
	}
	for _, tc := range []struct {
		name   string
		in     website.CreateInput
		status int
		change func(*testutil.TestStack)
		want   string
	}{
		{"name", gone, 502, nil, "does not resolve"},
		{"app error", proxy, 500, nil, "the app behind the proxy itself answers 500"},
		{"protocol", proxy, 502, nil, "gets no valid HTTP answer"},
		{"slow", proxy, 504, nil, "does not answer in time"},
		{"denied", static, 403, page, "deny or auth rule"},
		{"missing page", static, 404, page, "answers 404 for /x"},
		{"nginx down", website.CreateInput{}, 200, nil, "nginx is not running"},
		{"broken nginx", static, 200, func(st *testutil.TestStack) {
			page(st)
			st.Cmd.NginxTest = func(string) string {
				return "2026/12/27 10:00:00 [emerg] 9#9: unknown directive \"foo\" in /x:3\nnginx: configuration file test failed"
			}
		}, `changes do not load: unknown directive "foo" in /x:3`},
		{"works", static, 200, page, "the site answers, but its certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := diagnose(t, tc.in, tc.status, tc.change)
			assert.Contains(t, d.Cause, tc.want)
		})
	}
	d := diagnose(t, static, 404, func(st *testutil.TestStack) { require.NoError(t, os.RemoveAll(filepath.Join(st.WebRoot, "a"))) })
	assert.True(t, strings.Contains(d.Cause, "cannot be read"), d.Cause)
	assert.Contains(t, diagnose(t, website.CreateInput{}, 200, nil).Steps, doctor.Step{Check: "site enabled", Detail: "disabled"})
}
