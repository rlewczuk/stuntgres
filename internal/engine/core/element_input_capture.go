package core

import (
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// Capture recursive catalog input from one coherent authorization snapshot.
// Frozen expressions and newly bound expressions share these same owners.
func CaptureElementInput(auth AuthorizationView, op *session.Operation, input *sqltype.InputEnvironment) error {
	var err error
	if input.Regclass == nil {
		input.Regclass, err = captureRegclassInput(auth)
		if err != nil {
			return err
		}
	}
	if input.Regtype == nil {
		input.Regtype, err = CaptureRegtypeInput(auth, op)
		if err != nil {
			return err
		}
	}
	if input.Regproc == nil {
		input.Regproc, err = CaptureRoutineInput(auth, input.Regtype.(regobj.TypeInput))
	}
	if input.Regrole == nil {
		input.Regrole = regobj.RoleInput{Roles: auth.Roles}
	}
	if err == nil && input.Operator == nil {
		input.Operator, err = captureOperatorInput(auth, op)
	}
	if err == nil && (input.Regcollation == nil || input.Regnamespace == nil) {
		var resolver regobj.ObjectInput
		resolver, err = captureRegObjectInput(auth)
		if err == nil {
			input.Regcollation, input.Regnamespace = resolver, resolver
		}
	}
	if err == nil && input.RegTS == nil {
		input.RegTS, err = CaptureRegTSInput(auth)
	}
	return err
}

// captureCatalogInputLocked captures every input that reads the catalog with
// the rights and search path of auth: what a nested command of that role gets.
func (e *Engine) captureCatalogInputLocked(auth AuthorizationView, op *session.Operation, input *sqltype.InputEnvironment) error {
	if err := CaptureElementInput(auth, op, input); err != nil {
		return err
	}
	input.ACLItem = e.CaptureACLItemInput(auth, op)
	var err error
	input.TypeDiagnosticName, err = CaptureTypeDiagnosticName(auth)
	return err
}

// copyCatalogInput replaces in to what captureCatalogInputLocked captures by
// that of from. The other fields, which follow the settings, stay.
func copyCatalogInput(to *sqltype.InputEnvironment, from sqltype.InputEnvironment) {
	to.Regclass, to.Regtype, to.Regproc = from.Regclass, from.Regtype, from.Regproc
	to.Regrole, to.Operator, to.RegTS = from.Regrole, from.Operator, from.RegTS
	to.Regcollation, to.Regnamespace = from.Regcollation, from.Regnamespace
	to.ACLItem, to.TypeDiagnosticName = from.ACLItem, from.TypeDiagnosticName
}

// copyCatalogOutput does the same for the formatters that read the catalog.
func copyCatalogOutput(to *sqltype.OutputEnvironment, from sqltype.OutputEnvironment) {
	to.Regclass, to.Regtype, to.Regproc = from.Regclass, from.Regtype, from.Regproc
	to.Regrole, to.Operator, to.RegTS = from.Regrole, from.Operator, from.RegTS
	to.Regcollation, to.Regnamespace, to.ACLItem = from.Regcollation, from.Regnamespace, from.ACLItem
}
