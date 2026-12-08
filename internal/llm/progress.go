package llm

import "context"

type progressKey struct{}

// WithProgress attaches fn to ctx so the agent and providers can report what they are doing
// (calling a model, retrying, switching models, running a tool). Messages are short,
// user-facing and contain no prompts, keys or raw provider output.
func WithProgress(ctx context.Context, fn func(msg string)) context.Context {
	return context.WithValue(ctx, progressKey{}, fn)
}

// Progress reports msg to the function attached by WithProgress, if any.
func Progress(ctx context.Context, msg string) {
	if fn, ok := ctx.Value(progressKey{}).(func(string)); ok && fn != nil {
		fn(msg)
	}
}
