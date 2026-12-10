package session

import "maps"

// InvocationMark belongs only to an internal procedural savepoint. Ordinary
// transaction marks never carry one or redirect their session restoration.
type InvocationMark struct {
	frame     *RestrictedInvocation
	operation *Operation
	image     *SettingsStore
	prepared  *SettingsStore
	safePath  bool
}

func cloneInvocationSettings(source *SettingsStore) *SettingsStore {
	source.Mu.Lock()
	defer source.Mu.Unlock()
	source.syncPgcryptoLocked(nil)
	image := cloneInvocationSettingsLocked(source)
	for id := contribModule(0); id < contribModuleCount; id++ {
		if contribModules[id].trackParent {
			image.modules[id].parent = source
		}
	}
	return image
}

// Caller holds source.Mu. Activation uses this before publishing loaded, so
// cloning a retained exception image cannot silently consume its diagnostics.
// Preserve its ancestry; only a new active invocation adds source as a parent.
func cloneInvocationSettingsLocked(source *SettingsStore) *SettingsStore {
	image := &SettingsStore{
		Session: source.Session, Invocation: true,
		physical:           source.physicalStore(),
		autoExplainSetters: maps.Clone(source.autoExplainSetters),
		pgcryptoSetter:     source.pgcryptoSetter,
		pgcryptoAssignment: source.pgcryptoAssignment,
		clientPlaceholders: source.clientPlaceholders,
		startup:            source.startup,
		TempTablespaces:    cloneTempTablespaceAssignment(source.TempTablespaces, source.Value("temp_tablespaces")),
		RoleAction:         source.RoleAction, NestLevel: source.NestLevel,
		TransactionModeProjection: source.TransactionModeProjection,
	}
	for id := contribModule(0); id < contribModuleCount; id++ {
		image.modules[id].owner = source.moduleAuthority(id)
		image.modules[id].promoted = source.modules[id].promoted
		if contribModules[id].trackParent {
			image.modules[id].parent = source.modules[id].parent
		}
	}
	if !source.modules[modulePgTrgm].promoted && source.moduleLoaded(modulePgTrgm) {
		candidate, _ := preparePgTrgmSettings(source, false)
		image.installPgTrgm(candidate)
	} else {
		image.Defaults, image.DefaultTyped = maps.Clone(source.Defaults), maps.Clone(source.DefaultTyped)
		image.Values, image.Typed = maps.Clone(source.Values), maps.Clone(source.Typed)
		image.Placeholders, image.Actions = maps.Clone(source.Placeholders), maps.Clone(source.Actions)
		image.ProviderDefaults, image.DefaultSources = maps.Clone(source.ProviderDefaults), maps.Clone(source.DefaultSources)
	}
	image.reconcileAutoExplainLocked()
	return image
}
func (op *Operation) CaptureInvocation() *InvocationMark {
	if op.Restricted == nil {
		return nil
	}
	source := op.EffectiveSettings()
	image := cloneInvocationSettings(source)
	for id := contribModule(0); id < contribModuleCount; id++ {
		if contribModules[id].trackParent {
			image.modules[id].parent = source.modules[id].parent
		}
	}
	return &InvocationMark{frame: op.Restricted, operation: op, image: image, safePath: op.Restricted.SafePath}
}

// PrepareRestore reconciles a retained exception image into an independent
// typed candidate before the final callback-free publication window.
func (m *InvocationMark) PrepareRestore() {
	m.prepared = cloneInvocationSettings(m.image)
	for id := contribModule(0); id < contribModuleCount; id++ {
		if contribModules[id].trackParent {
			m.prepared.modules[id].parent = m.image.modules[id].parent
		}
	}
}
func (m *InvocationMark) Restore() {
	// One unnamed exception checkpoint is consumed once. Its complete image is
	// independent of its frame, including recognition and setting action state.
	if m.prepared != nil {
		m.image = m.prepared
		m.prepared = nil
	}
	beforeRole := m.operation.EffectiveSettings().TypedValue("session_replication_role").Text
	beforeStats := m.operation.EffectiveSettings().Value("stats_fetch_consistency")
	m.frame.settings, m.frame.SafePath = m.image, m.safePath
	m.image.RuleRoleChanged(beforeRole)
	m.image.StatsChanged(beforeStats)
	m.operation.RefreshInvocationSettingsLocked(m.image)
}
