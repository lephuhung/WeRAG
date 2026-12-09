package types

import "context"

type personalSpaceContextKey struct{}

// WithPersonalSpace marks a request a member made in their own space
// ("Cá nhân", the public portal reached with X-Personal-Space): only a
// package of their own pays there, and without one the refusal names it
// (no_personal_package) instead of the organization's "no package".
func WithPersonalSpace(ctx context.Context) context.Context {
	return context.WithValue(ctx, personalSpaceContextKey{}, true)
}

// InPersonalSpace reports a request marked by WithPersonalSpace.
func InPersonalSpace(ctx context.Context) bool {
	on, _ := ctx.Value(personalSpaceContextKey{}).(bool)
	return on
}
