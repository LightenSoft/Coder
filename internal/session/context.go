package session

import "context"

type sessionContextKey struct{}

// WithID associates a durable Coder session with an execution context so
// model middleware and tools can resolve its persisted plan without globals.
func WithID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, id)
}

// IDFromContext returns the durable session identifier carried by a run.
func IDFromContext(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sessionContextKey{}).(string)
	return id, ok && validID(id)
}
