package core

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

func restrictedParameter(op *session.Operation, name string) error {
	name = settings.FoldName(name)
	if name == "role" || name == "session_authorization" {
		if localUserChange(op) {
			return sqlstate.New("42501", fmt.Sprintf("cannot set parameter %q within security-definer function", name))
		}
		if op.Restricted != nil {
			return sqlstate.New("42501", fmt.Sprintf("cannot set parameter %q within security-restricted operation", name))
		}
	}
	return nil
}

// localUserChange reports whether op runs inside a definer function or a
// referential action, also when a maintenance command started inside one. The
// session's identity must not change there: it would outlive the frame.
func localUserChange(op *session.Operation) bool {
	if op.EffectiveUser != nil || op.Restricted != nil && op.Restricted.LocalUser {
		return true
	}
	s := ActiveScopeOfLease(op.Lease)
	return s != nil && s.ForeignKeyActionAuth != nil
}

// AdjustCreationPersistence is access.AdjustRelationCreationPersistence and then
// CheckRestrictedPersistence.
func AdjustCreationPersistence(op *session.Operation, auth AuthorizationView, ns ids.ObjectRef, requested string) (string, error) {
	persistence, err := access.AdjustRelationCreationPersistence(auth.View, auth, ns, requested)
	if err == nil {
		err = CheckRestrictedPersistence(op, persistence)
	}
	return persistence, err
}

// CheckRestrictedPersistence checks the adjusted persistence of a relation that
// op creates. Every kind of temporary relation, however it is spelled, would
// outlive a security-restricted operation in the session.
func CheckRestrictedPersistence(op *session.Operation, persistence string) error {
	if op.Restricted != nil && persistence == "temporary" {
		return sqlstate.New("42501", "cannot create temporary table within security-restricted operation")
	}
	return nil
}

// admitDeferredEvent refuses to queue a constraint event past the end of a
// security-restricted operation, where it would run as somebody else. Events
// that the enclosing command queued before are not affected.
func (s *StatementScope) admitDeferredEvent(constraint ids.OID, deferrable, initiallyDeferred bool) error {
	if s.Op.Restricted != nil && s.constraintModes().Deferred(constraint, deferrable, initiallyDeferred) {
		return sqlstate.New("42501", "cannot fire deferred trigger within security-restricted operation")
	}
	return nil
}

// AdmitDeferredEvent implements dml.Host.
func (h *statementHost) AdmitDeferredEvent(constraint ids.OID, deferrable, initiallyDeferred bool) error {
	return h.scope().admitDeferredEvent(constraint, deferrable, initiallyDeferred)
}

func restrictedStatement(op *session.Operation, statement parser.Statement) error {
	if op.Restricted == nil {
		switch s := statement.(type) {
		case *parser.RoleSelection:
			return restrictedParameter(op, "role")
		case *parser.SessionAuthorization:
			return restrictedParameter(op, "session_authorization")
		case *parser.Set:
			return restrictedParameter(op, s.Name.Text)
		case *parser.Reset:
			if !s.All {
				return restrictedParameter(op, s.Name.Text)
			}
		}
		return nil
	}
	switch s := statement.(type) {
	case *parser.RoleSelection:
		return restrictedParameter(op, "role")
	case *parser.SessionAuthorization:
		return restrictedParameter(op, "session_authorization")
	case *parser.Set:
		return restrictedParameter(op, s.Name.Text)
	case *parser.Reset:
		if !s.All {
			return restrictedParameter(op, s.Name.Text)
		}
	case *parser.DeclareCursor:
		if s.Hold {
			return sqlstate.New("42501", "cannot create a cursor WITH HOLD within security-restricted operation")
		}
	default:
		if name := session.StatementTraits(statement).RestrictedCommand; name != "" {
			return sqlstate.New("42501", fmt.Sprintf("cannot execute %s within security-restricted operation", name))
		}
	}
	return nil
}
