package perm

import (
	"context"
	"sync/atomic"
	"time"
)

// AskWait measures how long the permission checks made under a context waited for an answer: the person's, or the turn
// of a question that waited behind another agent's. A tool's duration is the time it worked, and leaves this out.
type AskWait struct{ ns atomic.Int64 }

// askWaitKey is the context key of the AskWait a context carries.
type askWaitKey struct{}

// WithAskWait returns ctx carrying a new AskWait, which Engine.Check adds every wait for an answer under it to.
func WithAskWait(ctx context.Context) (context.Context, *AskWait) {
	w := &AskWait{}
	return context.WithValue(ctx, askWaitKey{}, w), w
}

// WithAskWaitOf returns ctx carrying the AskWait that of carries, when it carries one: a question asked under ctx on behalf of the call
// that of belongs to (from a goroutine of the tool's own, such as a browser's gate) is left out of that call's duration too.
func WithAskWaitOf(ctx, of context.Context) context.Context {
	if w, ok := of.Value(askWaitKey{}).(*AskWait); ok {
		return context.WithValue(ctx, askWaitKey{}, w)
	}
	return ctx
}

// Waited is the time the checks under the context waited for answers so far.
func (w *AskWait) Waited() time.Duration { return time.Duration(w.ns.Load()) }

// addAskWait adds the time since start to the AskWait ctx carries, when it carries one.
func addAskWait(ctx context.Context, start time.Time) {
	if w, ok := ctx.Value(askWaitKey{}).(*AskWait); ok {
		w.ns.Add(int64(time.Since(start)))
	}
}
