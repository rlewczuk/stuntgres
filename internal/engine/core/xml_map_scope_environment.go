package core

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/session"
)

// enterEffectiveUser makes actor the acting role: the actual expression actor of
// generated scope SELECTs, or the role that queued a trigger event. This is not a catalog routine or a settings/security boundary.
// Its lifetime encloses producer close and nested SQL scratch restoration.
func (s *StatementScope) enterEffectiveUser(actor authorization.PrincipalRef) (leave func(error) error, err error) {
	op := s.Op
	previous, foreign, ownEvent := op.EffectiveUser, s.ForeignKeyActionAuth, s.actionOwnEvent
	identity, inquiry, authority := s.Identity, s.Inquiry, s.RoutineAuth
	input, output, presentation, rowSecurity := s.Input, s.Output, s.presentationSlot, s.RowSecurity
	op.EffectiveUser = &session.EffectiveUserInvocation{Owner: actor, Parent: previous, Restricted: op.Restricted}
	s.replaceActor(nil)
	leave = func(primary error) error {
		op.EffectiveUser = previous
		s.ForeignKeyActionAuth, s.actionOwnEvent = foreign, ownEvent
		cleanup := op.Context().Err()
		if cleanup == nil {
			s.presentationSlot = nil
			cleanup = s.refreshRestrictedPresentation()
			if cleanup == nil {
				cleanup = op.Context().Err()
			}
		}
		if cleanup != nil {
			s.Identity, s.Inquiry, s.RoutineAuth = identity, inquiry, authority
			s.Input, s.Output, s.presentationSlot, s.RowSecurity = input, output, presentation, rowSecurity
		}
		if primary != nil {
			return primary
		}
		return cleanup
	}
	s.presentationSlot = nil
	if err := s.refreshRestrictedPresentation(); err != nil {
		return nil, leave(err)
	}
	if err := op.Context().Err(); err != nil {
		return nil, leave(err)
	}
	return leave, nil
}
