package parser

import "strings"

// typeInquiryFunctionName admits only the selected scalar family; normal
// function resolution still owns exact spelling and namespace visibility.
func typeInquiryFunctionName(name string) bool {
	return strings.EqualFold(name, "format_type") || strings.EqualFold(name, "pg_basetype") || strings.EqualFold(name, "pg_typeof")
}
