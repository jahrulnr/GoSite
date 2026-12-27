package nginx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/jahrulnr/gosite/pkg/apperror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const siteA = "server { listen 80; server_name a.test; root /www/a; }\n"

func code(err error) apperror.Code { return apperror.From(err).Code }

func enable(t *testing.T, stack *testutil.TestStack, conf, content string) {
	t.Helper()
	stack.WriteSite(t, conf, content)
	require.NoError(t, os.Symlink(filepath.Join(stack.Nginx.Paths().SiteD, conf+".conf"), filepath.Join(stack.Nginx.Paths().ActiveD, conf+".conf")))
}

// tree returns every file and link below the config folders.
func tree(t *testing.T, stack *testutil.TestStack) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{stack.Nginx.Paths().SiteD, stack.Nginx.Paths().ActiveD, filepath.Dir(stack.Nginx.Paths().GlobalConf)} {
		require.NoError(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				out[path] = "-> " + target
				return err
			}
			data, err := os.ReadFile(path)
			out[path] = string(data)
			return err
		}))
	}
	return out
}

func TestApply_TestsTheWholeTreeBeforeTouchingIt(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	enable(t, stack, "a.test", siteA)
	enable(t, stack, "other.test", "server { server_name other.test; }\n")
	before := tree(t, stack)

	var staged []string
	stack.Cmd.NginxTest = func(conf string) string {
		if conf == stack.Nginx.Paths().GlobalConf {
			return "" // the live tree is healthy
		}
		data, _ := os.ReadFile(conf)
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "gosite-stage-") {
				pattern := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "include")), ";")
				staged, _ = filepath.Glob(pattern)
			}
		}
		if len(staged) == 0 {
			return "no staged sites"
		}
		return "nginx: [emerg] boom in " + filepath.Dir(staged[0]) + "/a.test.conf:3"
	}
	_, err := stack.Nginx.Apply(context.Background(), nginx.Change{Write: map[string]string{"a.test": "broken"}}, nginx.ChangeOptions{})

	require.Error(t, err)
	assert.Equal(t, apperror.CodeNginxTestFailed, code(err))
	assert.Contains(t, apperror.From(err).Message, stack.Nginx.Paths().SiteD+"/a.test.conf:3", "errors name the real file")
	require.Len(t, staged, 2, "both live sites are part of the test")
	assert.Equal(t, before, tree(t, stack))
	assert.NoDirExists(t, filepath.Dir(staged[0]))
}

func TestApply_BlamesATreeThatWasAlreadyBroken(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	enable(t, stack, "a.test", siteA)
	stack.Cmd.NginxTestFail = true

	_, err := stack.Nginx.Apply(context.Background(), nginx.Change{Enable: map[string]bool{"a.test": false}}, nginx.ChangeOptions{})
	assert.Equal(t, apperror.CodeNginxBroken, code(err))
}

func TestApply_ReloadFailurePutsEverythingBack(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	enable(t, stack, "a.test", siteA)
	before := tree(t, stack)
	stack.Cmd.ReloadErr = errors.New("reload failed")

	_, err := stack.Nginx.Apply(context.Background(), nginx.Change{
		Write:  map[string]string{"b.test": "server { server_name b.test; }\n"},
		Remove: []string{"a.test"},
		Enable: map[string]bool{"b.test": true},
	}, nginx.ChangeOptions{})

	require.Error(t, err)
	assert.Equal(t, before, tree(t, stack))
}

func TestApply_DryRunWritesNothing(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	enable(t, stack, "a.test", siteA)
	before := tree(t, stack)
	res, err := stack.Nginx.Apply(context.Background(), nginx.Change{Remove: []string{"a.test"}}, nginx.ChangeOptions{DryRun: true})
	require.NoError(t, err)
	assert.False(t, res.Reloaded)
	assert.Equal(t, before, tree(t, stack))
	list, err := stack.Nginx.Backups("a.test")
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestApply_DisablingAHandMadeFileKeepsIt(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	active := filepath.Join(stack.Nginx.Paths().ActiveD, "hand.conf")
	require.NoError(t, os.WriteFile(active, []byte(siteA), 0o640))

	info, err := stack.Nginx.Site("hand")
	require.NoError(t, err)
	assert.True(t, info.Enabled)
	assert.Equal(t, "a.test", info.Domain)

	_, err = stack.Nginx.Apply(context.Background(), nginx.Change{Enable: map[string]bool{"hand": false}}, nginx.ChangeOptions{})
	require.NoError(t, err)
	assert.NoFileExists(t, active)
	got, err := stack.ReadSite("hand")
	require.NoError(t, err)
	assert.Equal(t, siteA, got)
}

func TestApply_RefusesToPickBetweenTwoCopies(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "a.test", "# stale copy\n"+siteA)
	active := filepath.Join(stack.Nginx.Paths().ActiveD, "a.test.conf")
	require.NoError(t, os.WriteFile(active, []byte(siteA), 0o644))

	info, err := stack.Nginx.Site("a.test")
	require.NoError(t, err)
	assert.Equal(t, siteA, info.Content, "nginx reads active.d, so that copy is the truth")

	before := tree(t, stack)
	_, err = stack.Nginx.Apply(context.Background(), nginx.Change{Enable: map[string]bool{"a.test": false}}, nginx.ChangeOptions{})
	require.Error(t, err)
	assert.Equal(t, before, tree(t, stack))
}

func TestApply_KeepsModeAndWritesThroughLinks(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	real := filepath.Join(t.TempDir(), "real.conf")
	require.NoError(t, os.WriteFile(real, []byte(siteA), 0o640))
	link := filepath.Join(stack.Nginx.Paths().SiteD, "a.test.conf")
	require.NoError(t, os.Symlink(real, link))

	_, err := stack.Nginx.Apply(context.Background(), nginx.Change{Write: map[string]string{"a.test": "# v2\n" + siteA}}, nginx.ChangeOptions{})
	require.NoError(t, err)
	info, err := os.Stat(real)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
	data, _ := os.ReadFile(real)
	assert.Contains(t, string(data), "# v2")
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, real, target)
}

func TestBackups_NeverReplaceEachOther(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "a.test", siteA)
	for _, v := range []string{"# 1\n", "# 2\n", "# 3\n"} {
		_, err := stack.Nginx.Apply(context.Background(), nginx.Change{Write: map[string]string{"a.test": v + siteA}}, nginx.ChangeOptions{})
		require.NoError(t, err)
	}
	list, err := stack.Nginx.Backups("a.test")
	require.NoError(t, err)
	require.Len(t, list, 3)
	newest, err := stack.Nginx.ReadBackup("a.test", list[0].Name)
	require.NoError(t, err)
	assert.Equal(t, "# 2\n"+siteA, newest)
	for _, name := range []string{"../site.d/a.test.conf", "a.test-1.example-5.conf", "a.test-.conf"} {
		_, err = stack.Nginx.ReadBackup("a.test", name)
		assert.Equal(t, apperror.CodeNotFound, code(err), name)
	}
}

func TestLock_KeepsOthersOut(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	release, err := stack.Nginx.Lock(context.Background())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	_, err = stack.Nginx.Lock(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	release()
	again, err := stack.Nginx.Lock(context.Background())
	require.NoError(t, err)
	again()
}

func TestEnsureDomainSSL_LeavesRealCertificatesAlone(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ssl := filepath.Join(stack.Storage, "webconfig/ssl")
	archive := filepath.Join(ssl, "archive/le.test")
	live := filepath.Join(ssl, "live/le.test")
	require.NoError(t, os.MkdirAll(archive, 0o755))
	require.NoError(t, os.MkdirAll(live, 0o755))
	for _, name := range []string{"cert", "chain", "fullchain", "privkey"} {
		require.NoError(t, os.WriteFile(filepath.Join(archive, name+"1.pem"), []byte("real "+name), 0o600))
		require.NoError(t, os.Symlink("../../archive/le.test/"+name+"1.pem", filepath.Join(live, name+".pem")))
	}
	require.NoError(t, stack.Nginx.EnsureDomainSSL("le.test"))
	data, err := os.ReadFile(filepath.Join(archive, "cert1.pem"))
	require.NoError(t, err)
	assert.Equal(t, "real cert", string(data))
	cert, key, ready := stack.Nginx.SiteCertificate("le.test")
	assert.True(t, ready)
	assert.Equal(t, filepath.Join(live, "fullchain.pem"), cert)
	assert.Equal(t, filepath.Join(live, "privkey.pem"), key)

	// An uploaded pair has no lineage, and must survive too.
	up := filepath.Join(ssl, "live/up.test")
	require.NoError(t, os.MkdirAll(up, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(up, "cert.pem"), []byte("uploaded"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(up, "key.pem"), []byte("uploaded"), 0o600))
	require.NoError(t, stack.Nginx.EnsureDomainSSL("up.test"))
	data, _ = os.ReadFile(filepath.Join(up, "cert.pem"))
	assert.Equal(t, "uploaded", string(data))
}
