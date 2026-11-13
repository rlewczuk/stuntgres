package schemadef

import "stuntgres/internal/sqlstate"

// detailError is sqlError with a detail line.
func detailError(code, message, detail string) error {
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Detail: detail}
}
