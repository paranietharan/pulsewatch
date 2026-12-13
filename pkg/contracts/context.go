package contracts

import "context"

type correlationKeyType struct{}

var correlationKey = correlationKeyType{}

// WithCorrelationID attaches a correlation/request ID to ctx.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, correlationKey, id)
}

// CorrelationIDFromContext retrieves a correlation/request ID from ctx if present.
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(correlationKey).(string)
	return val
}
