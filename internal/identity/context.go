package identity

import "context"

type Identity struct {
	Subject     string
	TenantID    string
	Permissions map[string]bool
}

func (i Identity) Has(permission string) bool {
	return i.Permissions[permission]
}

type contextKey struct{}

func NewContext(ctx context.Context, identity Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, identity)
}

func FromContext(ctx context.Context) (Identity, bool) {
	identity, ok := ctx.Value(contextKey{}).(Identity)
	return identity, ok
}
