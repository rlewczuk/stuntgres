package sqltype

import "strings"

// QuoteLiteral renders text as an SQL string literal: wrapped in single
// quotes, with every single quote inside doubled. Backslashes are left as
// they are, so the result is the standard-conforming-strings form.
func QuoteLiteral(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}
