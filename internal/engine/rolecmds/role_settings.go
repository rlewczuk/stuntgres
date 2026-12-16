package rolecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
)

// settingsRequest adapts the two SQL entry points to one persisted-row protocol.
// It retains syntax only, never a resolved target or execution authority.
type settingsRequest struct {
	role        *parser.AlterRoleSettings
	database    *parser.AlterDatabaseSettings
	set         *parser.Set
	reset       *parser.Reset
	fromCurrent bool
}

func (s settingsRequest) plan(view access.View) (role.RoleSettingsTarget, error) {
	if s.database != nil {
		return role.PlanDatabaseSettingsTarget(view, s.database.Database)
	}
	return role.PlanRoleSettingsTarget(view, s.role)
}

// ExecuteRoleSettings changes persisted defaults, not the issuing session.
func ExecuteRoleSettings(scope *core.StatementScope, s *parser.AlterRoleSettings, count int) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	return executeSettings(scope, settingsRequest{role: s, set: s.Set, reset: s.Reset, fromCurrent: s.FromCurrent}, count)
}

// ExecuteDatabaseSettings uses the same database-only row as ALTER ROLE ALL
// IN DATABASE. Both spellings share writer admission and publication fences.
func ExecuteDatabaseSettings(scope *core.StatementScope, s *parser.AlterDatabaseSettings, count int) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	return executeSettings(scope, settingsRequest{database: s, set: s.Set, reset: s.Reset, fromCurrent: s.FromCurrent}, count)
}

// roleSettingsCapture is what the unlocked settings loop needs from its capture window.
type roleSettingsCapture struct {
	view  core.AuthorizationView
	fresh role.RoleSettingsTarget
	row   []access.RoleSetting
}

// captureRoleSettingsLocked reauthorizes the settings target and captures its row.
// Engine.Mu is held on entry and on return.
func captureRoleSettingsLocked(e *core.Engine, op *session.Operation, s settingsRequest, target role.RoleSettingsTarget) (roleSettingsCapture, error) {
	var c roleSettingsCapture
	v, err := e.AuthorizationLocked(op)
	if err != nil {
		return c, err
	}
	if v.RoleRecord.Revision == ^uint64(0) {
		return c, fmt.Errorf("stuntgres: authorization revision exhausted")
	}
	fresh, err := s.plan(v.View)
	if err != nil {
		return c, err
	}
	// Lock admission never authorizes a same-name replacement principal.
	if fresh.Key != target.Key {
		return c, ids.ErrCatalogReplaced
	}
	c = roleSettingsCapture{
		view:  v,
		fresh: fresh,
		row:   v.RoleRecord.Settings.Lookup(fresh.Key),
	}
	return c, nil
}

// publishRoleSettingsLocked rechecks the captured generation and publishes the
// next settings row, reporting a stale capture as retry.
// Engine.Mu is held on entry and on return.
func publishRoleSettingsLocked(e *core.Engine, op *session.Operation, s settingsRequest, target role.RoleSettingsTarget, c roleSettingsCapture, next []access.RoleSetting) (bool, error) {
	current, err := e.AuthorizationLocked(op)
	if err != nil {
		return false, err
	}
	checked, err := s.plan(current.View)
	if err != nil {
		return false, err
	}
	if checked.Key != target.Key {
		return false, ids.ErrCatalogReplaced
	}
	if current.RoleRecord != c.view.RoleRecord || current.Catalog.State() != c.view.Catalog.State() || current.State != c.view.State {
		return true, nil
	}
	if err := op.Context().Err(); err != nil {
		return false, err
	}
	if slices.Equal(c.row, next) {
		return false, nil
	}
	op.Session.Mu.Lock()
	err = core.PublishOperationLocked(e, op)
	if err == nil && c.fresh.Database != nil {
		err = e.FenceRoleSettingDatabaseLocked(op, c.fresh.Key.Database, c.fresh.Database)
	}
	if err == nil {
		err = core.InstallOperationRolesLocked(e, op, current.RoleRecord.WithSettings(current.RoleRecord.Settings.WithRow(c.fresh.Key, next)))
	}
	op.Session.Mu.Unlock()
	return false, err
}

// Scope writers wait without Engine.Mu and reauthorize after admission.
func executeSettings(scope *core.StatementScope, s settingsRequest, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	op := scope.Op
	e.Mu.Lock()
	v, err := e.AuthorizationLocked(op)
	var target role.RoleSettingsTarget
	if err == nil {
		target, err = s.plan(v.View)
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if scope.LockTicket != nil {
		if err := scope.AcquireRoleSetting(target.Key); err != nil {
			return core.Result{}, err
		}
	}
	for {
		e.Mu.Lock()
		c, err := captureRoleSettingsLocked(e, op, s, target)
		e.Mu.Unlock()
		if err != nil {
			return core.Result{}, err
		}
		noticeStart := len(op.Notices)
		next, err := settingsRow(e, op, s, c.row)
		if err != nil {
			return core.Result{}, err
		}
		e.Mu.Lock()
		retry, err := publishRoleSettingsLocked(e, op, s, target, c, next)
		e.Mu.Unlock()
		if retry {
			op.Notices = op.Notices[:noticeStart]
			continue
		}
		return core.Result{}, err
	}
}

// settingsRow copies only the selected row and never installs live settings.
func settingsRow(e *core.Engine, op *session.Operation, s settingsRequest, row []access.RoleSetting) ([]access.RoleSetting, error) {
	if s.reset != nil && s.reset.All {
		var next []access.RoleSetting
		for _, entry := range row {
			allowed, err := e.PersistedSettingResetAllowed(op, entry.Name)
			if err != nil {
				return nil, err
			}
			if !allowed {
				next = append(next, entry)
			}
		}
		return next, nil
	}
	var name string
	var input *string
	var err error
	if s.set != nil {
		name = s.set.Name.Text
		if s.fromCurrent {
			var value string
			name, value, err = e.PersistedSettingCurrent(op, name)
			input = &value
		} else {
			input, err = session.SetInput(op, s.set, false)
		}
	} else {
		name = s.reset.Name.Text
	}
	if err != nil {
		return nil, err
	}
	// PostgreSQL does not inspect an unknown reset name without an exact row.
	if input == nil && len(row) == 0 {
		return row, nil
	}
	canonical, stored, err := e.ValidatePersistedSetting(op, name, input)
	if err != nil {
		return nil, err
	}
	key := settings.FoldName(canonical)
	index := slices.IndexFunc(row, func(entry access.RoleSetting) bool { return settings.FoldName(entry.Name) == key })
	if input == nil {
		if index < 0 {
			return row, nil
		}
		next := slices.Clone(row)
		return slices.Delete(next, index, index+1), nil
	}
	next := slices.Clone(row)
	entry := access.RoleSetting{Name: canonical, Value: stored}
	if index < 0 {
		next = append(next, entry)
	} else {
		next[index] = entry
	}
	return next, nil
}
