package tsearch

// Runtime carries the statement host into the text-search runtime bodies: its
// methods implement functions.TextSearchRuntime. With H a pointer type it is
// one pointer wide, so returning it in an interface does not allocate.
type Runtime[A Authority[A], H Host[A]] struct{ Host H }

// RuntimeOf is the runtime over the statement host h.
func RuntimeOf[A Authority[A], H Host[A]](h H) Runtime[A, H] { return Runtime[A, H]{Host: h} }
