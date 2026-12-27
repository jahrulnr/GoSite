package nginx_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/jahrulnr/gosite/internal/infra/nginx"
	"github.com/jahrulnr/gosite/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A PID file can outlive nginx: the container restarts and the number now
// belongs to another program.
func TestRunner_IsRunning_ignoresForeignPID(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("needs /proc")
	}
	pid := filepath.Join(t.TempDir(), "nginx.pid")
	require.NoError(t, os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0o644))
	runner := nginx.NewRunner(testutil.NewMockCommander(), nginx.RunnerConfig{PIDFile: pid})
	assert.False(t, runner.IsRunning())
}
