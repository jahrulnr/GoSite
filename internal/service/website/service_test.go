package website_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreate_StaticSite_ProvisionPathAndConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	path := filepath.Join(stack.WebRoot, "static-site")
	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "static.example.com",
		Path:   path,
		Type:   site.TypeStatic,
	})
	require.NoError(t, err)
	assert.NotZero(t, st.ID)

	_, err = os.Stat(filepath.Join(path, "index.html"))
	require.NoError(t, err)

	cfg, err := stack.ReadSite(st.Domain)
	require.NoError(t, err)
	assert.Contains(t, cfg, "root "+path)
}

func TestCreate_ProxyType_UpstreamInConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	upstream := "http://127.0.0.1:9000"
	st, err := createSite(stack, ctx, website.CreateInput{
		Domain:   "proxy.example.com",
		Path:     filepath.Join(stack.WebRoot, "proxy-site"),
		Type:     site.TypeProxy,
		Upstream: upstream,
	})
	require.NoError(t, err)

	cfg, err := stack.ReadSite(st.Domain)
	require.NoError(t, err)
	assert.Contains(t, cfg, "set $backend "+upstream+";")
	assert.Contains(t, cfg, "proxy_pass $backend;")
}

func TestDelete_CleanFalse_KeepsFiles(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	path := filepath.Join(stack.WebRoot, "keep-files")
	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "keep.example.com",
		Path:   path,
	})
	require.NoError(t, err)

	require.NoError(t, deleteSite(stack, ctx, st.ID, false))

	_, err = os.Stat(path)
	require.NoError(t, err)
}

func TestDelete_CleanTrue_RemovesFiles(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	path := filepath.Join(stack.WebRoot, "remove-files")
	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "remove.example.com",
		Path:   path,
	})
	require.NoError(t, err)

	require.NoError(t, deleteSite(stack, ctx, st.ID, true))

	_, err = os.Stat(path)
	require.Error(t, err)
}

func TestToggle_ReloadFail_Rollback(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "toggle.example.com",
		Path:   filepath.Join(stack.WebRoot, "toggle"),
		Active: false,
	})
	require.NoError(t, err)

	stack.Cmd.ReloadErr = errors.New("reload failed")
	_, err = stack.WebsiteSvc.Toggle(ctx, st.ID)
	require.Error(t, err)

	updated, err := stack.WebsiteSvc.Get(ctx, st.ID)
	require.NoError(t, err)
	assert.False(t, updated.Enabled)

	activePath := filepath.Join(stack.Nginx.Paths().ActiveD, st.Domain+".conf")
	_, err = os.Lstat(activePath)
	require.Error(t, err)

	stack.Cmd.ReloadErr = nil
}

func TestValidate_RejectsTraversal(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	result := validateStatic(stack, ctx, "bad.example.com", stack.WebRoot+"/../etc", 0)
	assert.False(t, result.Valid)
}

func TestValidate_RejectsDuplicatePath(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	path := filepath.Join(stack.WebRoot, "dup")
	_, err := stack.WebsiteSvc.Create(ctx, website.CreateInput{
		Domain: "first.example.com",
		Path:   path,
	})
	require.NoError(t, err)

	result := validateStatic(stack, ctx, "second.example.com", path, 0)
	assert.False(t, result.Valid)
}

func TestTestNginxConfig_DoesNotWriteSiteD(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "test-nginx.example",
		Path:   filepath.Join(stack.WebRoot, "test-nginx"),
		Type:   site.TypeStatic,
	})
	require.NoError(t, err)

	original, err := stack.ReadSite(st.Domain)
	require.NoError(t, err)

	newContent := testutil.SampleNginxSiteConfig + "\n# dry-run marker"
	require.NoError(t, stack.WebsiteSvc.TestNginxConfig(ctx, st.ID, newContent))

	got, err := stack.ReadSite(st.Domain)
	require.NoError(t, err)
	assert.Equal(t, original, got, "TestNginxConfig must not write st.d")
}

func TestUpdateNginxConfig_BackupAndReload(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "nginxcfg.example.com",
		Path:   filepath.Join(stack.WebRoot, "nginxcfg"),
	})
	require.NoError(t, err)

	newCfg := strings.Replace(testutil.SampleNginxSiteConfig, "example.test", st.Domain, 1)
	require.NoError(t, setConfig(stack, ctx, st.ID, newCfg))

	backups, err := os.ReadDir(stack.Nginx.Paths().Backups)
	require.NoError(t, err)
	assert.NotEmpty(t, backups)
}

func TestList_ReadsSSLFromNginxConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "ssl-sync.example.com",
		Path:   filepath.Join(stack.WebRoot, "ssl-sync"),
	})
	require.NoError(t, err)
	require.True(t, st.SSL(), "the template starts with a self-signed pair")

	cfg := `server {
	listen 443 ssl;
	server_name ssl-sync.example.com;
	ssl_certificate /etc/letsencrypt/live/ssl-sync.example.com/fullchain.pem;
	ssl_certificate_key /etc/letsencrypt/live/ssl-sync.example.com/privkey.pem;
}`
	stack.WriteSite(t, st.Domain, cfg)

	list, err := stack.WebsiteSvc.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].SSL())

	got, err := stack.WebsiteSvc.Get(ctx, st.ID)
	require.NoError(t, err)
	assert.True(t, got.SSL())
}

func TestListAndGet(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	created, err := createSite(stack, ctx, website.CreateInput{
		Domain: "list.example.com",
		Path:   filepath.Join(stack.WebRoot, "list"),
	})
	require.NoError(t, err)

	list, err := stack.WebsiteSvc.List(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	got, err := stack.WebsiteSvc.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, created.Domain, got.Domain)
}

func TestCreate_RejectsInvalidDomain(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	_, err := stack.WebsiteSvc.Create(ctx, website.CreateInput{
		Domain: "not-a-valid-domain",
		Path:   filepath.Join(stack.WebRoot, "bad"),
	})
	require.Error(t, err)
}

func TestToggle_EnablesSymlinkWhenActive(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "active-toggle.example.com",
		Path:   filepath.Join(stack.WebRoot, "active-toggle"),
		Active: false,
	})
	require.NoError(t, err)

	toggled, err := toggleSite(stack, ctx, st.ID)
	require.NoError(t, err)
	assert.True(t, toggled.Enabled)

	activePath := filepath.Join(stack.Nginx.Paths().ActiveD, st.Domain+".conf")
	_, err = os.Lstat(activePath)
	require.NoError(t, err)
}

func TestUpdate_ChangesDomainAndConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "before.example.com",
		Path:   filepath.Join(stack.WebRoot, "before"),
	})
	require.NoError(t, err)

	newPath := filepath.Join(stack.WebRoot, "after")
	updated, err := updateSite(stack, ctx, st.ID, website.UpdateInput{
		Domain: ptr("after.example.com"),
		Path:   ptr(newPath),
		Active: ptr(true)})
	require.NoError(t, err)
	assert.Equal(t, "after.example.com", updated.Domain)

	cfg, err := stack.ReadSite(updated.Domain)
	require.NoError(t, err)
	assert.Contains(t, cfg, "after.example.com")
}

func TestUpdate_ProxyRequiresUpstream(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "proxy-up.example.com",
		Path:   filepath.Join(stack.WebRoot, "proxy-up"),
	})
	require.NoError(t, err)

	_, err = stack.WebsiteSvc.Update(ctx, st.ID, website.UpdateInput{
		Domain: ptr(st.Domain),
		Path:   ptr(st.Root),
		Type:   ptr(site.TypeProxy),
		Active: ptr(true)})
	require.Error(t, err)
}

func TestValidate_ProxyActiveRunsRenderedNginxTest(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.Cmd.NginxTestFail = true

	result := stack.WebsiteSvc.Validate(context.Background(), website.ValidateInput{
		Domain:   "validate-proxy.example.com",
		Path:     filepath.Join(stack.WebRoot, "validate-proxy"),
		Type:     site.TypeProxy,
		Upstream: "http://127.0.0.1:8234",
		Active:   true,
	})

	assert.False(t, result.Valid)
	assert.Contains(t, result.Reason, "syntax error")
}

func TestValidate_ActiveDoesNotWriteSiteConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	domain := "validate-no-write.example.com"
	sitePath := filepath.Join(stack.Nginx.Paths().SiteD, domain+".conf")

	result := stack.WebsiteSvc.Validate(context.Background(), website.ValidateInput{
		Domain:   domain,
		Path:     filepath.Join(stack.WebRoot, "validate-no-write"),
		Type:     site.TypeProxy,
		Upstream: "http://127.0.0.1:8234",
		Active:   true,
	})
	assert.True(t, result.Valid)

	_, err := os.Stat(sitePath)
	assert.True(t, os.IsNotExist(err), "validate must not write st.d config")
}

func TestValidate_ActiveNewSiteLeavesNoFiles(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	domain := "validate-ssl.example.com"
	root := filepath.Join(stack.WebRoot, "validate-ssl")

	result := stack.WebsiteSvc.Validate(context.Background(), website.ValidateInput{
		Domain: domain, Path: root, Type: site.TypeStatic, Active: true,
	})

	assert.True(t, result.Valid, result.Reason)
	certPath, _ := stack.Nginx.DefaultSSLPaths(domain)
	assert.NoFileExists(t, certPath, "validation only reads")
	assert.NoDirExists(t, root)
}

func TestGetNginxConfig_ReturnsContent(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "getcfg.example.com",
		Path:   filepath.Join(stack.WebRoot, "getcfg"),
	})
	require.NoError(t, err)

	content, err := stack.WebsiteSvc.GetNginxConfig(ctx, st.ID)
	require.NoError(t, err)
	assert.Contains(t, content, st.Domain)
}

func TestGet_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Get(context.Background(), 99999)
	require.Error(t, err)
}

func TestFormatToggleMessage(t *testing.T) {
	assert.Equal(t, "Site actived successfully", website.FormatToggleMessage(true))
	assert.Equal(t, "Site disabled successfully", website.FormatToggleMessage(false))
}

func TestCreate_ProxyWithoutUpstreamRejected(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{
		Domain: "bad-proxy.example.com",
		Path:   filepath.Join(stack.WebRoot, "bad-proxy"),
		Type:   site.TypeProxy,
	})
	require.Error(t, err)
}

func TestCreate_ActiveSite_EnablesAndReloads(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "active-create.example.com",
		Path:   filepath.Join(stack.WebRoot, "active-create"),
		Active: true,
	})
	require.NoError(t, err)
	assert.True(t, st.Enabled)

	activePath := filepath.Join(stack.Nginx.Paths().ActiveD, st.Domain+".conf")
	_, err = os.Lstat(activePath)
	require.NoError(t, err)
}

func TestCreate_ActiveReloadFail_RollsBack(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	stack.Cmd.ReloadErr = errors.New("reload failed")

	_, err := stack.WebsiteSvc.Create(ctx, website.CreateInput{
		Domain: "rollback.example.com",
		Path:   filepath.Join(stack.WebRoot, "rollback"),
		Active: true,
	})
	require.Error(t, err)
	stack.Cmd.ReloadErr = nil
}

func TestDelete_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	err := deleteSite(stack, context.Background(), 99999, false)
	require.Error(t, err)
}

func TestToggle_DisableActiveSite(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "disable-toggle.example.com",
		Path:   filepath.Join(stack.WebRoot, "disable-toggle"),
		Active: true,
	})
	require.NoError(t, err)

	toggled, err := toggleSite(stack, ctx, st.ID)
	require.NoError(t, err)
	assert.False(t, toggled.Enabled)
}

func TestValidate_RejectsPathThatIsFile(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	filePath := filepath.Join(stack.WebRoot, "file-not-dir")
	require.NoError(t, os.WriteFile(filePath, []byte("x"), 0o644))

	result := validateStatic(stack, ctx, "file.example.com", filePath, 0)
	assert.False(t, result.Valid)
}

func TestGetNginxConfig_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.GetNginxConfig(context.Background(), 99999)
	require.Error(t, err)
}

func TestUpdate_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Update(context.Background(), 99999, website.UpdateInput{
		Domain: ptr("x.example.com"), Path: ptr(filepath.Join(stack.WebRoot, "x"))})
	require.Error(t, err)
}

func TestUpdateNginxConfig_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	err := setConfig(stack, context.Background(), 99999, "server {}")
	require.Error(t, err)
}

func TestToggle_NotFound(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Toggle(context.Background(), 99999)
	require.Error(t, err)
}

func TestCreate_WithCustomName(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	st, err := createSite(stack, context.Background(), website.CreateInput{
		Name:   "My Site",
		Domain: "named.example.com",
		Path:   filepath.Join(stack.WebRoot, "named"),
	})
	require.NoError(t, err)
	assert.Equal(t, "My Site", st.Name)
}

func TestValidate_AcceptsValidDomain(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	result := validateStatic(stack, context.Background(), "valid.example.com",
		filepath.Join(stack.WebRoot, "valid"), 0)
	assert.True(t, result.Valid)
}

func TestUpdate_DeactivatesSite(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "deactivate.example.com",
		Path:   filepath.Join(stack.WebRoot, "deactivate"),
		Active: true,
	})
	require.NoError(t, err)

	updated, err := updateSite(stack, ctx, st.ID, website.UpdateInput{
		Domain: ptr(st.Domain),
		Path:   ptr(st.Root),
		Active: ptr(false)})
	require.NoError(t, err)
	assert.False(t, updated.Enabled)

	activePath := filepath.Join(stack.Nginx.Paths().ActiveD, st.Domain+".conf")
	_, err = os.Lstat(activePath)
	require.Error(t, err)
}

func TestUpdate_ProxyWithUpstream(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "to-proxy.example.com",
		Path:   filepath.Join(stack.WebRoot, "to-proxy"),
	})
	require.NoError(t, err)

	updated, err := updateSite(stack, ctx, st.ID, website.UpdateInput{
		Domain:   ptr(st.Domain),
		Path:     ptr(st.Root),
		Type:     ptr(site.TypeProxy),
		Upstream: ptr("http://127.0.0.1:8081"),
		Active:   ptr(true)})
	require.NoError(t, err)
	assert.Equal(t, site.TypeProxy, updated.Type)

	cfg, err := stack.ReadSite(st.Domain)
	require.NoError(t, err)
	assert.Contains(t, cfg, "proxy_pass")
}

func TestDelete_ActiveSite_RemovesConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "delete-active.example.com",
		Path:   filepath.Join(stack.WebRoot, "delete-active"),
		Active: true,
	})
	require.NoError(t, err)

	require.NoError(t, deleteSite(stack, ctx, st.ID, false))

	_, err = stack.ReadSite(st.Domain)
	require.Error(t, err)
}

func TestDelete_CleanWhenPathMissing(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	path := filepath.Join(stack.WebRoot, "gone-path")
	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "gone-path.example.com",
		Path:   path,
	})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(path))

	require.NoError(t, deleteSite(stack, ctx, st.ID, true))
}

func TestToggle_ReloadFail_RollbackFromActive(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()

	st, err := createSite(stack, ctx, website.CreateInput{
		Domain: "rollback-active.example.com",
		Path:   filepath.Join(stack.WebRoot, "rollback-active"),
		Active: true,
	})
	require.NoError(t, err)

	stack.Cmd.ReloadErr = errors.New("reload failed")
	_, err = stack.WebsiteSvc.Toggle(ctx, st.ID)
	require.Error(t, err)

	updated, err := stack.WebsiteSvc.Get(ctx, st.ID)
	require.NoError(t, err)
	assert.True(t, updated.Enabled)
	stack.Cmd.ReloadErr = nil
}

func TestValidate_RejectsDoubleDotDomain(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	result := validateStatic(stack, context.Background(), "bad..example.com",
		filepath.Join(stack.WebRoot, "bad-domain"), 0)
	assert.False(t, result.Valid)
}

func TestValidate_RejectsEmptyPath(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	result := validateStatic(stack, context.Background(), "ok.example.com", "", 0)
	assert.False(t, result.Valid)
}

func TestValidate_RejectsSiblingPathWithSamePrefix(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	result := validateStatic(stack, context.Background(), "sibling.example.com", stack.WebRoot+"-other/site", 0)
	assert.False(t, result.Valid)
}

func TestCreate_RejectsInvalidWebsiteType(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{
		Domain: "badtype.example.com",
		Path:   filepath.Join(stack.WebRoot, "badtype"),
		Type:   "proxy\nserver",
	})
	require.Error(t, err)
}

func TestCreate_RejectsUnsafeProxyUpstream(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{
		Domain:   "unsafe-upstream.example.com",
		Path:     filepath.Join(stack.WebRoot, "unsafe-upstream"),
		Type:     site.TypeProxy,
		Upstream: "http://127.0.0.1:9000; include /etc/passwd",
	})
	require.Error(t, err)
}

func TestValidate_RejectsHyphenEdgeDomainLabel(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	result := validateStatic(stack, context.Background(), "-bad.example.com",
		filepath.Join(stack.WebRoot, "bad-hyphen"), 0)
	assert.False(t, result.Valid)
}

func validateStatic(stack *testutil.TestStack, ctx context.Context, domain, path string, excludeID int64) website.ValidateResult {
	return stack.WebsiteSvc.Validate(ctx, website.ValidateInput{
		Domain:    domain,
		Path:      path,
		Type:      site.TypeStatic,
		ExcludeID: excludeID,
	})
}

func TestList_MultipleSites(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	for i, domain := range []string{"one.example.com", "two.example.com"} {
		_, err := stack.WebsiteSvc.Create(ctx, website.CreateInput{
			Domain: domain,
			Path:   filepath.Join(stack.WebRoot, "multi", fmt.Sprintf("site%d", i+1)),
		})
		require.NoError(t, err)
	}
	list, err := stack.WebsiteSvc.List(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 2)
}

func ptr[T any](v T) *T { return &v }

func createSite(stack *testutil.TestStack, ctx context.Context, in website.CreateInput) (site.Site, error) {
	res, err := stack.WebsiteSvc.Create(ctx, in)
	return res.Site, err
}

func updateSite(stack *testutil.TestStack, ctx context.Context, id int64, in website.UpdateInput) (site.Site, error) {
	res, err := stack.WebsiteSvc.Update(ctx, id, in)
	return res.Site, err
}

func toggleSite(stack *testutil.TestStack, ctx context.Context, id int64) (site.Site, error) {
	res, err := stack.WebsiteSvc.Toggle(ctx, id)
	return res.Site, err
}

func deleteSite(stack *testutil.TestStack, ctx context.Context, id int64, clean bool) error {
	_, err := stack.WebsiteSvc.Delete(ctx, id, clean, false)
	return err
}

func setConfig(stack *testutil.TestStack, ctx context.Context, id int64, config string) error {
	_, err := stack.WebsiteSvc.UpdateNginxConfig(ctx, id, website.ConfigInput{Config: config})
	return err
}
