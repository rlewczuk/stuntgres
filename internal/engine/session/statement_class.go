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

// ExplicitUtilityRefusal refuses an ExplicitUtility that the root did not
// exempt: block-only utilities inside a block, and any other in an explicit
// transaction. The caller supplies the utility's logical block status.
func ExplicitUtilityRefusal(stmt parser.Statement, state TxState, inBlock bool) error {
	command := StatementTraits(stmt).OutsideBlock
	if command != "" && inBlock {
		return sqlstate.New("25001", command+" cannot run inside a transaction block")
	}
	if command == "CREATE DATABASE" ||
		command == "DROP DATABASE" ||
		command == "CREATE TABLESPACE" ||
		command == "DROP TABLESPACE" ||
		command == "ALTER DATABASE SET TABLESPACE" ||
		command == "ALTER SYSTEM" ||
		state != TxActive {
		return nil
	}
	return UnsupportedInBlockError()
}

// UnsupportedInBlockError refuses a utility in an explicit transaction.
func UnsupportedInBlockError() error {
	return sqlstate.New("0A000", "statement is unsupported in an explicit transaction")
}
