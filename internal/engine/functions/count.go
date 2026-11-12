package functions

// countSignature describes only the intrinsic argument shape. Catalog visibility
// and diagnostics remain with the engine binder.
type countSignature uint8

const (
	countCallable countSignature = iota
	countTooMany
	countMismatch
	countRequiresStar
)

func analyzeCountSignature(countName, star bool, arity int) countSignature {
	if arity > 100 {
		return countTooMany
	}
	if !countName || (!star && arity > 1) {
		return countMismatch
	}
	if !star && arity == 0 {
		return countRequiresStar
	}
	return countCallable
}
