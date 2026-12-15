package ops

import (
	"context"
	"errors"
	"time"
)

func Outer(ctx context.Context) error { return Inner(ctx) }
func Inner(ctx context.Context) error { return errors.New("probe failure") }

type Worker struct{}

func (*Worker) Execute(_ int, ctx context.Context) error { return Inner(ctx) }
func PreserveNil(ctx context.Context) error {
	if ctx == nil {
		return nil
	}

	return errors.New("preserve nil received non-nil context")
}
func (*Worker) PreserveNil(_ int, ctx context.Context) error { return PreserveNil(ctx) }

type OptionalContext struct{}

func (*OptionalContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*OptionalContext) Done() <-chan struct{}       { return nil }
func (*OptionalContext) Err() error                  { return nil }
func (*OptionalContext) Value(any) any               { return nil }

func PreserveTypedNil(ctx context.Context) error {
	if optional, ok := ctx.(*OptionalContext); ok && optional == nil {
		return nil
	}

	return errors.New("typed nil context was replaced")
}

func Root() error                      { return nil }
func Unrecorded(context.Context) error { return errors.New("unrecorded failure") }
func Crash(context.Context)            { panic("application panic") }
func CrashIfNil(ctx context.Context) {
	if ctx == nil {
		panic("nil context panic")
	}
}
