package spq

import "stuntgres/internal/sqltype"

// EncodingToChar returns the canonical encoding name, or an empty string for an invalid ID.
func EncodingToChar(id int) string {
	return sqltype.EncodingName(id)
}

// CharToEncoding returns the encoding ID, or -1 for an unknown name, including empty input.
func CharToEncoding(name string) int {
	return sqltype.EncodingID(name)
}
