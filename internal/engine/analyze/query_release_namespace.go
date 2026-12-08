package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// QueryVar belongs to an analyzed namespace, independently of executable frame
// and slot coordinates. Copies made while rebasing a namespace retain it.
type QueryVar struct {
	VarNo, AttNo       int
	VarNoSyn, AttNoSyn int
	ReturningType      int
	NullingRels        []uint32
}

type queryReleaseRTE struct {
	kind                        sqltype.NodeTreeKind
	ref                         ids.ObjectRef
	relation                    *catalog.Relation
	alias, name                 string
	sample                      *sqltype.NodeTreePayload
	columns                     []string
	aliasColumns                []string
	inh, lateral, inFrom        bool
	composite                   bool
	table                       *parser.TableReference
	cte                         *plan.CTEDefinition
	join                        *queryReleaseJoin
	lockMode                    int64
	permission                  uint64
	selected, inserted, updated []uint32
	subquery                    *sqltype.NodeTreePayload
	values                      *sqltype.NodeTreePayload
	coltypes                    []*sqltype.Descriptor
	colcollations               []uint32
	coltypmods                  []int32
	joinType                    int64
	joinMerged                  int64
	joinVars                    *sqltype.NodeTreePayload
	joinLeft, joinRight         []int32
	joinUsingAlias              *sqltype.NodeTreePayload
	functions                   *sqltype.NodeTreePayload
	ordinality                  bool
	tablefunc                   *sqltype.NodeTreePayload
	cteName                     string
	cteLevel                    uint64
	selfReference               bool
	groupExprs                  *sqltype.NodeTreePayload
}

type queryReleaseState struct {
	ruleOwner bool
	fromItems map[parser.FromItem][]*sqltype.NodeTreePayload
	pending   map[*plan.Query]pendingReleaseSelect
	sets      map[*plan.Query]*queryReleaseSet
	// enclosing is the query whose FROM holds this VALUES query: one further
	// query level without a lexical scope of its own.
	enclosing                *queryReleaseState
	mutationTarget, excluded int
	mergeTarget              bool
	insertSource             int
	insertExpressions        []*sqltype.NodeTreePayload
	insertTargets            *sqltype.NodeTreePayload
	insertFrom               []*sqltype.NodeTreePayload
	returningAliases         [2]string
	mutationCTE              bool
	mutationDefinitions      []*plan.CTEDefinition
	cteSelfs                 map[*plan.CTEDefinition]int
	ruleWholeRowDepth        int
	groupItems               []AnalyzedGroupItem
	windowSpecs              []*parser.WindowSpec
	windowCalls              []*parser.WindowSpec
	hasSubLinks              bool
	indexes                  map[parser.FromItem]int
	valuesQueries            map[*parser.ValuesQuery]*sqltype.NodeTreePayload
	rtable                   []*queryReleaseRTE
	failure                  error
	// unpublishable is reported only if analysis accepts the query after all.
	unpublishable error
	where         *sqltype.NodeTreePayload
}

// fail keeps the first capture error of the query.
func (s *queryReleaseState) fail(err error) {
	if s.failure == nil {
		s.failure = err
	}
}

func (b *Binder) releaseState() *queryReleaseState {
	if b.Query.Release == nil {
		b.Query.Release = b.newQueryReleaseState()
	}
	return b.Query.Release
}

func (b *Binder) capturesReleaseQuery() bool {
	return b.Params.NoParameters || b.Consumer.frozenDefinition
}

func (b *Binder) parentReleaseState() *queryReleaseState {
	if n := len(b.Query.Scopes); n != 0 {
		return b.Query.Scopes[n-1].release
	}
	return nil
}
func (s *queryReleaseState) appendRTE(rte *queryReleaseRTE, columns []QueryColumn) int {
	s.rtable = append(s.rtable, rte)
	index := len(s.rtable)
	for i := range columns {
		attnum := i + 1
		if rte.relation != nil {
			attnum = int(rte.relation.Attributes[i])
		}
		columns[i].ReleaseVar = QueryVar{VarNo: index, AttNo: attnum, VarNoSyn: index, AttNoSyn: attnum}
	}
	return index
}

func (s *queryReleaseState) enclosingLevels() uint64 {
	if s != nil && s.enclosing != nil {
		return 1
	}
	return 0
}

// releaseCTELevel counts the query levels between the current query and the
// one whose WITH owns a definition. Mutation frames are reused, so the owner is
// its retained state rather than a frame number.
func (b *Binder) releaseCTELevel(owner *queryReleaseState) uint64 {
	level := uint64(0)
	state := b.Query.Release
	for i := len(b.Query.Scopes) - 1; ; i-- {
		for s := state; s != nil; s = s.enclosing {
			if s == owner {
				return level
			}
			level++
		}
		if i < 0 {
			return level
		}
		state = b.Query.Scopes[i].release
	}
}

// QueryVarAt resolves lexical query depth by scope membership, never by native
// frame arithmetic. Frame is only the existing lexical-scope lookup key.
func (b *Binder) QueryVarAt(c QueryColumn, frame uint32) (QueryVar, uint64) {
	if frame == b.Query.FrameID() {
		return c.ReleaseVar, 0
	}
	level := 1 + b.Query.Release.enclosingLevels()
	for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
		scope := &b.Query.Scopes[i]
		if scope.frame == frame {
			return c.ReleaseVar, level
		}
		if scope.release != nil {
			level += 1 + scope.release.enclosingLevels()
		}
	}
	return c.ReleaseVar, level
}

// releaseColumnUse records one read and returns the relation RTE it reads.
func (b *Binder) releaseColumnUse(v QueryVar, frame uint32) *queryReleaseRTE {
	state := b.Query.Release
	if frame != b.Query.FrameID() {
		state = nil
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			if b.Query.Scopes[i].frame == frame {
				state = b.Query.Scopes[i].release
				break
			}
		}
	}
	if state == nil || v.VarNo < 1 || v.VarNo > len(state.rtable) {
		return nil
	}
	rte := state.rtable[v.VarNo-1]
	if rte.relation == nil {
		return nil
	}
	bit := uint32(v.AttNo + 7)
	for _, existing := range rte.selected {
		if existing == bit {
			return rte
		}
	}
	rte.selected = append(rte.selected, bit)
	return rte
}
