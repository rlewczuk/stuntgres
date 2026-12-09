package explain

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type Tree struct {
	label           string
	nodeType        string
	scanTarget      string
	properties      map[string]any
	debug           map[string]any // Requested detached fields; never contains graph pointers.
	commandDebug    map[string]any // Actual bound command fields, never synthetic node IDs.
	details         []string
	scanDetails     int // Trailing details for the static scan choice.
	children        []*Tree
	estimate        plan.ExplainEstimate
	restriction     expr.Expr
	unknownEstimate bool
	node            plan.Node
	Actual          *exec.Actual
	actualChild     *Tree                // Synthetic wrapper borrows child measurements, never its graph identity.
	dml             *exec.DMLMeasurement // Actual producer role, never a synthetic node record.
	cteOwner        *exec.CTEInvocation
	cteDefinition   *plan.CTEDefinition
	commandRenderer *Renderer // Resolved actual accepted auxiliary, never a rebound source graph.
}

// These are execution's metadata-only composite eligibility facts. They do not
// grant an invocation, an outer row, identity reads or runtime admission.
type explainForeignContext struct {
	outer, invocation, identityReads bool
}

type explainSubplan struct {
	query         *plan.Query
	label         string
	frames        map[uint32]plan.Node
	occurrences   map[int]*plan.SourceNode
	auth          authority
	leaves        []exec.Leaf
	image         string
	policyTarget  ids.ObjectAddress
	foreign       explainForeignContext
	rowMarked     bool
	inheritedMark plan.RowMark
	foreignOwners map[uint32]explainForeignContext
}

type Renderer struct {
	host                         Host
	auth                         authority
	options                      Options
	path                         []ids.ObjectAddress
	frames                       map[uint32]plan.Node
	occurrences                  map[int]*plan.SourceNode
	ctes                         map[*plan.CTEDefinition]*Tree
	worktables                   map[*plan.CTEDefinition]float64
	subplans                     []explainSubplan
	producers                    []*Tree
	viewActive                   map[ids.ObjectAddress]bool
	policyTarget                 ids.ObjectAddress
	policyCommand                catalog.PolicyCommand
	leaves                       []exec.Leaf
	targetOnly                   bool
	rewrites                     view.RuleCTECommands
	assignmentRoots              []expr.Expr
	policyReads, policyReturning bool
	policyPrincipal              authorization.PrincipalRef
	image                        string
	scanFilter                   *plan.FilterNode
	trigramQuery                 exec.TrigramQuery
	scanDecision                 plan.ScanDecision
	frame                        uint32
	parameters                   catalog.ForeignScanParameters
	modifyIdentity               *catalog.ForeignUpdateTargets
	exportValue                  exec.ForeignValueExporter
	typedParameters              []sqltype.Value
	rowMarked                    bool
	inheritedMark                plan.RowMark
	foreign                      explainForeignContext
	foreignOwners                map[uint32]explainForeignContext
	Observation                  *exec.Observation
	DML                          *exec.DMLObservation
	CTEs                         *exec.CTEInvocation // Borrowed exact invocation chain for auxiliary presentation.
	CTEOwner                     *exec.CTEInvocation
	CTEDefinition                *plan.CTEDefinition
	Commands                     *[]*Renderer // Borrowed existing family; lazy captures append here.
	commandsResolved             bool
	SuppressActual               bool // Automatic non-ANALYZE still observes provider selection.
	trees                        []*Tree
	rangeTable                   map[string]any // Detached query-level facts; nil unless requested.
}

// NewRenderer starts one command's presentation over host, checking and
// reading through auth.
func NewRenderer(host Host, auth Authority, options Options) (*Renderer, error) {
	path, err := auth.ReferencePath()
	if err != nil {
		return nil, err
	}
	return &Renderer{
		host:        host,
		auth:        authorityOf(auth),
		options:     options,
		path:        path,
		frame:       1,
		frames:      make(map[uint32]plan.Node),
		occurrences: make(map[int]*plan.SourceNode),
		ctes:        make(map[*plan.CTEDefinition]*Tree),
		viewActive:  make(map[ids.ObjectAddress]bool),
	}, nil
}

func (r *Renderer) objectName(namespace ids.ObjectAddress, name string) string {
	text := catalog.Identifier(name)
	if r.options.Verbose {
		if ns, ok := r.auth.Catalog.Namespace(namespace); ok {
			text = catalog.Identifier(ns.Name()) + "." + text
		}
	}
	return text
}

func (r *Renderer) register(root plan.Node) {
	if root == nil {
		return
	}
	switch node := root.(type) {
	case *plan.SourceNode:
		r.occurrences[node.Occurrence] = node
	case *plan.WorktableScanNode, *plan.DerivedNode:
		return
	}
	left, right := plan.QueryInputs(root)
	r.register(left)
	r.register(right)
	if project, ok := root.(*plan.ProjectNode); ok {
		r.frames[project.Frame] = project.Child
	}
}

func (r *Renderer) subplan(query *plan.Query) string {
	foreign := explainForeignContext{outer: true} // Scalar/initplan creates a fresh State with Outer.
	for _, subplan := range r.subplans {
		if subplan.query == query &&
			subplan.image == r.image &&
			subplan.policyTarget == r.policyTarget &&
			subplan.foreign == foreign &&
			subplan.rowMarked == r.rowMarked &&
			subplan.inheritedMark == r.inheritedMark {
			return subplan.label
		}
	}
	label := fmt.Sprintf("SubPlan %d", len(r.subplans)+1)
	r.subplans = append(
		r.subplans,
		explainSubplan{
			query:         query,
			label:         label,
			frames:        maps.Clone(r.frames),
			occurrences:   maps.Clone(r.occurrences),
			auth:          r.auth,
			leaves:        r.leaves,
			image:         r.image,
			policyTarget:  r.policyTarget,
			foreign:       foreign,
			rowMarked:     r.rowMarked,
			inheritedMark: r.inheritedMark,
			foreignOwners: maps.Clone(r.foreignOwners),
		},
	)
	return label
}

func (r *Renderer) query(query *plan.Query) (*Tree, error) {
	if query == nil || query.Root == nil {
		return nil, fmt.Errorf("stuntgres: missing logical EXPLAIN query")
	}
	demand, err := view.QueryLocks(r.auth.Catalog, query.Root, r.leaves)
	if err != nil {
		return nil, err
	}
	previousMarked := r.rowMarked
	r.rowMarked = r.rowMarked || demand.Marked || r.inheritedMark.Mode != 0
	defer func() { r.rowMarked = previousMarked }()
	previousFilter, previousTrigram, previousDecision := r.scanFilter, r.trigramQuery, r.scanDecision
	defer func() {
		r.scanFilter, r.trigramQuery, r.scanDecision = previousFilter, previousTrigram, previousDecision
	}()
	r.scanFilter = exec.HashQueryFilter(query.Root)
	scalarOnly := r.scanFilter == nil
	if scalarOnly && r.host.AdmittedPlannerMethods().NoSeqScan {
		r.scanFilter = exec.BtreeGiSTQueryFilter(query.Root)
	}
	r.trigramQuery = exec.TrigramQueryFor(query.Root, r.host.AdmittedPlannerMethods())
	if r.scanFilter != nil || r.trigramQuery.Source != nil {
		frame := query.Root.(*plan.ProjectNode).Frame
		if frame == 0 {
			frame = 1
		}
		r.scanDecision, err = r.explainScan(r.scanFilter, r.trigramQuery, frame, scalarOnly)
		if err != nil {
			return nil, err
		}
		if scalarOnly && r.scanDecision.Method != plan.BtreeGiSTCandidates {
			r.scanFilter = nil
		}
	}
	r.register(query.Root)
	return r.node(query.Root)
}

func (r *Renderer) node(root plan.Node, synthetic ...plan.Node) (*Tree, error) {
	if err := r.host.Context().Err(); err != nil {
		return nil, err
	}
	if root == nil {
		return nil, fmt.Errorf("stuntgres: missing logical EXPLAIN child")
	}
	if project, ok := root.(*plan.ProjectNode); ok {
		saved := r.frame
		foreign := r.foreign
		if project.RuleInvocation {
			r.foreign.outer = r.foreign.invocation
		}
		r.foreign.identityReads = r.foreign.identityReads || exec.QueryHasIdentityReads(project)
		if project.CTEOwner {
			if r.foreignOwners == nil {
				r.foreignOwners = make(map[uint32]explainForeignContext)
			}
			prior, existed := r.foreignOwners[project.Frame]
			r.foreignOwners[project.Frame] = r.foreign
			defer func() {
				if existed {
					r.foreignOwners[project.Frame] = prior
				} else {
					delete(r.foreignOwners, project.Frame)
				}
			}()
		}
		r.frame = project.Frame
		if r.frame == 0 {
			r.frame = 1
		}
		defer func() { r.frame, r.foreign = saved, foreign }()
	}
	if r.Observation == nil {
		if tree, selected, err := r.foreignQueryRelock(root); selected || err != nil {
			if err == nil && tree != nil && r.options.Debug && !slices.Contains(synthetic, root) {
				err = r.captureDebug(tree, root)
			}
			return tree, err
		}
	}
	left, right := plan.QueryInputs(root)
	if derived, ok := root.(*plan.DerivedNode); ok && derived.CTE != nil && !derived.CTE.Folded() {
		left, right = nil, nil
	}
	if project, ok := root.(*plan.ProjectNode); ok && r.frames[project.Frame] == nil {
		r.frames[project.Frame] = project.Child
	}
	if plan.ExplainInactive(root) {
		return r.node(left, synthetic...)
	}
	tree := &Tree{}
	tree.node = root
	var childEstimates [2]plan.ExplainEstimate
	estimates := childEstimates[:0]
	recursive, isRecursive := root.(*plan.RecursiveUnionNode)
	if isRecursive {
		if r.worktables == nil {
			r.worktables = make(map[*plan.CTEDefinition]float64)
		}
		previous, existed := r.worktables[recursive.Definition]
		defer func() {
			if existed {
				r.worktables[recursive.Definition] = previous
			} else {
				delete(r.worktables, recursive.Definition)
			}
		}()
	}
	for _, child := range []plan.Node{left, right} {
		if child == nil {
			continue
		}
		foreign := r.foreign
		if derived, ok := root.(*plan.DerivedNode); ok && (derived.CTE == nil || derived.CTE.Folded()) {
			r.foreign.identityReads = false // OpenDerivedNode constructs a fresh State.
		}
		if join, ok := root.(*plan.JoinNode); ok && join.CorrelatedRight && child == right {
			r.foreign.invocation = true
		}
		childTree, err := r.node(child, synthetic...)
		r.foreign = foreign
		if err != nil {
			return nil, err
		}
		tree.children = append(tree.children, childTree)
		estimates = append(estimates, childTree.estimate)
		if isRecursive && child == left {
			r.worktables[recursive.Definition] = min(plan.ExplainEstimateLimit, max(0, childTree.estimate.Rows*r.host.Operation().RecursiveWorktableFactor))
		}
	}
	sourceRows := float64(1000)
	detail := func(label string, expression expr.Expr, context plan.Node) error {
		if expression == nil {
			return nil
		}
		text, err := r.expression(context, expression)
		if err == nil {
			tree.details = append(tree.details, label+": "+text)
			r.property(tree, label, text)
		}
		return err
	}
	list := func(label string, expressions []expr.Expr, context plan.Node) error {
		if len(expressions) == 0 {
			return nil
		}
		parts, err := r.expressionParts(context, expressions)
		if err == nil {
			tree.details = append(tree.details, label+": "+strings.Join(parts, ", "))
			r.property(tree, label, parts)
		}
		return err
	}
	switch n := root.(type) {
	case *plan.NamedRelationScanNode:
		tree.label = "Named Tuplestore Scan on " + catalog.Identifier(n.RangeName)
		tree.nodeType = "Named Tuplestore Scan"
		r.property(tree, "Tuplestore Name", n.Name)
	case *plan.SourceNode:
		r.occurrences[n.Occurrence] = n
		relation, ok := r.auth.Catalog.Relation(n.Ref.Address)
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		tree.scanTarget = r.objectName(relation.Namespace(), relation.Name())
		tree.nodeType = "Logical Scan"
		r.relationProperties(tree, relation, n.RangeName)
		if n.RangeName != "" && n.RangeName != relation.Name() {
			tree.scanTarget += " AS " + catalog.Identifier(n.RangeName)
		}
		tree.label = "Logical Scan on " + tree.scanTarget
		var err error
		var inheritedPopulation bool
		sourceRows, inheritedPopulation, err = r.sourceStatistics(tree, n, relation)
		if err != nil {
			return nil, err
		}
		if err := r.sourceDetails(tree, n, relation); err != nil {
			return nil, err
		}
		if relation.Foreign != nil {
			tree.label = "Foreign Scan on " + tree.scanTarget
			tree.nodeType = "Foreign Scan"
			if r.Observation == nil {
				var providerRows float64
				providerRows, err = r.foreignScanRelock(tree, n, relation)
				if err != nil {
					return nil, err
				}
				// The provider plans this foreign relation's local contribution.
				// A retained inherited population already covers the whole source.
				if !inheritedPopulation {
					sourceRows = providerRows
				}
			} else {
				tree.unknownEstimate = true
			}
		}
		for _, child := range tree.children {
			estimates = append(estimates, child.estimate)
			sourceRows = child.estimate.Rows
		}
	case *plan.SingletonNode:
		tree.label = "Singleton"
		tree.nodeType = "Singleton"
	case *plan.ValuesNode:
		tree.label = "Values"
		tree.nodeType = "Values"
		if r.options.Verbose {
			for _, row := range n.Rows {
				parts, err := r.valueParts(root, row)
				if err != nil {
					return nil, err
				}
				tree.details = append(tree.details, "Output: "+strings.Join(parts, ", "))
				r.repeated(tree, "Values", parts)
			}
		}
	case *plan.FilterNode:
		tree.label = "Filter"
		tree.nodeType = "Filter"
		if err := detail("Filter", n.Predicate, n.Child); err != nil {
			return nil, err
		}
	case *plan.SortNode:
		tree.label = "Sort"
		tree.nodeType = "Sort"
		keys, err := r.sortKeyParts(n.Child, n.Keys)
		if err != nil {
			return nil, err
		}
		tree.details = append(tree.details, "Sort Key: "+strings.Join(keys, ", "))
		r.property(tree, "Sort Key", keys)
	case *plan.ProjectNode:
		tree.label = "Project"
		tree.nodeType = "Project"
		if r.options.Verbose {
			if err := list("Output", n.Expressions, n.Child); err != nil {
				return nil, err
			}
		}
	case *plan.EvaluationNode:
		tree.label = "Evaluate"
		tree.nodeType = "Evaluate"
		if err := list("Expressions", n.Expressions, n.Child); err != nil {
			return nil, err
		}
	case *plan.AggregateNode:
		tree.label = "Aggregate"
		tree.nodeType = "Aggregate"
		if len(n.Keys) > 0 {
			method := "hash grouping"
			if r.host.AdmittedPlannerMethods().NoHashAgg {
				method = "equality grouping"
			}
			tree.details = append(tree.details, "Method: "+method)
			r.property(tree, "Method", method)
		}
		if err := list("Group Key", n.Keys, n.Child); err != nil {
			return nil, err
		}
		if n.Sets != nil {
			sets := make([]string, len(n.Sets))
			for i, set := range n.Sets {
				keys := make([]expr.Expr, len(set))
				for j, key := range set {
					keys[j] = n.Keys[key]
				}
				parts, err := r.expressionParts(n.Child, keys)
				if err != nil {
					return nil, err
				}
				sets[i] = "(" + strings.Join(parts, ", ") + ")"
				r.repeated(tree, "Grouping Sets", parts)
			}
			tree.details = append(tree.details, "Grouping Sets: "+strings.Join(sets, ", "))
		}
		for _, call := range n.Calls {
			text, err := r.aggregateCall(n.Child, call)
			if err != nil {
				return nil, err
			}
			tree.details = append(tree.details, "Aggregate: "+text)
			r.repeated(tree, "Aggregate", text)
		}
	case *plan.DistinctNode:
		tree.label = "Distinct"
		tree.nodeType = "Distinct"
		method := "hash deduplication"
		if r.host.AdmittedPlannerMethods().NoHashAgg {
			method = "equality deduplication"
		}
		tree.details = append(tree.details, "Method: "+method)
		r.property(tree, "Method", method)
		if err := list("Distinct Key", n.Expressions, n.Child); err != nil {
			return nil, err
		}
	case *plan.DistinctOnNode:
		tree.label = "Distinct On"
		tree.nodeType = "Distinct On"
		if err := list("Distinct On Key", n.Expressions, n.Child); err != nil {
			return nil, err
		}
	case *plan.JoinNode:
		kind := "Inner"
		switch n.Kind {
		case parser.JoinLeft:
			kind = "Left"
		case parser.JoinRight:
			kind = "Right"
		case parser.JoinFull:
			kind = "Full"
		default:
			if n.Predicate == nil {
				kind = "Cross"
			}
		}
		tree.label = kind + " Join"
		tree.nodeType = "Join"
		r.property(tree, "Join Type", kind)
		method := "nested-loop"
		if !r.host.AdmittedPlannerMethods().NoHashJoin && exec.HashJoinEligible(n, r.frame, r.auth.Catalog) {
			method = "hash-assisted"
		}
		tree.details = append(tree.details, "Method: "+method)
		r.property(tree, "Method", method)
		if n.CorrelatedRight {
			tree.details = append(tree.details, "Lateral: correlated right input")
			r.property(tree, "Lateral", "correlated right input")
		}
		if err := detail("Join Condition", n.Predicate, root); err != nil {
			return nil, err
		}
	case *plan.DerivedNode:
		tree.label = "Derived Scan"
		tree.nodeType = "Derived Scan"
		if n.CTE != nil {
			tree.label = "CTE Scan on " + catalog.Identifier(n.CTE.Name)
			tree.nodeType = "CTE Scan"
			r.property(tree, "CTE Name", n.CTE.Name)
			if !n.CTE.Folded() {
				producer, err := r.cte(n.CTE, n.Query)
				if err != nil {
					return nil, err
				}
				// Producer work contributes once at command level.
				estimates = append(estimates[:0], plan.ExplainEstimate{Rows: producer.estimate.Rows})
			}
		}
		if alias := explainDerivedAlias(n); alias != "" {
			tree.details = append(tree.details, "Alias: "+catalog.Identifier(alias))
			r.property(tree, "Alias", alias)
		}
	case *plan.WorktableScanNode:
		tree.label = "Worktable Scan on " + catalog.Identifier(explainDerivedAlias(&n.DerivedNode))
		tree.nodeType = "Worktable Scan"
		r.property(tree, "CTE Name", n.CTE.Name)
		r.property(tree, "Alias", explainDerivedAlias(&n.DerivedNode))
		if rows, ok := r.worktables[n.CTE]; ok {
			sourceRows = rows
		}
	case *plan.SetNode:
		tree.label = strings.ToUpper(n.Operation)
		tree.nodeType = "Set"
		r.property(tree, "Operation", strings.ToUpper(n.Operation))
		r.property(tree, "All", n.All)
		if n.All {
			tree.label += " ALL"
		}
	case *plan.RecursiveUnionNode:
		tree.label = "Recursive Union"
		tree.nodeType = "Recursive Union"
		r.property(tree, "All", n.All)
		if n.All {
			tree.label += " ALL"
		}
		if n.Search != nil {
			if n.Search.Syntax == nil {
				return nil, fmt.Errorf("stuntgres: missing EXPLAIN search recipe")
			}
			direction := "DEPTH FIRST"
			if n.Search.Syntax.Breadth {
				direction = "BREADTH FIRST"
			}
			tree.details = append(
				tree.details,
				"SEARCH: "+direction+" BY "+explainIdentifiers(n.Search.Syntax.Keys)+" SET "+catalog.Identifier(n.Search.Syntax.Sequence.Text),
			)
			if r.options.Structured() {
				keys := make([]string, len(n.Search.Syntax.Keys))
				for i, key := range n.Search.Syntax.Keys {
					keys[i] = key.Text
				}
				r.property(tree, "Search", map[string]any{"Direction": direction, "Keys": keys, "Sequence": n.Search.Syntax.Sequence.Text})
			}
		}
		if n.Cycle != nil {
			if n.Cycle.Syntax == nil {
				return nil, fmt.Errorf("stuntgres: missing EXPLAIN cycle recipe")
			}
			mark, err := r.expression(root, n.Cycle.Mark)
			if err != nil {
				return nil, err
			}
			fallback, err := r.expression(root, n.Cycle.Fallback)
			if err != nil {
				return nil, err
			}
			tree.details = append(
				tree.details,
				"CYCLE: "+explainIdentifiers(n.Cycle.Syntax.Keys)+" SET "+catalog.Identifier(
					n.Cycle.Syntax.Mark.Text,
				)+" TO "+mark+" DEFAULT "+fallback+" USING "+catalog.Identifier(
					n.Cycle.Syntax.Path.Text,
				),
			)
			if r.options.Structured() {
				keys := make([]string, len(n.Cycle.Syntax.Keys))
				for i, key := range n.Cycle.Syntax.Keys {
					keys[i] = key.Text
				}
				r.property(
					tree,
					"Cycle",
					map[string]any{"Keys": keys, "Mark": n.Cycle.Syntax.Mark.Text, "Value": mark, "Default": fallback, "Path": n.Cycle.Syntax.Path.Text},
				)
			}
		}
	case *plan.LimitNode:
		tree.label = "Limit"
		tree.nodeType = "Limit"
		r.property(tree, "With Ties", n.WithTies)
		if n.WithTies {
			tree.label += " WITH TIES"
		}
		if err := detail("Offset", n.Offset, n.Child); err != nil {
			return nil, err
		}
		if err := detail("Count", n.Count, n.Child); err != nil {
			return nil, err
		}
	case *plan.RowLockNode:
		tree.label = "Row Lock"
		tree.nodeType = "Row Lock"
		for i, mark := range n.Marks {
			if mark.Mode == 0 {
				continue
			}
			mode := map[lock.Mode]string{
				lock.ForUpdate:      "FOR UPDATE",
				lock.ForNoKeyUpdate: "FOR NO KEY UPDATE",
				lock.ForShare:       "FOR SHARE",
				lock.ForKeyShare:    "FOR KEY SHARE",
			}[mark.Mode]
			wait := "WAIT"
			if mark.Wait == parser.RowLockNowait {
				wait = "NOWAIT"
			} else if mark.Wait == parser.RowLockSkip {
				wait = "SKIP LOCKED"
			}
			target := fmt.Sprintf("source %d", i+1)
			if source := r.occurrences[i]; source != nil {
				target = catalog.Identifier(source.RangeName)
			}
			tree.details = append(tree.details, mode+" OF "+target+" "+wait)
			if r.options.Structured() {
				rawTarget := ""
				if source := r.occurrences[i]; source != nil {
					rawTarget = source.RangeName
				}
				r.repeated(tree, "Row Marks", map[string]any{"Mode": mode, "Source": i + 1, "Alias": rawTarget, "Wait": wait})
			}
		}
	case *plan.WindowNode:
		tree.label = "Window"
		tree.nodeType = "Window"
		for i, call := range n.Calls {
			if call.AnalysisOnly {
				continue
			}
			text, err := r.windowCall(n, i)
			if err != nil {
				return nil, err
			}
			tree.details = append(tree.details, "Window: "+text)
			r.repeated(tree, "Window", text)
		}
	case *plan.FunctionFromNode:
		tree.label = "Function Scan"
		tree.nodeType = "Function Scan"
		if n.Ordinality {
			tree.details = append(tree.details, "Ordinality: true")
			r.property(tree, "Ordinality", true)
		}
		if n.Correlated {
			tree.details = append(tree.details, "Lateral: correlated function input")
			r.property(tree, "Lateral", "correlated function input")
		}
		context := root
		if n.Correlated && r.frames[n.Frame] != nil {
			context = r.frames[n.Frame]
		}
		if err := list("Functions", n.Calls, context); err != nil {
			return nil, err
		}
	case *plan.SetProjectNode:
		tree.label = "Set Project"
		tree.nodeType = "Set Project"
		if err := list("Functions", n.Calls, n.Child); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("stuntgres: invalid logical EXPLAIN node")
	}
	r.discoverSubplans(root)
	if r.options.Verbose {
		switch root.(type) {
		case *plan.ProjectNode, *plan.ValuesNode, *plan.SourceNode:
		default:
			outputs := make([]string, 0, len(root.Schema()))
			for i := range root.Schema() {
				if explainPrivateSlot(root, i) {
					continue
				}
				text, ok, err := r.slot(root, i)
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, fmt.Errorf("stuntgres: missing EXPLAIN output slot")
				}
				outputs = append(outputs, text)
			}
			tree.details = append(tree.details, "Output: "+strings.Join(outputs, ", "))
			r.property(tree, "Output", outputs)
		}
	}
	estimate, err := plan.EstimateExplainNode(root, estimates, sourceRows)
	if err != nil {
		return nil, err
	}
	if filter, ok := root.(*plan.FilterNode); ok && len(estimates) != 0 {
		estimate, err = r.filterEstimateRelock(filter.Child, filter.Predicate, estimate, estimates[0].Rows)
		if err != nil {
			return nil, err
		}
	}
	if tree.restriction != nil {
		inputRows := estimate.Rows
		estimate, err = plan.EstimateExplainNode(&plan.FilterNode{Predicate: tree.restriction}, []plan.ExplainEstimate{estimate}, 0)
		if err != nil {
			return nil, err
		}
		estimate, err = r.filterEstimateRelock(root, tree.restriction, estimate, inputRows)
		if err != nil {
			return nil, err
		}
	}
	var accessMethod string
	switch {
	case root == r.trigramQuery.Order && r.scanDecision.Method == plan.GiSTTrigramOrder:
		accessMethod = "GiST Trigram Order"
	case root == r.trigramQuery.Filter && r.scanDecision.Method == plan.GINTrigramCandidates:
		accessMethod = "GIN Trigram Candidates"
	case root == r.trigramQuery.Filter && r.scanDecision.Method == plan.GiSTTrigramCandidates:
		accessMethod = "GiST Trigram Candidates"
	case root == r.scanFilter && r.scanDecision.Method != plan.GiSTTrigramOrder:
		switch r.scanDecision.Method {
		case plan.HashCandidates:
			accessMethod = "Hash Candidates"
		case plan.BloomCandidates:
			accessMethod = "Bloom Candidates"
		case plan.BtreeGiSTCandidates:
			accessMethod = "GiST Scalar Candidates"
		default:
			accessMethod = "Full Scan"
		}
	}
	if accessMethod != "" {
		firstDetail := len(tree.details)
		tree.details = append(tree.details, "Access Method: "+accessMethod)
		r.property(tree, "Access Method", accessMethod)
		if accessMethod != "Full Scan" {
			tree.details = append(tree.details, "Index: "+r.scanDecision.IndexName)
			r.property(tree, "Index", r.scanDecision.IndexName)
		}
		if r.options.Costs && r.scanDecision.Method != plan.BtreeGiSTCandidates {
			tree.details = append(tree.details, fmt.Sprintf("CPU Cost: %.6g", r.scanDecision.Cost()))
			r.property(tree, "CPU Cost", r.scanDecision.Cost())
		}
		tree.scanDetails = len(tree.details) - firstDetail
	}
	if r.options.Debug && !slices.Contains(synthetic, root) {
		if err := r.captureDebug(tree, root); err != nil {
			return nil, err
		}
	}
	tree.estimate = estimate
	for _, child := range tree.children {
		tree.unknownEstimate = tree.unknownEstimate || child.unknownEstimate
	}
	return tree, nil
}

func explainDerivedAlias(node *plan.DerivedNode) string {
	if node.RangeName != "" {
		return node.RangeName
	}
	if node.CTE != nil {
		return node.CTE.Name
	}
	if node.Table != nil && len(node.Table.Name.Parts) != 0 {
		return node.Table.Name.Parts[len(node.Table.Name.Parts)-1].Text
	}
	return ""
}

// actual is shared by every encoder. Missing node/role evidence stays absent;
// registered but unentered roles supply their measured zero rows and loops.
func (r *Renderer) actual(tree *Tree) (exec.Actual, bool) {
	if r.SuppressActual || r.Observation == nil {
		return exec.Actual{}, false
	}
	if tree.Actual != nil {
		return *tree.Actual, true
	}
	if tree.actualChild != nil {
		return r.actual(tree.actualChild)
	}
	if tree.dml != nil {
		return tree.dml.Actual(), true
	}
	if r.Observation.Known(tree.node) {
		return r.Observation.Actual(tree.node), true
	}
	return exec.Actual{}, false
}

func (r *Renderer) lines(tree *Tree, depth int, lines *[]string) {
	if tree.commandRenderer != nil {
		tree.commandRenderer.lines(tree.commandRenderer.CommandTree(), depth, lines)
		return
	}
	tree = r.effective(tree)
	indent := strings.Repeat("  ", depth)
	line := indent + tree.label
	if r.options.Costs && !tree.unknownEstimate {
		line += fmt.Sprintf(" (estimated rows=%.0f logical cost=%.2f)", tree.estimate.RoundedRows(), tree.estimate.Cost)
	}
	if actual, known := r.actual(tree); known {
		if actual.Loops == 0 {
			line += " (never executed)"
		} else {
			rows := float64(actual.Rows) / float64(actual.Loops)
			if r.options.Timing {
				milliseconds := float64(actual.Elapsed) / 1e6 / float64(actual.Loops)
				line += fmt.Sprintf(" (actual time=%.3f ms rows=%.2f loops=%d)", milliseconds, rows, actual.Loops)
			} else {
				line += fmt.Sprintf(" (actual rows=%.2f loops=%d)", rows, actual.Loops)
			}
		}
	}
	*lines = append(*lines, line)
	for _, detail := range tree.details {
		*lines = append(*lines, indent+"  "+detail)
	}
	r.debugLines(tree, indent+"  ", lines)
	for _, child := range tree.children {
		r.lines(child, depth+1, lines)
	}
}

func (r *Renderer) discoverSubplans(root plan.Node) {
	visit := func(expression expr.Expr) {
		plan.WalkDemandedExpression(expression, func(node expr.Expr) {
			if subquery, ok := node.(plan.SubqueryExpr); ok && !subquery.CTEEdge && subquery.QueryPlan != nil {
				r.subplan(subquery.QueryPlan)
			}
		})
	}
	switch node := root.(type) {
	case *plan.ProjectNode:
		for _, expression := range node.Expressions {
			visit(expression)
		}
	case *plan.SetProjectNode:
		for _, call := range node.Calls {
			visit(call)
		}
		for _, scalar := range node.Scalars {
			visit(scalar)
		}
	default:
		plan.QueryExpressions(root, visit)
	}
}

func explainIdentifiers(identifiers []parser.Identifier) string {
	parts := make([]string, len(identifiers))
	for i, identifier := range identifiers {
		parts[i] = catalog.Identifier(identifier.Text)
	}
	return strings.Join(parts, ", ")
}
