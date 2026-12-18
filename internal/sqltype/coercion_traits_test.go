package sqltype

import "testing"

func TestCoercionTraitsComplete(t *testing.T) {
	for m := identity; int(m) < coercionMethodCount; m++ {
		traits := coercionTraitsOf(m)
		if traits.FunctionExpression == functionExpressionUnset ||
			traits.FunctionCastShortcut == functionShortcutUnset ||
			traits.SessionDependent == sessionDependentUnset ||
			traits.ExactSnapshot == exactSnapshotUnset ||
			traits.HeapRewrite == heapRewriteUnset {
			t.Errorf("coercion method %d has incomplete traits: %+v", m, traits)
		}
	}
}
