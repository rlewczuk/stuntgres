package ddl

import (
	"strconv"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// CreationError places a creation diagnostic at the first part of the created
// object's name; other errors pass through.
func CreationError(err error, name parser.ObjectName) error {
	if diagnostic, ok := err.(*sqlstate.Error); ok && len(name.Parts) > 0 {
		copy := *diagnostic
		copy.Position = strconv.Itoa(name.Parts[0].Pos.Character)
		return &copy
	}
	return err
}
