package core_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
)

// maintenanceState is everything the owner environment may change of its
// statement and operation.
type maintenanceState struct {
	Restricted           *session.RestrictedInvocation
	EffectiveUser        *session.EffectiveUserInvocation
	Settings             session.CommandSettings
	NoticeThreshold      session.NoticeLevel
	NonstandardStrings   bool
	ForeignKeyActionAuth *core.AuthorizationView
	RowSecurity          bool
	Identity             exec.IdentitySnapshot
	CurrentUser, Routine any
	NamesRoles           bool
}

func captureMaintenanceState(t *testing.T, scope *core.StatementScope) maintenanceState {
	t.Helper()
	op, e := scope.Op, scope.Engine()
	e.Mu.Lock()
	auth, err := scope.RoutineAuthorizationLocked()
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return maintenanceState{
		Restricted: op.Restricted, EffectiveUser: op.EffectiveUser, Settings: op.CommandSettings,
		NoticeThreshold: op.NoticeThreshold, NonstandardStrings: op.NonstandardStrings,
		ForeignKeyActionAuth: scope.ForeignKeyActionAuth, RowSecurity: scope.RowSecurity, Identity: scope.Identity,
		CurrentUser: auth.State.CurrentUser, Routine: scope.RoutineAuth.State.CurrentUser,
		NamesRoles: scope.Input.Regrole != nil,
	}
}

func TestMaintenanceOwnerRestoresEveryExit(t *testing.T) {
	boom := errors.New("boom")
	definer := func(t *testing.T, scope *core.StatementScope, owner *catalog.Relation) {
		// A panic skips the routine's own leave.
		if _, err := core.ScopeEnterRoutineEnvironment(scope, &catalog.Procedure{Owner: owner.Owner, SecurityDefiner: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		finish func(*testing.T, *core.StatementScope, *catalog.Relation, context.CancelFunc) error
		want   error
		panics bool
	}{
		{name: "success", finish: func(*testing.T, *core.StatementScope, *catalog.Relation, context.CancelFunc) error { return nil }},
		{name: "error", want: boom, finish: func(*testing.T, *core.StatementScope, *catalog.Relation, context.CancelFunc) error { return boom }},
		{name: "cancel", want: context.Canceled, finish: func(_ *testing.T, scope *core.StatementScope, _ *catalog.Relation, cancel context.CancelFunc) error {
			cancel()
			return scope.Op.Context().Err()
		}},
		{name: "panic", panics: true, finish: func(*testing.T, *core.StatementScope, *catalog.Relation, context.CancelFunc) error { panic(boom) }},
		{name: "panic_in_definer", panics: true, finish: func(t *testing.T, scope *core.StatementScope, owner *catalog.Relation, _ context.CancelFunc) error {
			definer(t, scope, owner)
			panic(boom)
		}},
		{name: "panic_in_nested_frame", panics: true, finish: func(t *testing.T, scope *core.StatementScope, owner *catalog.Relation, _ context.CancelFunc) error {
			return scope.WithMaintenanceOwner(owner, func(*exec.Context) error {
				definer(t, scope, owner)
				panic(boom)
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			for _, q := range []string{"CREATE ROLE mo_owner", "CREATE TABLE owned(n INT)", "ALTER TABLE owned OWNER TO mo_owner"} {
				enginetest.Run(t, e, q)
			}
			owned := e.Catalog.State.MustRelation(enginetest.RoleTableRef(t, e, "owned").Address)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			op, err := enginetest.StartSession(t, e, nil).Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer op.Done()
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			defer scope.Finish(nil)
			if err := scope.Gate(enginetest.Statement(t, "SELECT 1")); err != nil {
				t.Fatal(err)
			}
			if err := core.ScopeSnapshotDataPhase(scope); err != nil {
				t.Fatal(err)
			}
			// An enclosing referential action must not lend its actor to the work.
			e.Mu.Lock()
			actor, err := scope.RoutineAuthorizationLocked()
			e.Mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			scope.RoutineAuth, scope.ForeignKeyActionAuth = actor, &actor
			before := captureMaintenanceState(t, scope)
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				err = scope.WithMaintenanceOwner(owned, func(*exec.Context) error {
					if scope.ForeignKeyActionAuth != nil {
						t.Error("referential actor survives the switch to the owner")
					}
					// The projections that SET refreshes inside the frame.
					settings := op.EffectiveSettings()
					settings.Mu.Lock()
					for name, value := range map[string]string{
						"default_table_access_method": "local", "default_tablespace": "local", "temp_tablespaces": "local",
						"client_min_messages": "error",
					} {
						settings.Values[name] = value
					}
					settings.TempTablespaces = new(session.TempTablespaceAssignment)
					op.RefreshInvocationSettingsLocked(settings)
					settings.Mu.Unlock()
					op.LockTimeout, op.DeadlockDelay, op.NonstandardStrings = 1, 1, !before.NonstandardStrings
					return tc.finish(t, scope, owned, cancel)
				})
			}()
			if tc.panics != (recovered != nil) || !tc.panics && !errors.Is(err, tc.want) || tc.panics && recovered != any(boom) {
				t.Fatal("outcome", err, recovered)
			}
			after := reflect.ValueOf(captureMaintenanceState(t, scope))
			want := reflect.ValueOf(before)
			for i := range want.NumField() {
				if !reflect.DeepEqual(after.Field(i).Interface(), want.Field(i).Interface()) {
					t.Errorf("%s: %+v, want %+v", want.Type().Field(i).Name, after.Field(i).Interface(), want.Field(i).Interface())
				}
			}
		})
	}
}
