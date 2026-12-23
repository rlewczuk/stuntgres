package session

import (
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// ForeignGrantKind reports whether a GRANT object kind is a wrapper or server.
func ForeignGrantKind(kind parser.ObjectGrantKind) bool {
	return kind == parser.ObjectGrantKindForeignServer || kind == parser.ObjectGrantKindForeignDataWrapper
}

// ReadOnlyRefusal refuses a modifying utility in a read-only transaction.
func ReadOnlyRefusal(stmt parser.Statement, readOnly bool) error {
	if !readOnly {
		return nil
	}
	traits := StatementTraits(stmt)
	if traits.ReadOnlyExempt {
		return nil
	}
	tag := traits.ModifyingTag()
	if tag == "" {
		return nil
	}
	return sqlstate.New("25006", "cannot execute "+tag+" in a read-only transaction")
}

// NonVolatileUtilityRefusal refuses a utility statement in a non-volatile
// function. Optimizable statements reach analysis before the read-only check.
func NonVolatileUtilityRefusal(stmt parser.Statement) error {
	if parser.Optimizable(stmt) {
		return nil
	}
	return sqlstate.New("0A000", StatementTraits(stmt).RoutineCommandTag()+" is not allowed in a non-volatile function")
}

// UnsupportedInBlockError refuses a utility in an explicit transaction.
func UnsupportedInBlockError() error {
	return sqlstate.New("0A000", "statement is unsupported in an explicit transaction")
}
