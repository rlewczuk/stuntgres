package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// PreparedEnvironment is captured coherently under the engine mutex. It contains
// identity and effective validity stamps, never retained authority or data roots.
type PreparedEnvironment struct {
	Domain      *ids.Domain
	Epoch       ids.CatalogEpoch
	Session     ids.SessionToken
	Private     session.OverlayIdentity
	Path        sequence.Environment
	Namespace   uint64
	Discard     uint64
	RoleStamp   access.Stamp
	Principal   authorization.PrincipalRef
	RowSecurity bool
	Sequences   *sequence.SessionMemory
}

func DefinitionStamp(d catalog.Descriptor, env PreparedEnvironment) ids.DefinitionRevision {
	if domain, ok := d.(*catalog.Type); ok && domain.UsesDomainPlanStamp() {
		return domain.EffectiveDomainPlanStamp()
	}
	return sequence.DefinitionStamp(d, env.Sequences)
}

// Only immutable analysis identities and definition stamps survive a statement.
// Engine.mu and physical-Session admission own this cell; no data or grants do.
type Analysis struct {
	Domain            *ids.Domain
	Epoch             ids.CatalogEpoch
	Session           ids.SessionToken
	Private           session.OverlayIdentity
	Path              sequence.Environment
	Namespace         uint64
	Target            ids.ObjectRef
	Targets           map[parser.Statement]ids.ObjectRef
	Sources           map[*parser.TableReference]analyze.PreparedSource
	Dependencies      []catalog.ExpressionDependency
	Types             map[ids.ObjectAddress]*catalog.Type
	FoldTypes         map[ids.ObjectAddress]*sqltype.Descriptor // Executable codec identity, separate from analysis revisions.
	FoldCallables     map[ids.ObjectAddress]*catalog.Procedure
	FoldRelations     map[ids.ObjectAddress]*catalog.Relation // Exact accepted relation predecessors.
	FoldRoleSensitive bool                                    // Represented RLS relations, not a global role Epoch.
	Casts             map[catalog.CastPair]*catalog.Cast
	NeedsReanalysis   bool // A granted definition evolved after this attempt resolved names.
}

func (a *Analysis) environmentMatches(env PreparedEnvironment) bool {
	return a != nil &&
		a.Domain == env.Domain &&
		a.Epoch == env.Epoch &&
		a.Session == env.Session &&
		a.Private == env.Private &&
		a.Namespace == env.Namespace &&
		sequence.SameEnvironment(a.Path, env.Path)
}

func (a *Analysis) environmentValid(env PreparedEnvironment) bool {
	return a.environmentMatches(env) && !a.NeedsReanalysis
}

type analysisValidityMode uint8

const (
	analysisValidityReuse analysisValidityMode = iota
	analysisValidityInstalledScalarAuthorityRebind
)

func (a *Analysis) Valid(read catalog.Read, env PreparedEnvironment) bool {
	return a.definitionsValid(read, env, analysisValidityReuse)
}

// The rebind mode validates nominal installed-scalar occurrences only, never
// reuse. Owner/ACL changes still require fresh analysis and authority checks.
func (analysis *Analysis) definitionsValid(read catalog.Read, env PreparedEnvironment, mode analysisValidityMode) bool {
	if !analysis.environmentValid(env) {
		return false
	}
	installedScalarAuthorityRebind := mode == analysisValidityInstalledScalarAuthorityRebind
	for pair, observed := range analysis.Casts {
		current, _ := read.Cast(pair.Source, pair.Target)
		if current != observed {
			return false
		}
	}
	for _, dep := range analysis.Dependencies {
		d := read.Get(dep.Ref.Address)
		if d == nil || dep.Ref.Domain() != env.Domain || dep.Ref.Epoch != read.Epoch() {
			return false
		}
		if DefinitionStamp(d, env) != dep.Revision {
			if dep.Purpose == catalog.AggregateSupportDependency {
				return false
			}
			current, ok := d.(*catalog.Type)
			if !ok {
				return false
			}
			if installedScalarAuthorityRebind && preparedLtreeArrayShape(current.SQLType) {
				old := analysis.Types[dep.Ref.Address]
				if old == nil {
					return false
				}
				if _, _, ok := analysis.currentLtreeArray(read, old.SQLType); !ok {
					return false
				}
				continue
			}
			if installedScalarAuthorityRebind &&
				!current.SQLType.IsHstore() &&
				!current.SQLType.IsLquery() &&
				(!current.SQLType.IsLtree() && !current.SQLType.IsLtxtquery() && !current.SQLType.IsLtreeGiST()) &&
				!current.SQLType.IsEan13() &&
				!current.SQLType.IsIsbn() &&
				!current.SQLType.IsIsbn13() &&
				!current.SQLType.IsIsmn() &&
				!current.SQLType.IsIsmn13() &&
				!current.SQLType.IsIssn() &&
				!current.SQLType.IsIssn13() &&
				!current.SQLType.IsUpc() &&
				!current.SQLType.IsVector() &&
				!current.SQLType.IsHalfvec() &&
				!current.SQLType.IsSparsevec() {
				return false
			}
			old := analysis.Types[dep.Ref.Address]
			if catalog.SamePreparedTypeDefinition(old, current) {
				continue
			}
			if !installedScalarAuthorityRebind || !samePreparedInstalledScalar(read, old, current) {
				return false
			}
		}
	}
	return true
}

// A separate projection preserves the complete analysis manifest. Incidental
// operand definition revisions still force analysis, but are not executable
// dependencies. An executable purpose at the same address always wins.
func (a *Analysis) FoldsValid(read catalog.Read, env PreparedEnvironment) bool {
	return a.foldsValid(read, env, false)
}

// acceptedFoldsValid admits authenticated scalar relation transitions without
// changing any accepted dependency, provider, expression or typed value.
func (a *Analysis) acceptedFoldsValid(read catalog.Read, env PreparedEnvironment) bool {
	return a.foldsValid(read, env, true)
}

func (a *Analysis) foldsValid(read catalog.Read, env PreparedEnvironment, accepted bool) bool {
	if !a.environmentValid(env) {
		return false
	}
	for pair, observed := range a.Casts {
		current, _ := read.Cast(pair.Source, pair.Target)
		if current != observed {
			return false
		}
	}
	for _, dep := range a.Dependencies {
		d := read.Get(dep.Ref.Address)
		if d == nil || dep.Ref.Domain() != env.Domain || dep.Ref.Epoch != read.Epoch() {
			return false
		}
		if dep.Purpose == catalog.OperandDependency {
			continue
		}
		if DefinitionStamp(d, env) == dep.Revision {
			continue
		}
		if accepted && dep.Purpose == catalog.DefinitionDependency {
			if relation, ok := d.(*catalog.Relation); ok {
				original := a.FoldRelations[dep.Ref.Address]
				if original != nil && original.Revision() == dep.Revision && stored.ScalarRelationSuccessor(read, original, relation) {
					continue
				}
			}
		}
		if dep.Purpose == catalog.AggregateSupportDependency {
			return false
		}
		if current, ok := d.(*catalog.Procedure); ok && routine.SameRoutineDeclaration(current, a.FoldCallables[dep.Ref.Address]) {
			continue
		}
		if current, ok := d.(*catalog.Type); ok {
			// A presentation/ACL revision of an unchanged immutable codec is
			// still an analysis dependency, not a changed executable provider.
			// Domain semantic stamps remain independent even with the same codec.
			if !current.UsesDomainPlanStamp() && a.FoldTypes[dep.Ref.Address] == current.SQLType {
				continue
			}
			if catalog.SamePreparedTypeDefinition(a.Types[dep.Ref.Address], current) {
				continue
			}
		}
		return false
	}
	return true
}
