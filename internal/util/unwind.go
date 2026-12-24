package util

import "errors"

// ErrUnwound is the outcome of work that a panic ended. Code that finds out by a
// flag its normal return sets also gives it to work that runtime.Goexit ended.
// Code that finds out by recover does not see Goexit and finishes the work as
// successful: FinishDeferred below, StatementScope.FinishDeferred in core and
// conn.request in the driver.
var ErrUnwound = errors.New("stuntgres: statement panicked")

// CleanUpUnwound runs the steps of a deferred cleanup while a panic or
// runtime.Goexit unwinds. A step that panics neither skips the later steps nor
// replaces the value that is unwinding.
func CleanUpUnwound(steps ...func()) {
	for _, step := range steps {
		func() {
			defer func() { _ = recover() }()
			step()
		}()
	}
}

// FinishDeferred replaces *err by finish(*err) at the end of a function:
//
//	defer util.FinishDeferred(&err, finish)
//
// It is for a finish that does more work, such as running triggers, after
// success. Nothing has set err when a panic unwinds: finish then gets
// ErrUnwound, and the panic goes on with its own value.
func FinishDeferred(err *error, finish func(error) error) {
	if interrupted := recover(); interrupted != nil {
		CleanUpUnwound(func() { _ = finish(ErrUnwound) })
		panic(interrupted)
	}
	*err = finish(*err)
}
