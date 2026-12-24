package core

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func SetScopeExportRootDemand(s *StatementScope, demand bool)        { s.snap.exportRootDemand = demand }
func ScopeExportRootDemand(s *StatementScope) bool                   { return s.snap.exportRootDemand }
func ScopeInstallExportDemand(s *StatementScope, b *analyze.Binding) { s.installExportDemand(b) }
func ScopeInstallExportDemandFor(s *StatementScope, b *analyze.Binding, statement parser.Statement) {
	s.installExportDemandFor(b, statement)
}
func ScopeExportSnapshot(s *StatementScope) (string, error) {
	return (*functionHost)(s).ExportSnapshot()
}
func ScopeImportSnapshot(s *StatementScope, token string) error {
	s.Owner.Mu.Lock()
	defer s.Owner.Mu.Unlock()
	return s.importSnapshot(token)
}
func ScopeExportCapture(s *StatementScope) (map[ids.ObjectAddress]visibility.Root, *catalog.State, *sqltype.Snapshot, ids.CommitSeq) {
	if s.snap.exportCapture == nil {
		return nil, nil, nil, 0
	}
	c := s.snap.exportCapture
	return c.roots, c.catalog, c.snapshot, c.frontier
}
func EngineExportCapture(e *Engine, token string) (map[ids.ObjectAddress]visibility.Root, *sqltype.Snapshot, ids.CommitSeq) {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	c := e.Cluster.exported.byName[token]
	if c == nil {
		return nil, nil, 0
	}
	return c.roots, c.snapshot, c.frontier
}
func EngineExportCount(e *Engine) int {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return len(e.Cluster.exported.byName)
}
func EngineExpireSnapshots(e *Engine, ref ids.TxRef) {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	e.expireSnapshotsLocked(ref)
}

// CaptureAndCopyCatalogInput captures the catalog inputs of s's user and copies
// them as a referential action does.
func CaptureAndCopyCatalogInput(s *StatementScope) (captured, copied sqltype.InputEnvironment, err error) {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := s.RoutineAuthorizationLocked()
	if err == nil {
		err = e.captureCatalogInputLocked(auth, s.Op, &captured)
	}
	copyCatalogInput(&copied, captured)
	return captured, copied, err
}
