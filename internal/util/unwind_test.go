package util

import (
	"errors"
	"testing"
)

func TestFinishDeferred(t *testing.T) {
	failure, finished := errors.New("work"), errors.New("finish")
	for _, test := range []struct {
		name          string
		value         any
		outcome, want error
	}{
		{name: "success", want: finished},
		{name: "failure", outcome: failure, want: finished},
		{name: "panic", value: &struct{ name string }{"work"}, outcome: ErrUnwound},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got, outcome error
			var value any
			steps := 0
			func() {
				defer func() { value = recover() }()
				got = func() (err error) {
					defer FinishDeferred(&err, func(err error) error {
						outcome = err
						if test.value != nil {
							CleanUpUnwound(func() { panic("step") }, func() { steps++ })
							panic("cleanup")
						}
						return finished
					})
					if test.value != nil {
						panic(test.value)
					}
					return test.outcome
				}()
			}()
			if value != test.value || outcome != test.outcome || got != test.want || test.value != nil && steps != 1 {
				t.Fatal(value, outcome, got, steps)
			}
		})
	}
}
