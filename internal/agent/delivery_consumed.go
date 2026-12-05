package agent

import "context"

type deliveryConsumedKey struct{}

// withDeliveryConsumed returns a context whose queue verdicts on a
// dispatch report reach fn. fn fires exactly once per delivery: when the
// queued report joins a turn, and when a queue-removal path drops it
// (the report is written to the transcript either way, so the result is
// delivered either way).
func withDeliveryConsumed(ctx context.Context, fn func(consumed bool)) context.Context {
	return context.WithValue(ctx, deliveryConsumedKey{}, fn)
}

func deliveryConsumedFromContext(ctx context.Context) func(consumed bool) {
	fn, _ := ctx.Value(deliveryConsumedKey{}).(func(consumed bool))
	return fn
}
