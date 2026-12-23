package core

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// EventCommand is lexical command scratch. The journal and row effects belong
// to StatementScope until Finish; nested SQL utilities borrow that same owner.
// Only actual non-internal deletion consumption sets Dropped.
type EventCommand struct {
	Tag           string
	Dropped       bool
	Records       []catalog.DroppedObject
	positions     map[ids.ObjectAddress]int
	Phase         string
	RewriteOID    ids.OID
	RewriteReason int32
	captureError  error
	CollectDDL    bool
	Commands      []sqltype.DDLCommand
	holdsEffects  bool
}

// cloneState returns an independent value copy for a PL/pgSQL exception checkpoint.
func (s *EventCommand) cloneState() EventCommand {
	if s == nil {
		return EventCommand{}
	}
	owned := *s
	owned.Records = slices.Clone(owned.Records)
	owned.Commands = slices.Clone(owned.Commands)
	owned.positions = maps.Clone(owned.positions)
	return owned
}

// BeginEventCommand enters a lexical utility boundary, retaining its journal
// until Finish. Pair a successful entry with FinishEventCommand.
func (s *StatementScope) BeginEventCommand(tag string) (*EventCommand, error) {
	previous := s.EventCommand
	e := s.Engine()
	e.Mu.Lock()
	matched, collectDDL, err := s.matchEventTriggersLocked(tag)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	if previous == nil && !matched && !collectDDL {
		return nil, nil
	}
	holds := matched || previous != nil && previous.holdsEffects
	if holds && s.Catalog == nil {
		s.Catalog = s.Owner.Catalog.Clone()
	}
	s.EventCommand = &EventCommand{Tag: tag, CollectDDL: collectDDL, holdsEffects: holds}
	if holds {
		s.Completed = false
	}
	if err := s.fireEventTrigger("ddl_command_start"); err != nil {
		s.EventCommand = previous
		return nil, err
	}
	return previous, nil
}

// matchEventTriggersLocked is the lock window of BeginEventCommand.
// Engine.Mu is held on entry and on every return.
func (s *StatementScope) matchEventTriggersLocked(tag string) (bool, bool, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return false, false, err
	}
	replica := auth.RuleReplica()
	matched, collectDDL := false, false
	for _, trigger := range auth.Catalog.EventTriggers() {
		if trigger.Event != "ddl_command_start" && trigger.FiringMode.Valid() && trigger.FiringMode.Fires(replica) {
			collectDDL = true
		}
		if trigger.Matches(trigger.Event, tag, replica) {
			matched = true
		}
	}
	return matched, collectDDL, nil
}

// FinishEventCommand completes eligible phases and restores the exact enclosing
// command. A primary failure suppresses later phases without publishing effects.
func (s *StatementScope) FinishEventCommand(previous *EventCommand, primary error) error {
	if s.EventCommand == nil {
		return primary
	}
	holds := s.EventCommand.holdsEffects
	defer func() {
		s.EventCommand = previous
		if holds {
			s.Completed = false
		}
	}()
	if primary != nil {
		return primary
	}
	if s.EventCommand.captureError != nil {
		return s.EventCommand.captureError
	}
	if s.EventCommand.Dropped {
		if err := s.fireEventTrigger("sql_drop"); err != nil {
			return err
		}
	}
	return s.fireEventTrigger("ddl_command_end")
}

// RecordDDLCommand appends a real successful base command; unlike dropped
// objects, repeated addresses are significant and must never be deduplicated.
func (s *StatementScope) RecordDDLCommand(tag string, address ids.ObjectAddress) {
	if s.EventCommand == nil || !s.EventCommand.CollectDDL {
		return
	}
	s.EventCommand.Commands = append(s.EventCommand.Commands, sqltype.DDLCommand{
		Tag: tag, ClassID: uint32(address.ClassID), ObjectID: uint32(address.ObjectID), SubID: address.SubID,
	})
}

// RecordDDLPrivileges retains PostgreSQL's address-less grant command form,
// once per base grant rather than once per ACL or target descriptor.
func (s *StatementScope) RecordDDLPrivileges(tag, kind string) {
	if s.EventCommand == nil || !s.EventCommand.CollectDDL {
		return
	}
	if kind == "" {
		kind = "table"
	}
	if kind == "foreign-data wrapper" {
		kind = "foreign data wrapper"
	}
	s.EventCommand.Commands = append(s.EventCommand.Commands, sqltype.DDLCommand{Tag: tag, SpecialKind: strings.ToUpper(kind)})
}

// RecordDroppedObjects admits successful deletion effects. Identity slices are
// immutable; repeated paths merge only the two independent provenance flags.
func (s *StatementScope) RecordDroppedObjects(records []catalog.DroppedObject) {
	command := s.EventCommand
	if command == nil {
		return
	}
	for _, record := range records {
		if !record.Found {
			continue
		}
		switch record.Address.ClassID {
		case ids.DatabaseClassID, ids.RoleClassID, ids.TablespaceClassID, ids.ParameterClassID, ids.EventTriggerClassID:
			continue
		}
		if command.positions == nil {
			command.positions = make(map[ids.ObjectAddress]int)
		}
		if slot, exists := command.positions[record.Address]; exists {
			command.Records[slot].Original = command.Records[slot].Original || record.Original
			command.Records[slot].Normal = command.Records[slot].Normal || record.Normal
			continue
		}
		command.positions[record.Address] = len(command.Records)
		command.Records = append(command.Records, record)
		command.Dropped = true
	}
}

// fireEventTrigger captures immutable function identities under Engine.mu and
// invokes outside all lifecycle/publication locks. Each phase recaptures state;
// prepared handles never retain a trigger list or an old function definition.
func (s *StatementScope) fireEventTrigger(event string) error {
	if s.EventCommand == nil {
		return nil
	}
	if err := s.Active(); err != nil {
		return err
	}
	e := s.Engine()
	e.Mu.Lock()
	list, err := s.listFiringEventTriggersLocked(event)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	command := s.EventCommand
	previousPhase := command.Phase
	command.Phase = event
	defer func() { command.Phase = previousPhase }()
	slices.SortFunc(list, func(a, b *catalog.EventTrigger) int { return strings.Compare(a.Name(), b.Name()) })
	for _, trigger := range list {
		if err := s.Op.Context().Err(); err != nil {
			return err
		}
		e.Mu.Lock()
		current, failure := s.RoutineAuthorizationLocked()
		var d *catalog.Procedure
		if failure == nil {
			if current.Ref(trigger.Function.Address) != trigger.Function {
				failure = ids.ErrCatalogReplaced
			} else {
				d, _ = current.Catalog.Get(trigger.Function.Address).(*catalog.Procedure)
				if d == nil || d.SQL == nil || d.SQL.Invocation != proc.EventTriggerInvocation {
					failure = fmt.Errorf("stuntgres: invalid installed event function")
				} else {
					_, failure = routine.ValidateRoutineDescriptor(current.Catalog, current.Roles, d)
				}
			}
		}
		if failure == nil && s.snap.current != nil && s.snap.exportCapture == nil && !s.Owner.Isolation.Stable() && exec.RoutineExportRootDemand(current.Catalog, d) {
			// A later phase may select a changed/enabled opaque closure.
			// Its old utility pair cannot acquire current roots retroactively.
			failure = ids.ErrCatalogReplaced
		}
		if failure == nil {
			d, failure = e.PreparePLRoutineLocked(s.Op, current, d)
		}
		e.Mu.Unlock()
		if failure != nil {
			return failure
		}
		frame, failure := proc.NewPLEventTriggerFrame(d.SQL, event, s.EventCommand.Tag)
		if failure != nil {
			return failure
		}
		if failure = s.invocation.enter(); failure != nil {
			frame.Close()
			return failure
		}
		failure = s.invokePLEventTrigger(d, frame, current.Catalog)
		s.invocation.leave()
		frame.Close()
		if failure != nil {
			return failure
		}
	}
	return s.Op.Context().Err()
}

// listFiringEventTriggersLocked is the lock window of fireEventTrigger.
// Engine.Mu is held on entry and on every return.
func (s *StatementScope) listFiringEventTriggersLocked(event string) ([]*catalog.EventTrigger, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return nil, err
	}
	currentSettings := s.Op.EffectiveSettings()
	currentSettings.Mu.Lock()
	enabled := currentSettings.TypedValue("event_triggers").Boolean
	currentSettings.Mu.Unlock()
	var list []*catalog.EventTrigger
	if enabled {
		replica := auth.RuleReplica()
		for _, d := range auth.Catalog.EventTriggers() {
			if d.Matches(event, s.EventCommand.Tag, replica) {
				list = append(list, d)
			}
		}
	}
	return list, nil
}

func (s *StatementScope) invokePLEventTrigger(d *catalog.Procedure, frame *proc.PLFrame, read catalog.Read) (err error) {
	restoreRelations := s.installNamedRelations(nil)
	defer restoreRelations()
	previousAtomic := s.invocation.atomic
	s.invocation.atomic = true
	defer func() { s.invocation.atomic = previousAtomic }()
	leaveEnvironment, err := s.enterRoutineEnvironment(d)
	if err != nil {
		return err
	}
	defer func() { err = leaveEnvironment(err) }()
	leavePolicy := s.activateRoutineCommandPolicy(d, false)
	defer leavePolicy()
	identity, err := s.plDiagnosticIdentityFor(d, read)
	if err != nil {
		return err
	}
	defer s.pushPLDiagnostic(identity)()
	if err := s.refreshPLPresentation(); err != nil {
		return err
	}
	return s.newPLRun(d, frame, read).EventTrigger()
}

// The only utilities that select an early active pair here are DO, CTAS, REFRESH
// and CREATE TABLE PARTITION OF. The last three can execute start/end DDL event phases,
// not sql_drop/table_rewrite. Use the existing event index/matcher; never
// authorize, compile, create a frame or execute a body during classification.
func (s *StatementScope) installUtilityEventExportDemandLocked(statement parser.Statement) {
	if s.snap.exportRootDemand {
		return
	}
	switch command := statement.(type) {
	case *parser.Do:
		// An opaque body: any command or event trigger in it can borrow the pair.
		s.snap.exportRootDemand = true
		return
	case *parser.CreateQueryTable, *parser.RefreshMaterializedView:
	case *parser.CreateTable:
		if command.PartitionOf == nil {
			return
		}
	default:
		return
	}
	tag, eligible := session.StatementTraits(statement).EventCommand()
	if !eligible {
		return
	}
	s.NoteUtilityEventDemandLocked(tag, true, false, false)
}

// Callers supply actual phase capabilities of their cooked utility program.
// This is metadata demand, not a replacement for canonical phase selection.
func (s *StatementScope) NoteUtilityEventDemandLocked(tag string, start, drop, rewrite bool) {
	if s.snap.exportRootDemand {
		return
	}
	settings := s.Op.EffectiveSettings()
	settings.Mu.Lock()
	enabled := settings.TypedValue("event_triggers").Boolean
	settings.Mu.Unlock()
	if !enabled {
		return
	}
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return
	} // Original event admission owns diagnostics.
	replica := auth.RuleReplica()
	for _, trigger := range auth.Catalog.EventTriggers() {
		if trigger.Event != "ddl_command_end" &&
			!(start && trigger.Event == "ddl_command_start") &&
			!(drop && trigger.Event == "sql_drop") &&
			!(rewrite && trigger.Event == "table_rewrite") {
			continue
		}
		if !trigger.Matches(trigger.Event, tag, replica) {
			continue
		}
		if routine, ok := auth.Catalog.Procedure(trigger.Function.Address); ok && exec.RoutineExportRootDemand(auth.Catalog, routine) {
			s.snap.exportRootDemand = true
			return
		}
	}
}
