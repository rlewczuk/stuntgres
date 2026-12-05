//go:build libspq && cgo && linux

package main

import "C"

// recoverAs turns a panic of the deferring export into its failure value.
// It must be deferred directly: recover works only in the deferred call itself.
func recoverAs[T any](result *T, failure T) {
	if recover() != nil {
		*result = failure
	}
}

// recoverAsBlocking is recoverAs for the exports that also report would-block:
// the failure is the zero result and no would-block.
func recoverAsBlocking[T any](result *T, wouldBlock *C.int) {
	if recover() != nil {
		var zero T
		*result = zero
		*wouldBlock = 0
	}
}

// recoverQuietly drops a panic of an export that returns nothing.
func recoverQuietly() {
	_ = recover()
}

// recoverAsEscapeFailure is the failure of the escape exports that write into the
// caller's buffer: length 0, an empty string in to and, when asked, the error flag.
func recoverAsEscapeFailure(result *C.size_t, to *C.char, errorOut *C.int) {
	if recover() != nil {
		*result = 0
		*to = 0
		if errorOut != nil {
			*errorOut = 1
		}
	}
}
