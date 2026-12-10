package pgserver

import (
	"encoding/base64"

	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

const redactedCredentialDiagnostic = "[REDACTED: role password statement]"

// Diagnostics can quote decoded values, individual tokens or entire queries.
// A text substitution on the original SQL spelling cannot protect them.
func redactCredentialDiagnostic(m *queryMessage) {
	if m.Type != "E" && m.Type != "N" {
		return
	}
	fields, _ := m.Decoded.(map[string]string)
	severity := "ERROR"
	if m.Type == "N" {
		severity = "NOTICE"
	}
	body := pgsession.DiagnosticBody(sqlstate.Error{
		Severity:            fields["severity"],
		SeverityUnlocalized: fields["severity_unlocalized"],
		Code:                fields["code"],
		Position:            fields["position"],
		InternalPosition:    fields["internal_position"],
		Message:             redactedCredentialDiagnostic,
	}, severity)
	m.Data, m.Decoded = base64.StdEncoding.EncodeToString(body), errorFields(body)
}
