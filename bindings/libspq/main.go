//go:build libspq && cgo && linux

// Command libspq is the cgo shim of the libspq C library (docs/LIBSPQ.md). It is
// built only by `make libspq`, with -tags libspq and -buildmode=c-shared or
// c-archive; without the tag the directory contains no Go files.
package main

/*
#cgo CFLAGS: -std=c11 -D_GNU_SOURCE -Wall -Wextra -Werror -fvisibility=hidden -I${SRCDIR}/include
*/
import "C"

func main() {}
