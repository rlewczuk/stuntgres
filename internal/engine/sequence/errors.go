package sequence

import (
	"strings"
)

// commentLiteral quotes a comment as an escape string literal, exactly as
// the engine's dump does.
func commentLiteral(text string) string {
	return "E'" + strings.ReplaceAll(strings.ReplaceAll(text, "\\", "\\\\"), "'", "''") + "'"
}
