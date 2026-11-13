package routine

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/parser"
)

func GrantRoutineKindMatches(target parser.ObjectGrantKind, kind catalog.RoutineKind) bool {
	switch target {
	case parser.ObjectGrantKindFunction:
		return kind == catalog.FunctionRoutine || kind == catalog.AggregateRoutine || kind == catalog.WindowRoutine
	case parser.ObjectGrantKindProcedure:
		return kind == catalog.ProcedureRoutine
	case parser.ObjectGrantKindRoutine:
		return kind == catalog.FunctionRoutine || kind == catalog.AggregateRoutine || kind == catalog.WindowRoutine || kind == catalog.ProcedureRoutine
	}
	return false
}
