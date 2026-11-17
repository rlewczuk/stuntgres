package parser

import "strings"

// uuidExtractFunctionName admits the selected scalar syntax without reserving
// either spelling as a keyword. Quoted case is retained for binder resolution.
func uuidExtractFunctionName(name string) bool {
	return strings.EqualFold(name, "uuid_extract_timestamp") || strings.EqualFold(name, "uuid_extract_version")
}
