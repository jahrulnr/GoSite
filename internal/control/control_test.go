package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/gosite/internal/contracts"
	"github.com/jahrulnr/gosite/pkg/apperror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubBus struct {
	events []string
	err    error
}

func (b *stubBus) Dispatch(_ context.Context, event string, payload any) (contracts.HookResult, error) {
	raw, _ := json.Marshal(payload)
	b.events = append(b.events, event+" "+string(raw))
	return contracts.HookResult{EventName: event, Warnings: []string{"w"}}, b.err
}

func TestHookReachesTheServer(t *testing.T) {
	dir, err := os.MkdirTemp("", "gs")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "sub", "s.sock")
	bus := &stubBus{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, path, "1.2.3", bus) }()

	c := NewClient(path)
	require.Eventually(t, func() bool { _, err := c.Status(ctx); return err == nil }, 2*time.Second, 10*time.Millisecond)
	st, err := c.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", st.Version)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	require.ErrorContains(t, Serve(ctx, path, "x", bus), "already listens")

	res, err := c.Dispatch(ctx, "site.after_enable", map[string]any{"id": 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"w"}, res.Warnings)
	assert.Equal(t, []string{`site.after_enable {"id":1}`}, bus.events)

	bus.err = apperror.New(apperror.CodePluginOperation, "blocked by acme/guard")
	_, err = c.Dispatch(ctx, "site.before_create", nil)
	require.Error(t, err)
	assert.Equal(t, apperror.CodePluginOperation, apperror.From(err).Code)
	assert.Contains(t, err.Error(), "acme/guard")

	cancel()
	require.NoError(t, <-done)
}

func TestNoServerIsNotAnError(t *testing.T) {
	c := NewClient(filepath.Join(t.TempDir(), "none.sock"))
	var missed []string
	c.OnMissed = func(e string) { missed = append(missed, e) }
	_, err := c.Dispatch(context.Background(), "site.before_create", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"site.before_create"}, missed)
	_, err = c.Status(context.Background())
	require.ErrorIs(t, err, ErrNotRunning)
}
