package session

import (
	"maps"
	"strings"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/settings"
)

// Marks retain immutable logical roots and held lock contributions, not
// generator counters or snapshots. The outer block keeps the same ticket.
type SavepointMark struct {
	Name         string
	Internal     bool   // unnamed procedural boundary, never SQL name lookup
	Serial       uint64 // the owner's savepointSerial at capture; names foreign savepoints
	Assigned     bool   // A current-child assignment since this actual subtransaction began.
	LargeObjects uint64 // Opening ordinal; cursor motion and explicit closes never roll back.
	FullXID      uint64 // Lazy canonical identity of this child generation.
	TransactionEffects
	StatsLevel int // actual child nesting, including internal exception marks
	// Internal exception marks also retain the enclosing statement's COW
	// journal; it is not the transaction journal restored by RollbackToLocked.
	StatementCatalog *Journal
	Settings         SettingsMark
	Invocation       *InvocationMark // Internal local environment, nil for ordinary savepoints.
	TransactionModes
	Locks     lock.Checkpoint
	Cursors   uint64
	Exclusion ExclusionMarkSlot // nil when zero; see index.ExclusionMarkSlotOf
	Identity  authorization.RoleState
	Sepgsql   SepgsqlMark
}

type SettingsMark struct {
	Values             map[string]string
	Typed              map[string]settings.Value
	Actions            map[string]settingAction
	RoleAction         roleSettingAction
	CurrentRole        roleSetting
	NestLevel          int
	TempTablespaces    *TempTablespaceAssignment
	clientPlaceholders *clientPlaceholderDefaults
	modules            [contribModuleCount]moduleMark
	autoExplain        moduleAutoExplainMark
	pgcrypto           modulePgcryptoMark
}

// moduleMark is a savepoint's image of one loadable module: its physical
// owner, whether the image was promoted and, while it was not, the module's
// reset defaults and placeholders at capture.
type moduleMark struct {
	owner        *SettingsStore
	promoted     bool
	defaults     map[string]string // Immutable bounded pre-load reset capture.
	placeholders map[string]bool
}

func (m SettingsMark) Clone() SettingsMark {
	m = m.promotePgTrgm()
	m = m.cloneAutoExplainMark()
	return m.promotePgcrypto(nil, nil)
}

func (m SettingsMark) cloneRaw() SettingsMark {
	m.Values, m.Typed, m.Actions = maps.Clone(m.Values), maps.Clone(m.Typed), maps.Clone(m.Actions)
	return m
}

func (s *SettingsStore) Savepoint() SettingsMark {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	m := SettingsMark{Values: s.Values, Typed: s.Typed, Actions: s.Actions, RoleAction: s.RoleAction, NestLevel: s.NestLevel}
	m.clientPlaceholders = s.clientPlaceholders
	m.TempTablespaces = s.TempTablespaces
	for id := range contribModules {
		spec := contribModules[id]
		m.modules[id] = s.captureModuleMark(contribModule(id), spec)
		if spec.captureMark != nil {
			spec.captureMark(s, &m)
		}
	}
	if s.Session != nil {
		s.Session.Mu.Lock()
		if s.Session.Authorization != nil {
			m.CurrentRole = captureRole(s.Session.Authorization.State)
		}
		s.Session.Mu.Unlock()
	}
	return m.Clone()
}

// captureModuleMark is the savepoint image of one loadable module: while the
// module is not promoted in s, it also keeps s's reset defaults of spec's
// definitions and s's placeholders under spec's prefix.
func (s *SettingsStore) captureModuleMark(id contribModule, spec contribModuleSpec) moduleMark {
	m := moduleMark{owner: s.moduleAuthority(id), promoted: s.modules[id].promoted}
	if m.promoted || len(spec.definitions) == 0 {
		return m
	}
	for _, d := range spec.definitions {
		if text, exists := s.Defaults[d.Name]; exists {
			if m.defaults == nil {
				m.defaults = make(map[string]string)
			}
			m.defaults[d.Name] = text
		}
	}
	for name := range s.Placeholders {
		if strings.HasPrefix(name, spec.prefix) {
			if m.placeholders == nil {
				m.placeholders = make(map[string]bool)
			}
			m.placeholders[name] = true
		}
	}
	return m
}

// RestoreSavepointLocked installs candidate, which is already independent of
// the retained mark, and identity with candidate's current role. Settings.Mu
// and Session.Mu are held; no callbacks or allocation are allowed between
// final preflight and effect installation.
func (s *SettingsStore) RestoreSavepointLocked(candidate SettingsMark, identity authorization.RoleState) {
	beforeRole := s.TypedValue("session_replication_role").Text
	beforeStats := s.Value("stats_fetch_consistency")
	s.Values, s.Typed, s.Actions = candidate.Values, candidate.Typed, candidate.Actions
	for id := range contribModules {
		if fn := contribModules[id].restoreMark; fn != nil {
			fn(s, candidate)
		}
	}
	s.restoreTempTablespaces(candidate.TempTablespaces)
	s.RoleAction = candidate.RoleAction
	s.NestLevel = candidate.NestLevel
	s.RuleRoleChanged(beforeRole)
	s.StatsChanged(beforeStats)
	if s.Session != nil {
		candidate.CurrentRole.restore(&identity)
		s.RestoreIdentityLocked(identity)
		s.Session.PublishTimeoutSettingsLocked(s, false, time.Now())
	}
}

// CaptureSavepoint completes mark, whose name and root values (settings,
// identity, lock checkpoint, cursor ordinal and exclusion slot) the root
// already set, with the owner's private state, and advances the serial.
func (t *TransactionOwner) CaptureSavepoint(mark SavepointMark) SavepointMark {
	t.SavepointSerial++
	if t.Session.Sepgsql != nil {
		mark.Sepgsql = t.Session.Sepgsql.Mark()
	}
	mark.Serial = t.SavepointSerial
	mark.TransactionEffects = t.TransactionEffects.savepointCopy()
	mark.StatsLevel = len(t.Savepoints) + 1
	mark.TransactionModes = t.TransactionModes
	return mark
}

// savepointCopy returns e as a savepoint mark keeps it. The deletions and the
// journal are shared; the row-version map and the statistics are copied, and
// every slice is capped at its length.
func (e TransactionEffects) savepointCopy() TransactionEffects {
	writes := maps.Clone(e.Writes)
	for a, rows := range e.Writes {
		// A later append after rollback must not overwrite a discarded suffix
		// still retained by a result opened before rollback.
		writes[a] = rows[:len(rows):len(rows)]
	}
	e.Writes = writes
	e.Stats = e.Stats.Clone()
	e.NotificationActions = e.NotificationActions[:len(e.NotificationActions):len(e.NotificationActions)]
	e.NotificationEvents = e.NotificationEvents[:len(e.NotificationEvents):len(e.NotificationEvents)]
	e.LogicalChanges = e.LogicalChanges[:len(e.LogicalChanges):len(e.LogicalChanges)]
	return e
}

// FindSavepoint returns the position of the innermost SQL savepoint named
// name, or -1. Internal procedural marks never match.
func (t *TransactionOwner) FindSavepoint(name string) int {
	for i := len(t.Savepoints) - 1; i >= 0; i-- {
		if !t.Savepoints[i].Internal && t.Savepoints[i].Name == name {
			return i
		}
	}
	return -1
}

// RollbackToLocked restores the owner's private state, settings and
// characteristics from mark, with settings as the independent settings
// candidate. Settings.Mu and Session.Mu are held; the root restores cursors,
// portals, exclusions and SSI around it.
func (t *TransactionOwner) RollbackToLocked(mark SavepointMark, settings SettingsMark) {
	t.TransactionEffects = mark.TransactionEffects
	t.Stats = mark.Stats.Clone() // the mark keeps its own statistics for a later rollback
	if t.Session.Sepgsql != nil {
		t.Session.Sepgsql.Restore(mark.Sepgsql)
	}
	if mark.Invocation != nil {
		mark.Invocation.Restore()
		return
	}
	store := t.Session.Settings
	store.RestoreSavepointLocked(settings, mark.Identity)
	t.TransactionModes = mark.TransactionModes
	store.TransactionModeProjection = TransactionModeProjection{
		CurrentIsolation:  IsolationText(t.Isolation),
		CurrentReadOnly:   t.ReadOnly,
		CurrentDeferrable: t.Deferrable,
	}
}

func (t *TransactionOwner) TruncateSavepoints(n int) {
	clear(t.Savepoints[n:])
	t.Savepoints = t.Savepoints[:n]
}
