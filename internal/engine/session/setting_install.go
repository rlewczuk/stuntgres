package session

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// ValidateValueLocked runs session-sensitive pure check hooks without changing
// recognition, actions, timers or values. Caller holds Settings.Mu.
func (s *SettingsStore) ValidateValueLocked(d settings.Definition, value *settings.Value) error {
	if err := s.checkStatistics(d.Name, value); err != nil {
		return err
	}
	if d.Name == "temp_buffers" && value != nil && !s.canChangeTempBuffers(*value) {
		return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22023",
			Message: fmt.Sprintf(`invalid value for parameter "temp_buffers": %d`, int64(value.Number)),
			Detail:  `"temp_buffers" cannot be changed after any temporary tables have been accessed in the session.`}
	}
	return nil
}

func (s *SettingsStore) canChangeTempBuffers(value settings.Value) bool {
	initialized := atomic.LoadInt64(&s.physicalStore().temporaryBuffers)
	return initialized == 0 || int64(value.Number) == initialized
}

// AdmitLocked checks that op is a live publication operation and that
// the store is still attached. Caller holds Settings.Mu then Session.Mu.
func (s *SettingsStore) AdmitLocked(domain *ids.Domain, op *Operation) error {
	if err := PublicationOperationLocked(domain, op); err != nil {
		return err
	}
	if s.Ended {
		return errors.New("stuntgres: settings attachment ended")
	}
	return nil
}

// ApplyLocked atomically installs recognition, the transaction action
// and the effective typed/text override of d for op. A nil value resets d.
// Caller holds Engine.Mu, Settings.Mu and op.Session.Mu, in that order.
func (s *SettingsStore) ApplyLocked(
	op *Operation,
	domain *ids.Domain,
	registry settings.Registry,
	d settings.Definition,
	value *settings.Value,
	notice *sqlstate.Error,
	action SettingAction,
) (string, error) {
	if err := s.AdmitLocked(domain, op); err != nil {
		return "", err
	}
	if err := s.ValidateValueLocked(d, value); err != nil {
		return "", err
	}
	beforeStats := s.Value("stats_fetch_consistency")
	beforeRole := ""
	if d.Name == "session_replication_role" {
		beforeRole = s.TypedValue(d.Name).Text
		nextRole := s.DefaultTyped[d.Name].Text
		if value != nil {
			nextRole = value.Text
		}
		if nextRole != beforeRole {
			if err := op.Session.PlanGenerationHeadroom(op, 1); err != nil {
				return "", err
			}
		}
	}
	s.Touch(d.Name, action)
	if _, registered := s.EffectiveDefinitionLocked(registry, d.Name); !registered {
		s.Placeholders[d.Name] = true
	}
	if value == nil {
		delete(s.Values, d.Name)
		delete(s.Typed, d.Name)
	} else {
		s.Values[d.Name] = d.Format(*value)
		s.Typed[d.Name] = *value
	}
	if d.Name == "session_replication_role" {
		s.RuleRoleChanged(beforeRole)
	}
	s.StatsChanged(beforeStats)
	if !s.Invocation && (d.Name == "transaction_timeout" || d.Name == "idle_in_transaction_session_timeout" || d.Name == "idle_session_timeout") {
		op.Session.PublishTimeoutSettingsLocked(s, d.Name == "transaction_timeout", time.Now())
	}
	if notice != nil {
		op.EmitNotice(LevelNotice, *notice)
	}
	return s.Value(d.Name), nil
}

// ResetAllLocked resets every session-settable override. Defaults and
// placeholder recognition remain intact; the default provider is never
// invoked again. Caller holds Settings.Mu then Session.Mu of s.Session.
func (s *SettingsStore) ResetAllLocked(registry settings.Registry) {
	s.reconcilePgTrgmLocked()
	s.reconcileAutoExplainLocked()
	beforeRole := s.TypedValue("session_replication_role").Text
	beforeStats := s.Value("stats_fetch_consistency")
	timeoutChanged, transactionAssignment := false, false
	for key := range s.Values {
		if d, ok := s.EffectiveDefinitionLocked(registry, key); ok &&
			d.Access != settings.Session &&
			!(d.Access == settings.Privileged && parameterGrantSetting(d.Name)) {
			continue
		}
		s.Touch(key, SettingSet)
		delete(s.Values, key)
		delete(s.Typed, key)
		if key == "temp_tablespaces" {
			s.AcceptTempTablespacesLocked(nil)
		}
		switch key {
		case "transaction_timeout":
			timeoutChanged, transactionAssignment = true, true
		case "idle_in_transaction_session_timeout", "idle_session_timeout":
			timeoutChanged = true
		}
	}
	s.RuleRoleChanged(beforeRole)
	s.StatsChanged(beforeStats)
	if timeoutChanged && !s.Invocation {
		s.Session.PublishTimeoutSettingsLocked(s, transactionAssignment, time.Now())
	}
}

// ShowAllRowsLocked returns the SHOW ALL rows (name, setting,
// description) in registry order, omitting restricted rows unless readRestricted
// grants captured effective-user authority. Caller holds Settings.Mu.
func (s *SettingsStore) ShowAllRowsLocked(
	ctx context.Context,
	registry settings.Registry,
	typ *sqltype.Descriptor,
	readRestricted bool,
) ([][]sqltype.Value, error) {
	rows := make([][]sqltype.Value, 0, len(registry.Order()))
	err := s.VisitDefinitionsLocked(registry, func(d settings.Definition) error {
		key := d.Name
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Flags.NoShowAll() || (d.ReadRestricted && !readRestricted) {
			return nil
		}
		rows = append(rows, []sqltype.Value{sqltype.String(typ, settings.DisplayName(key)), sqltype.String(typ, s.Value(key)), sqltype.String(typ, d.Description)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
