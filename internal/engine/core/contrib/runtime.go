package contrib

// Runtime carries the statement host into the contrib runtime bodies.
// functionHost.Contrib returns it as functions.ContribRuntime, and
// statementHost methods enter it for the executor's per-family Runtimes. With
// H a pointer type it is one pointer wide, so returning it in an interface does
// not allocate.
type Runtime[A Authority, H Host[A]] struct{ Host H }

// RuntimeOf is the runtime over the statement host h.
func RuntimeOf[A Authority, H Host[A]](h H) Runtime[A, H] { return Runtime[A, H]{Host: h} }
