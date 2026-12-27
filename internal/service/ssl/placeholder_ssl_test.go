package ssl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHoldsPlainPair(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	assert.False(t, holdsPlainPair(filepath.Join(dir, "missing")))

	live := filepath.Join(dir, "live")
	require.NoError(t, os.MkdirAll(live, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(live, "cert.pem"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(live, "key.pem"), []byte("y"), 0o600))
	assert.True(t, holdsPlainPair(live))

	require.NoError(t, os.Symlink("../../archive/example/fullchain1.pem", filepath.Join(live, "fullchain.pem")))
	assert.False(t, holdsPlainPair(live))
}

func TestSSLPathsEqual(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := filepath.Join(dir, "cert.pem")
	b := filepath.Join(dir, "cert.pem")
	assert.True(t, sslPathsEqual(a, b))
}
