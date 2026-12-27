package nginx_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderStatic_SubstitutesPlaceholders(t *testing.T) {
	t.Parallel()

	tpl := testutil.ConfigPath("webconfig/site.conf")
	out, err := nginx.RenderStatic(tpl, nginx.SiteTemplateData{
		Domain:  "site.test",
		Path:    "/www/site",
		SSLCert: "/ssl/cert.pem",
		SSLKey:  "/ssl/key.pem",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "server_name site.test;")
	assert.Contains(t, out, "root /www/site;")
	assert.Contains(t, out, "ssl_certificate /ssl/cert.pem;")
}

func TestRenderProxy_IncludesUpstream(t *testing.T) {
	t.Parallel()

	tpl := testutil.ConfigPath("webconfig/site-proxy.conf")
	out, err := nginx.RenderProxy(tpl, nginx.SiteTemplateData{
		Domain:   "proxy.test",
		Upstream: "http://127.0.0.1:9000",
		SSLCert:  "/ssl/cert.pem",
		SSLKey:   "/ssl/key.pem",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "set $backend http://127.0.0.1:9000;")
	assert.Contains(t, out, "proxy_pass $backend;")
}

func TestNginxService_TestDefaultConfig_DoesNotWriteDefaultConf(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	content, err := stack.Nginx.ReadDefaultConfig()
	require.NoError(t, err)

	original, err := os.ReadFile(stack.Nginx.Paths().DefaultConf)
	require.NoError(t, err)

	require.NoError(t, stack.Nginx.TestDefaultConfig(ctx, content))

	got, err := os.ReadFile(stack.Nginx.Paths().DefaultConf)
	require.NoError(t, err)
	assert.Equal(t, string(original), string(got), "TestDefaultConfig must not write default.conf")
}

func TestNginxService_TestConfig_DoesNotWriteSiteD(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	domain := "dry-run.test"
	sitePath := filepath.Join(stack.Nginx.Paths().SiteD, domain+".conf")
	content := testutil.SampleNginxSiteConfig

	require.NoError(t, stack.Nginx.TestConfig(ctx, domain, content))

	_, err := os.Stat(sitePath)
	assert.True(t, os.IsNotExist(err), "TestConfig must not write site.d")
}

func TestRunner_TestAndReload(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	require.NoError(t, stack.Runner.Test(ctx))
	require.NoError(t, stack.Runner.Reload(ctx))
	assert.NotZero(t, stack.Cmd.Calls)
}
