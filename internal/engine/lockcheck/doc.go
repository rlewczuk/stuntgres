// Package lockcheck holds the test that verifies the Engine.Mu contract of
// every function under internal/engine. It has no production code.
//
// The contract a function declares is in its name; see "Engine.Mu contract"
// in internal/engine/core/README.md. The test interprets each function body
// path by path and takes the contracts of the functions it calls on trust.
//
// A second test follows the maps of storage.Store and rejects code that may
// change a published one in place.
package lockcheck
