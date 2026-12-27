package website_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/service/website"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/jahrulnr/gosite/pkg/apperror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireCode(t *testing.T, want apperror.Code, err error) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, want, apperror.From(err).Code, err.Error())
}

func find(t *testing.T, stack *testutil.TestStack, ref string) site.Site {
	t.Helper()
	st, err := stack.Sites.Find(context.Background(), ref)
	require.NoError(t, err)
	return st
}

func TestFilesEditedByHandAreTheTruth(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	stack.WriteSite(t, "hand", "server { listen 80; server_name hand.test www.hand.test; location / { proxy_pass http://app:1; } }")

	st := find(t, stack, "www.hand.test")
	assert.Equal(t, "hand", st.Conf)
	assert.Equal(t, "http://app:1", st.Upstream)
	assert.Equal(t, st.ID, find(t, stack, "hand.conf").ID, "the id is stable")

	stack.WriteSite(t, "hand", "server { listen 80; server_name hand.test; location / { proxy_pass http://app:2; } }")
	assert.Equal(t, "http://app:2", find(t, stack, "hand").Upstream)

	require.NoError(t, os.Remove(filepath.Join(stack.Nginx.Paths().SiteD, "hand.conf")))
	list, err := stack.WebsiteSvc.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestUpdate_KeepsHandWrittenDirectives(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "p.example.com", Type: site.TypeProxy, Upstream: "http://a:1", Active: true})
	require.NoError(t, err)
	edited := strings.Replace(st.Content, "location / {", "client_max_body_size 1g; # mine\n\tlocation / {", 1)
	require.NoError(t, setConfig(stack, ctx, st.ID, edited))

	// This is what an older panel sends when only the upstream was changed.
	_, err = stack.WebsiteSvc.Update(ctx, st.ID, website.UpdateInput{
		Name: ptr("App"), Domain: ptr("p.example.com"), Path: ptr(stack.WebRoot + "/p"), Type: ptr("proxy"), Upstream: ptr("http://b:2"), Active: ptr(true),
	})
	require.NoError(t, err)
	got, err := stack.ReadSite("p.example.com")
	require.NoError(t, err)
	assert.Equal(t, strings.ReplaceAll(edited, "http://a:1", "http://b:2"), got)
	assert.Equal(t, "App", find(t, stack, "p.example.com").Name)
}

func TestUpdate_LabelOnlyDoesNotTouchNginx(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "l.example.com", Path: stack.WebRoot + "/l", Active: true})
	require.NoError(t, err)
	before := len(stack.Cmd.SnapshotCalls())
	res, err := stack.WebsiteSvc.Update(ctx, st.ID, website.UpdateInput{Name: ptr("Label")})
	require.NoError(t, err)
	assert.Equal(t, "Label", res.Site.Name)
	assert.False(t, res.Reloaded)
	assert.Len(t, stack.Cmd.SnapshotCalls(), before)
}

func TestUpdate_ReloadsNginx(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "r.example.com", Path: stack.WebRoot + "/r", Active: true})
	require.NoError(t, err)
	res, err := stack.WebsiteSvc.Update(ctx, st.ID, website.UpdateInput{Path: ptr(stack.WebRoot + "/r2")})
	require.NoError(t, err)
	assert.True(t, res.Reloaded)
	require.NotEmpty(t, res.Warnings)
	assert.Contains(t, res.Warnings[0], "does not exist yet")
}

func TestUpdate_RenameMovesFileLinkAndID(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Name: "Shop", Domain: "old.example.com", Path: stack.WebRoot + "/s", Active: true})
	require.NoError(t, err)
	res, err := stack.WebsiteSvc.Update(ctx, st.ID, website.UpdateInput{Domain: ptr("new.example.com")})
	require.NoError(t, err)
	assert.Equal(t, st.ID, res.Site.ID)
	assert.Equal(t, "Shop", res.Site.Name)
	assert.True(t, res.Site.Enabled)
	assert.Contains(t, res.Site.CertPath, "live/new.example.com/")
	assert.NoFileExists(t, filepath.Join(stack.Nginx.Paths().SiteD, "old.example.com.conf"))
	_, err = os.Lstat(filepath.Join(stack.Nginx.Paths().ActiveD, "old.example.com.conf"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	list, err := stack.WebsiteSvc.List(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestUpdate_RenameKeepsAFileNamedByItsOwner(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "shop", "server { server_name shop.example.com; root "+stack.WebRoot+"/shop; }")
	res, err := stack.WebsiteSvc.Update(context.Background(), find(t, stack, "shop").ID, website.UpdateInput{Domain: ptr("store.example.com")})
	require.NoError(t, err)
	assert.Equal(t, "shop", res.Site.Conf)
	assert.Equal(t, "store.example.com", res.Site.Domain)
}

func TestUpdate_TypeChangeNeedsForceOnEditedConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "t.example.com", Path: stack.WebRoot + "/t"})
	require.NoError(t, err)
	toProxy := website.UpdateInput{Type: ptr("proxy"), Upstream: ptr("http://a:1")}

	require.NoError(t, setConfig(stack, ctx, st.ID, strings.Replace(st.Content, "index index.html;", "index index.html;\n\tgzip off;", 1)))
	_, err = stack.WebsiteSvc.Update(ctx, st.ID, toProxy)
	requireCode(t, apperror.CodeConfigCustomized, err)

	toProxy.Force = true
	res, err := stack.WebsiteSvc.Update(ctx, st.ID, toProxy)
	require.NoError(t, err)
	assert.Equal(t, site.TypeProxy, res.Site.Type)
	assert.NotEmpty(t, res.Backups)
}

func TestCreate_NeverReplacesAnExistingConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	stack.WriteSite(t, "mine.example.com", "server { server_name mine.example.com; return 204; }")
	stack.WriteSite(t, "multi", "server { server_name x.example.com alias.example.com; return 204; }")
	for _, domain := range []string{"mine.example.com", "alias.example.com"} {
		_, err := stack.WebsiteSvc.Create(ctx, website.CreateInput{Domain: domain, Path: stack.WebRoot + "/m"})
		requireCode(t, apperror.CodeConflict, err)
	}
}

func TestCreate_LeavesAnExistingAppFolderAlone(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	root := filepath.Join(stack.WebRoot, "app")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "index.php"), []byte("x"), 0o644))
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{Domain: "app.example.com", Path: root})
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(root, "index.html"))
}

func TestCreate_FailedTestLeavesNothingBehind(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.Cmd.NginxTestFail = true
	root := filepath.Join(stack.WebRoot, "fail")
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{Domain: "fail.example.com", Path: root, Active: true})
	require.Error(t, err)
	assert.NoDirExists(t, root)
	_, err = stack.ReadSite("fail.example.com")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestCreate_RejectsPathThatWouldInjectConfig(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	_, err := stack.WebsiteSvc.Create(context.Background(), website.CreateInput{Domain: "i.example.com", Path: stack.WebRoot + "/x; autoindex on"})
	requireCode(t, apperror.CodePathInvalid, err)
}

// The guard runs before anything is touched and does not depend on dry run, so
// these cases use a dry run: a bug here must not delete real folders.
func TestDeleteClean_OnlyRemovesTheSitesOwnFolder(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(stack.WebRoot, "parent", "child"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(stack.WebRoot, "escape")))
	roots := map[string]string{
		"webroot": stack.WebRoot, "outside": outside, "escape": stack.WebRoot + "/escape", "default-site": stack.WebRoot + "/default",
		"parent": stack.WebRoot + "/parent", "child": stack.WebRoot + "/parent/child", "slash": "/",
	}
	for conf, root := range roots {
		stack.WriteSite(t, conf, "server { server_name "+conf+".example.com; root "+root+"; }")
	}
	for conf := range roots {
		_, err := stack.WebsiteSvc.Delete(ctx, find(t, stack, conf).ID, true, true)
		requireCode(t, apperror.CodePathInvalid, err)
	}
}

func TestDeleteThenRestore(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "undo.example.com", Path: stack.WebRoot + "/undo", Active: true})
	require.NoError(t, err)
	require.NoError(t, deleteSite(stack, ctx, st.ID, false))
	_, err = stack.ReadSite("undo.example.com")
	require.ErrorIs(t, err, os.ErrNotExist)

	res, err := stack.WebsiteSvc.Restore(ctx, "undo.example.com", "", true, false)
	require.NoError(t, err)
	assert.Equal(t, st.Content, res.Site.Content)
	assert.True(t, res.Site.Enabled)
}

func TestUpdateNginxConfig_RefusesAStaleEdit(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	st, err := createSite(stack, ctx, website.CreateInput{Domain: "s.example.com", Path: stack.WebRoot + "/s"})
	require.NoError(t, err)
	opened := nginx.Hash(st.Content)
	agent := "# agent was here\n" + st.Content
	stack.WriteSite(t, "s.example.com", agent)

	_, err = stack.WebsiteSvc.UpdateNginxConfig(ctx, st.ID, website.ConfigInput{Config: "# human\n" + st.Content, IfMatch: opened})
	requireCode(t, apperror.CodeConfigChanged, err)
	got, _ := stack.ReadSite("s.example.com")
	assert.Equal(t, agent, got)

	_, err = stack.WebsiteSvc.UpdateNginxConfig(ctx, st.ID, website.ConfigInput{Config: "  "})
	requireCode(t, apperror.CodeValidation, err)
}

func TestToggle_WorksOnAConfigGositeCannotParse(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "bad", "server {")
	require.NoError(t, os.Symlink(filepath.Join(stack.Nginx.Paths().SiteD, "bad.conf"), filepath.Join(stack.Nginx.Paths().ActiveD, "bad.conf")))
	st := find(t, stack, "bad")
	assert.NotEmpty(t, st.Problem)
	res, err := stack.WebsiteSvc.Toggle(context.Background(), st.ID)
	require.NoError(t, err)
	assert.False(t, res.Site.Enabled)
}
