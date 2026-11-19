package pgsession

import (
	"context"
	"testing"

	"stuntgres/internal/engine/session"
)

func TestPGSessionCommandSlot(t *testing.T) {
	var slot CommandSlot
	if slot.Cancel(session.UserCancelCause) {
		t.Fatal("empty slot accepted cancellation")
	}

	var done func()
	t.Cleanup(func() {
		if done != nil {
			done()
		}
	})
	for _, name := range []string{"first", "second"} {
		var ctx context.Context
		ctx, done = slot.Begin(context.Background())
		if ctx.Done() == nil {
			t.Fatalf("%s command is not cancellable", name)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s command started canceled", name)
		default:
		}
		if cause := context.Cause(ctx); cause != nil {
			t.Fatalf("%s command started with cause %v", name, cause)
		}
		if !slot.Cancel(session.UserCancelCause) {
			t.Fatalf("%s command did not accept cancellation", name)
		}
		if cause := context.Cause(ctx); cause != session.UserCancelCause {
			t.Fatalf("%s command cause = %v, want exact UserCancelCause", name, cause)
		}
		done()
		done = nil
		select {
		case <-ctx.Done():
		default:
			t.Fatalf("%s command is not done", name)
		}
		if slot.Cancel(session.UserCancelCause) {
			t.Fatalf("%s command left a registered slot after done", name)
		}
	}

	ctx, finish := slot.Begin(context.Background())
	done = finish
	if ctx.Done() == nil {
		t.Fatal("fresh command is not cancellable")
	}
	select {
	case <-ctx.Done():
		t.Fatal("fresh command started canceled")
	default:
	}
	if cause := context.Cause(ctx); cause != nil {
		t.Fatalf("fresh command started with cause %v", cause)
	}
	done()
	done = nil
	select {
	case <-ctx.Done():
	default:
		t.Fatal("done did not cancel the fresh command")
	}
	if cause := context.Cause(ctx); cause != context.Canceled {
		t.Fatalf("finished fresh command cause = %v, want context.Canceled", cause)
	}
	if slot.Cancel(session.UserCancelCause) {
		t.Fatal("fresh command left a registered slot after done")
	}
}
