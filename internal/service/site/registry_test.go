package site_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/gosite/internal/repository/sqlite"
	"github.com/jahrulnr/gosite/internal/service/site"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/jahrulnr/gosite/pkg/apperror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upgraded opens a database with only the migrations an older version had,
// fills in its websites table, and then upgrades it.
func upgraded(t *testing.T, stack *testutil.TestStack) (*site.Registry, *sql.DB) {
	t.Helper()
	all := filepath.Join("..", "..", "..", "migrations")
	old := t.TempDir()
	entries, err := os.ReadDir(all)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() >= "011" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(all, e.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(old, e.Name()), data, 0o644))
	}
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "old.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, sqlite.Migrate(db, old))
	_, err = db.Exec(`INSERT INTO websites (id, name, domain, path, type, upstream, ssl, active) VALUES
		(3, 'Blog', 'blog.test', '/www/blog', 'static', '', 0, 0),
		(7, 'app.test', 'app.test', '/www/app', 'proxy', 'http://stale:1', 0, 1),
		(9, 'Gone', 'gone.test', '/www/gone', 'static', '', 0, 1),
		(12, 'Blog again', 'blog.test', '/www/blog2', 'static', '', 0, 0)`)
	require.NoError(t, err)
	require.NoError(t, sqlite.Migrate(db, all))
	return site.NewRegistry(stack.Nginx, sqlite.NewSiteMetaRepository(db)), db
}

func TestUpgrade_KeepsIDsAndLabelsAndTrustsNginx(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	ctx := context.Background()
	stack.WriteSite(t, "blog.test", "server { server_name blog.test; root /www/blog; }")
	stack.WriteSite(t, "app.test", "server { server_name app.test; location / { proxy_pass http://real:2; } }")
	stack.WriteSite(t, "extra", "server { server_name extra.test; root /www/extra; }")
	require.NoError(t, os.Symlink("../site.d/blog.test.conf", filepath.Join(stack.Nginx.Paths().ActiveD, "blog.test.conf")))
	reg, _ := upgraded(t, stack)

	sites, err := reg.List(ctx)
	require.NoError(t, err)
	require.Len(t, sites, 3)
	assert.Equal(t, int64(3), sites[0].ID)
	assert.Equal(t, "Blog", sites[0].Name)
	assert.True(t, sites[0].Enabled, "SQLite said disabled, nginx serves it")
	assert.Equal(t, int64(7), sites[1].ID)
	assert.Equal(t, "http://real:2", sites[1].Upstream)
	assert.Equal(t, "extra.test", sites[2].Name)
	assert.Greater(t, sites[2].ID, int64(9))

	missing, err := reg.Missing(ctx)
	require.NoError(t, err)
	require.Len(t, missing, 1)
	assert.Equal(t, "gone.test", missing[0].Conf)
}

func TestExportLegacy_RefreshesTheOldTable(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "app.test", "server { server_name app.test; location / { proxy_pass http://real:2; } }")
	reg, db := upgraded(t, stack)

	n, err := reg.ExportLegacy(context.Background(), "/www")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	rows, err := db.Query(`SELECT id, domain, type, upstream, active FROM websites ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var got [][]any
	for rows.Next() {
		var id, active int64
		var domain, typ, upstream string
		require.NoError(t, rows.Scan(&id, &domain, &typ, &upstream, &active))
		got = append(got, []any{id, domain, typ, upstream, active})
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, got, []any{int64(7), "app.test", "proxy", "http://real:2", int64(0)})
	assert.Contains(t, got, []any{int64(9), "gone.test", "static", "", int64(1)}, "rows without a file are not thrown away")
}

func TestFind_AmbiguousDomainNamesTheFiles(t *testing.T) {
	stack := testutil.SetupTestStack(t)
	stack.WriteSite(t, "one", "server { server_name same.test; root /a; }")
	stack.WriteSite(t, "two", "server { server_name same.test; root /b; }")
	_, err := stack.Sites.Find(context.Background(), "same.test")
	require.Error(t, err)
	assert.Equal(t, apperror.CodeConflict, apperror.From(err).Code)
	assert.Contains(t, err.Error(), "one.conf, two.conf")
	_, err = stack.Sites.Find(context.Background(), "nope")
	assert.Equal(t, apperror.CodeNotFound, apperror.From(err).Code)
}
