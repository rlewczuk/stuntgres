package core_test

import (
	"reflect"
	"stuntgres/internal/engine/functions"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

type transitionActionHost struct {
	dml.FinishHost
	t             *testing.T
	scope         *core.StatementScope
	integer       *sqltype.Descriptor
	steps         []string
	caller, owner authorization.PrincipalRef
}

func (h *transitionActionHost) depth(want int64) {
	h.t.Helper()
	value, err := h.FinishHost.FunctionHost().(functions.TriggerDepthRuntime).TriggerDepthValue(h.integer)
	got, numberErr := value.Integer()
	if err != nil || numberErr != nil || got != want {
		h.t.Fatal("unpaired RI trigger depth", got, want, err, numberErr)
	}
}

// Identity is lexical command presentation scratch. Actual invocation authority
// is selected afresh from the operation and the currently borrowed RI actor.
func (h *transitionActionHost) actor(want authorization.PrincipalRef) {
	h.t.Helper()
	e := h.scope.Engine()
	e.Mu.Lock()
	auth, err := h.scope.RoutineAuthorizationLocked()
	e.Mu.Unlock()
	if err != nil || auth.State.CurrentUser != want || h.scope.Op.EffectiveUser != nil || h.scope.Op.Restricted != nil {
		h.t.Fatal("live invocation authority was not restored", auth.State.CurrentUser, want, err)
	}
}

func (h *transitionActionHost) CompleteAfterStatement(ref ids.ObjectRef, event stored.TriggerEvent) error {
	h.depth(1)
	h.actor(h.owner)
	if h.scope.ForeignKeyActionAuth == nil {
		h.t.Fatal("qualification lost borrowed child authority")
	}
	h.steps = append(h.steps, "qualify")
	if err := h.FinishHost.CompleteAfterStatement(ref, event); err != nil {
		return err
	}
	for _, frame := range core.ScopeAfterTestFrames(h.scope) {
		if frame.Qualified != 1 || frame.RowCursor != 0 || frame.Segments[0].Frozen {
			h.t.Fatal("RI completion exposed bodies before paired unwind", frame)
		}
	}
	return nil
}

func (h *transitionActionHost) SwapForeignKeyActionAuthority(auth dml.Authority) dml.Authority {
	previous := h.FinishHost.SwapForeignKeyActionAuthority(auth)
	if auth == nil {
		h.depth(1)
		h.actor(h.caller)
		h.steps = append(h.steps, "restore-actor")
	} else {
		h.steps = append(h.steps, "borrow-actor")
	}
	return previous
}

func (h *transitionActionHost) LeaveForeignKeyTrigger() {
	h.FinishHost.LeaveForeignKeyTrigger()
	h.depth(0)
	h.actor(h.caller)
	h.steps = append(h.steps, "leave-depth")
}

func (h *transitionActionHost) ExposeAfterStatement(ref ids.ObjectRef, event stored.TriggerEvent) error {
	h.depth(0)
	h.actor(h.caller)
	if h.scope.ForeignKeyActionAuth != nil {
		h.t.Fatal("exposure borrowed internal RI actor")
	}
	h.steps = append(h.steps, "expose")
	if err := h.FinishHost.ExposeAfterStatement(ref, event); err != nil {
		return err
	}
	h.depth(0)
	h.actor(h.caller)
	for _, frame := range core.ScopeAfterTestFrames(h.scope) {
		if !frame.Segments[0].Frozen || frame.Skipped != 1 {
			h.t.Fatal("actual action failed to expose and consume transition bodies", frame)
		}
	}
	return nil
}

func TestTriggerTransitionRIExposureBoundary(t *testing.T) {
	e := engine.New()
	session := enginetest.StartSession(t, e, nil)
	for _, query := range []string{
		"CREATE ROLE tt_owner", "CREATE ROLE tt_actor", "GRANT USAGE ON SCHEMA public TO tt_owner,tt_actor", "GRANT CREATE ON SCHEMA public TO tt_owner",
		"CREATE TABLE p(id integer PRIMARY KEY)", "GRANT REFERENCES ON p TO tt_owner", "SET ROLE tt_owner",
		"CREATE TABLE c(id integer,pid integer REFERENCES p ON DELETE CASCADE)", "RESET ROLE",
		"CREATE FUNCTION tt_qualify() RETURNS boolean LANGUAGE plpgsql AS $$BEGIN IF pg_trigger_depth()<>1 OR current_user::text<>'tt_owner' THEN PERFORM 1/0; END IF; RETURN true; END$$",
		"CREATE FUNCTION tt_body() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF pg_trigger_depth()<>1 OR current_user::text<>'tt_owner' THEN PERFORM 1/0; END IF; PERFORM count(*) FROM x; RETURN NULL; END$$",
		"CREATE TRIGGER r AFTER DELETE ON c REFERENCING OLD TABLE x FOR EACH ROW EXECUTE FUNCTION tt_body()",
		"CREATE TRIGGER s AFTER DELETE ON c REFERENCING OLD TABLE x FOR EACH STATEMENT WHEN(tt_qualify()) EXECUTE FUNCTION tt_body()",
		"INSERT INTO p VALUES(1)", "INSERT INTO c VALUES(11,1),(12,1)", "GRANT DELETE ON p TO tt_actor", "SET ROLE tt_actor",
	} {
		enginetest.SessionSQL(t, session, query)
	}
	scope := foreignActionUnitScope(t, e, session, "DELETE FROM p")
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	host := &transitionActionHost{
		FinishHost: scope.WriteHost(), t: t, scope: scope, integer: integer,
		caller: e.Roles().LookupRef("tt_actor"), owner: e.Roles().LookupRef("tt_owner"),
	}
	host.actor(host.caller)
	if err := dml.SettleForeignKeyActions(scope.ActivateRuntime(scope.Op.Context()), host); err != nil {
		t.Fatal(err)
	}
	want := []string{"borrow-actor", "qualify", "restore-actor", "leave-depth", "expose"}
	if !reflect.DeepEqual(host.steps, want) {
		t.Fatal("actual RI action did not qualify/unwind/expose in order", host.steps)
	}
	host.actor(host.caller)
	host.depth(0)
	if scope.ForeignKeyActionAuth != nil {
		t.Fatal("exposure retained borrowed RI authority")
	}
	before := core.ScopeAfterTestFrames(scope)
	if err := core.ScopeDrainAfterTest(scope); err != nil {
		t.Fatal(err)
	}
	for id, frame := range core.ScopeAfterTestFrames(scope) {
		if frame.Skipped != before[id].Skipped || frame.RowCursor != frame.Rows || frame.StatementCursor != frame.Statements {
			t.Fatal("final drain lost or replayed an exposed event", frame)
		}
	}
	host.actor(host.caller)
	host.depth(0)
}

// RI exposure consumes ROW frame memberships without advancing the shared query
// cursor. Only the transferred vector or live invocation still protects them.
func TestTriggerTransitionConstraintPendingOwnership(t *testing.T) {
	e := engine.New()
	session := enginetest.StartSession(t, e, nil)
	for _, query := range []string{
		"CREATE TABLE p(id integer PRIMARY KEY)",
		"CREATE TABLE c(id integer,pid integer REFERENCES p ON DELETE CASCADE)",
		"CREATE TABLE tt_exposed_images(id integer)",
		"CREATE FUNCTION tt_constraint_body() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$",
		"CREATE FUNCTION tt_exposure_body() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO tt_exposed_images SELECT id FROM x; RETURN NULL; END$$",
		"CREATE CONSTRAINT TRIGGER a AFTER DELETE ON c DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION tt_constraint_body()",
		"CREATE TRIGGER m AFTER DELETE ON c REFERENCING OLD TABLE x FOR EACH ROW EXECUTE FUNCTION tt_exposure_body()",
		"INSERT INTO p VALUES(1)",
		"INSERT INTO c VALUES(11,1)",
	} {
		enginetest.SessionSQL(t, session, query)
	}
	child := enginetest.CatalogRef(t, e, e.CatalogRead(), "c")
	images := enginetest.CatalogRef(t, e, e.CatalogRead(), "tt_exposed_images")
	scope := foreignActionUnitScope(t, e, session, "DELETE FROM p")
	if err := dml.SettleForeignKeyActions(scope.ActivateRuntime(scope.Op.Context()), scope.WriteHost()); err != nil {
		t.Fatal(err)
	}
	command, _ := core.ScopeEffectTestIDs(scope)
	frame := core.ScopeAfterTestFrames(scope)[command]
	modes := core.ScopeIndexesSlot(scope).ConstraintModes
	if frame.Rows != 2 || frame.RowCursor != 0 || len(frame.Segments) != 1 || !frame.Segments[0].Frozen || len(scope.Stage.Rows[images.Address]) != 1 || len(modes.Events) != 1 || modes.Events[0].UserTrigger == nil || !scope.HasPendingConstraintEvents(child.Address) {
		t.Fatal("exposure did not transfer exactly one pending membership", frame, modes)
	}
	payload := modes.Events[0].UserTrigger
	mark, err := scope.BeginPLException()
	if err != nil {
		t.Fatal(err)
	}
	// Use the production COW claim without the subsequent command-completion
	// drain: the exposed query cursor must remain suspended at its opening row.
	claimed := core.ScopeIndexesSlot(scope).ClaimConstraintEvent(0)
	if claimed.UserTrigger != payload || len(core.ScopeIndexesSlot(scope).ConstraintModes.Events) != 0 || scope.HasPendingConstraintEvents(child.Address) {
		t.Fatal("claimed exposed frame membership remained pending")
	}
	if err := scope.EndPLException(mark, true, nil); err != nil {
		t.Fatal(err)
	}
	restored := core.ScopeIndexesSlot(scope).ConstraintModes
	if len(restored.Events) != 1 || restored.Events[0].UserTrigger != payload || !scope.HasPendingConstraintEvents(child.Address) {
		t.Fatal("checkpoint failed to restore the transferred pending event")
	}
	if err := core.ScopeDrainAfterTest(scope); err != nil {
		t.Fatal(err)
	}
	frame = core.ScopeAfterTestFrames(scope)[command]
	if frame.RowCursor != 2 || len(scope.Stage.Rows[images.Address]) != 1 || len(core.ScopeIndexesSlot(scope).ConstraintModes.Events) != 1 {
		t.Fatal("final query drain replayed an exposed membership", frame)
	}
	if err := core.ScopeCheckConstraintEvents(scope, true, nil); err != nil {
		t.Fatal(err)
	}
	if scope.HasPendingConstraintEvents(child.Address) || len(core.ScopeActiveConstraintTriggersTest(scope)) != 0 {
		t.Fatal("final consumption retained pending or active authority")
	}
}
