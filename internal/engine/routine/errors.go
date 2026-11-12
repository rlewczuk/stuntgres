package routine

import (
	"strings"

	"stuntgres/internal/parser"
)

// objectNameText joins the parts of a parsed name with dots, like the
// engine's helper; quoting is not reapplied.
func objectNameText(n parser.ObjectName) string {
	parts := make([]string, len(n.Parts))
	for i, p := range n.Parts {
		parts[i] = p.Text
	}
	return strings.Join(parts, ".")
}
