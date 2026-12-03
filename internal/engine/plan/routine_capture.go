package plan

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

// RoutineCapture is what an installed wrapper adds to its functions kernel: the procedure
// captured at analysis and the ref that pins it.
type RoutineCapture struct {
	Procedure *catalog.Procedure
	Ref       ids.ObjectRef
}

func (c RoutineCapture) ObjectReference() ids.ObjectRef { return c.Ref }
func (c RoutineCapture) Captured() RoutineCapture       { return c }

// InstalledWrapper is any installed wrapper, for code that needs only its capture and its
// lexical children.
type InstalledWrapper interface {
	expr.Composite
	Captured() RoutineCapture
}
