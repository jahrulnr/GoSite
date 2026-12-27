package nginx

import (
	"context"

	"github.com/jahrulnr/gosite/internal/contracts"
)

// NoopReloadRunner delegates nginx operations to an inner runner but skips Reload in local dev.
type NoopReloadRunner struct {
	inner contracts.NginxRunner
}

// NewNoopReloadRunner wraps runner so Reload is a no-op.
func NewNoopReloadRunner(inner contracts.NginxRunner) *NoopReloadRunner {
	return &NoopReloadRunner{inner: inner}
}

func (n *NoopReloadRunner) Test(ctx context.Context) error {
	return n.inner.Test(ctx)
}

func (n *NoopReloadRunner) Reload(ctx context.Context) error {
	return nil
}

// InnerRunner exposes the wrapped runner when it supports config repair.
func (n *NoopReloadRunner) InnerRunner() (*Runner, bool) {
	r, ok := n.inner.(*Runner)
	return r, ok
}
