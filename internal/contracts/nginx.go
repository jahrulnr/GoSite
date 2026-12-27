package contracts

import "context"

// NginxRunner abstracts nginx config validation and reload operations.
type NginxRunner interface {
	Test(ctx context.Context) error
	Reload(ctx context.Context) error
}
