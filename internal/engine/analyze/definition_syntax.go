package analyze

import (
	"errors"

	"stuntgres/internal/parser"
)

// DefinitionCopy pairs a stored definition as written with the copy that was
// admitted and is bound for it.
type DefinitionCopy struct{ Written, Bound parser.Statement }

// StoresDefinition reports whether stmt is a CREATE statement whose query is
// stored. Admission copies such a statement before it locks its relations.
func StoresDefinition(stmt parser.Statement) bool {
	switch s := stmt.(type) {
	case *parser.CreateView:
		return true
	case *parser.CreateQueryTable:
		return s.Form == parser.CreateMaterializedView
	}
	return false
}

// definitionSyntax returns the tree a stored definition is bound on. Binding
// freezes clauses into it, so it is never the caller's statement: it is the copy
// that was admitted for stmt, or a new one when nothing was admitted.
func definitionSyntax(stmt parser.Statement, admission *LockAdmission) (parser.Statement, error) {
	if admission == nil || admission.Queries == nil {
		return parser.CopyStatement(stmt), nil
	}
	if d := admission.Definition; d.Bound != nil && (stmt == d.Written || stmt == d.Bound) {
		return d.Bound, nil
	}
	// Admission is keyed by syntax, so no other tree can be bound under it.
	return nil, errors.New("stuntgres: stored definition was not admitted on its own syntax")
}
