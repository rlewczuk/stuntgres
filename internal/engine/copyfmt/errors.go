package copyfmt

import (
	"strconv"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// insertError builds an ERROR with an optional statement position.
func insertError(code, message string, pos parser.Position) error {
	position := ""
	if pos.Character > 0 {
		position = strconv.Itoa(pos.Character)
	}
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Position: position}
}
