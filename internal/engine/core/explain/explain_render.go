package explain

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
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
	scanDetails     int    // Trailing details for the static scan choice.
	lookupIndex     string // The B-tree index planned for this source.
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

type renderScope struct {
	auth            authority
	frames          map[uint32]plan.Node
	occurrences     map[int]*plan.SourceNode
	worktables      map[*plan.CTEDefinition]float64
	leaves          []exec.Leaf
	frame           uint32
	foreign         explainForeignContext
	foreignOwners   map[uint32]explainForeignContext
	rowMarked       bool
	inheritedMark   plan.RowMark
	policyTarget    ids.ObjectAddress
	policyCommand   catalog.PolicyCommand
	targetOnly      bool
	policyReads     bool
	policyReturning bool
	policyPrincipal authorization.PrincipalRef
	assignmentRoots []expr.Expr
	modifyIdentity  *catalog.ForeignUpdateTargets
	postgresModify  *dml.PostgresForeignWrite
	image           string
	scanFilter      *plan.FilterNode
	trigramQuery    exec.TrigramQuery
	scanDecision    plan.ScanDecision
}

type Renderer struct {
	host             Host
	options          Options
	path             []ids.ObjectAddress
	scope            renderScope
	ctes             map[*plan.CTEDefinition]*Tree
	subplans         []explainSubplan
	producers        []*Tree
	viewActive       map[ids.ObjectAddress]bool
	rewrites         view.RuleCTECommands
	parameters       catalog.ForeignScanParameters
	exportValue      exec.ForeignValueExporter
	typedParameters  []sqltype.Value
	Observation      *exec.Observation
	DML              *exec.DMLObservation
	CTEs             *exec.CTEInvocation // Borrowed exact invocation chain for auxiliary presentation.
	CTEOwner         *exec.CTEInvocation
	CTEDefinition    *plan.CTEDefinition
	Commands         *[]*Renderer // Borrowed existing family; lazy captures append here.
	commandsResolved bool
	SuppressActual   bool // Automatic non-ANALYZE still observes provider selection.
	trees            []*Tree
	rangeTable       map[string]any // Detached query-level facts; nil unless requested.
}

// NewRenderer starts one command's presentation over host, checking and
// reading through auth.
func NewRenderer(host Host, auth Authority, options Options) (*Renderer, error) {
	path, err := auth.ReferencePath()
	if err != nil {
		return nil, err
	}
	return &Renderer{
		host:       host,
		options:    options,
		path:       path,
		ctes:       make(map[*plan.CTEDefinition]*Tree),
		viewActive: make(map[ids.ObjectAddress]bool),
		scope: renderScope{
			auth:        authorityOf(auth),
			frame:       1,
			frames:      make(map[uint32]plan.Node),
			occurrences: make(map[int]*plan.SourceNode),
		},
	}, nil
}

func (r *Renderer) objectName(namespace ids.ObjectAddress, name string) string {
	text := catalog.Identifier(name)
	if r.options.Verbose {
		if ns, ok := r.scope.auth.Catalog.Namespace(namespace); ok {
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
		r.scope.occurrences[node.Occurrence] = node
	case *plan.WorktableScanNode, *plan.DerivedNode:
		return
	}
	left, right := plan.QueryInputs(root)
	r.register(left)
	r.register(right)
	if project, ok := root.(*plan.ProjectNode); ok {
		r.scope.frames[project.Frame] = project.Child
	}
}

func (r *Renderer) subplan(query *plan.Query) string {
	foreign := explainForeignContext{outer: true} // Scalar/initplan creates a fresh State with Outer.
	for _, subplan := range r.subplans {
		if subplan.query == query &&
			subplan.image == r.scope.image &&
			subplan.policyTarget == r.scope.policyTarget &&
			subplan.foreign == foreign &&
			subplan.rowMarked == r.scope.rowMarked &&
			subplan.inheritedMark == r.scope.inheritedMark {
			return subplan.label
		}
	}
	label := fmt.Sprintf("SubPlan %d", len(r.subplans)+1)
	r.subplans = append(
		r.subplans,
		explainSubplan{
			query:         query,
			label:         label,
			frames:        maps.Clone(r.scope.frames),
			occurrences:   maps.Clone(r.scope.occurrences),
			auth:          r.scope.auth,
			leaves:        r.scope.leaves,
			image:         r.scope.image,
			policyTarget:  r.scope.policyTarget,
			foreign:       foreign,
			rowMarked:     r.scope.rowMarked,
			inheritedMark: r.scope.inheritedMark,
			foreignOwners: maps.Clone(r.scope.foreignOwners),
		},
	)
	return label
}

func (r *Renderer) query(query *plan.Query) (*Tree, error) {
	if query == nil || query.Root == nil {
		return nil, fmt.Errorf("stuntgres: missing logical EXPLAIN query")
	}
	demand, err := view.QueryLocks(r.scope.auth.Catalog, query.Root, r.scope.leaves)
	if err != nil {
		return nil, err
	}
	saved := r.scope
	defer func() { r.scope = saved }()
	r.scope.rowMarked = r.scope.rowMarked || demand.Marked || r.scope.inheritedMark.Mode != 0
	r.scope.scanFilter = exec.HashQueryFilter(query.Root)
	scalarOnly := r.scope.scanFilter == nil
	if scalarOnly && r.host.AdmittedPlannerMethods().NoSeqScan {
		r.scope.scanFilter = exec.BtreeGiSTQueryFilter(query.Root)
	}
	r.scope.trigramQuery = exec.TrigramQueryFor(query.Root, r.host.AdmittedPlannerMethods())
	if r.scope.scanFilter != nil || r.scope.trigramQuery.Source != nil {
		frame := query.Root.(*plan.ProjectNode).Frame
		if frame == 0 {
			frame = 1
		}
		r.scope.scanDecision, err = r.explainScan(r.scope.scanFilter, r.scope.trigramQuery, frame, scalarOnly)
		if err != nil {
			return nil, err
		}
		if scalarOnly && r.scope.scanDecision.Method != plan.BtreeGiSTCandidates {
			r.scope.scanFilter = nil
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
		saved := r.scope
		defer func() { r.scope = saved }()
		if project.RuleInvocation {
			r.scope.foreign.outer = r.scope.foreign.invocation
		}
		r.scope.foreign.identityReads = r.scope.foreign.identityReads || exec.QueryHasIdentityReads(project)
		if project.CTEOwner {
			if r.scope.foreignOwners == nil {
				r.scope.foreignOwners = make(map[uint32]explainForeignContext)
			}
			prior, existed := r.scope.foreignOwners[project.Frame]
			r.scope.foreignOwners[project.Frame] = r.scope.foreign
			defer func() {
				if existed {
					r.scope.foreignOwners[project.Frame] = prior
				} else {
					delete(r.scope.foreignOwners, project.Frame)
				}
			}()
		}
		r.scope.frame = project.Frame
		if r.scope.frame == 0 {
			r.scope.frame = 1
		}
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
	if project, ok := root.(*plan.ProjectNode); ok && r.scope.frames[project.Frame] == nil {
		r.scope.frames[project.Frame] = project.Child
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
		if r.scope.worktables == nil {
			r.scope.worktables = make(map[*plan.CTEDefinition]float64)
		}
		previous, existed := r.scope.worktables[recursive.Definition]
		defer func() {
			if existed {
				r.scope.worktables[recursive.Definition] = previous
			} else {
				delete(r.scope.worktables, recursive.Definition)
			}
		}()
	}
	estimates, err := r.nodeChildren(tree, root, left, right, estimates, synthetic)
	if err != nil {
		return nil, err
	}
	in := nodeInputs{estimates: estimates, sourceRows: float64(1000)}
	if err := r.renderNode(tree, root, &in); err != nil {
		return nil, err
	}
	r.discoverSubplans(root)
	if err := r.nodeVerboseOutput(tree, root); err != nil {
		return nil, err
	}
	estimate, err := r.nodeEstimate(tree, root, in)
	if err != nil {
		return nil, err
	}
	accessMethod := r.nodeAccessMethodLabel(root)
	r.nodeAccessMethodDetails(tree, accessMethod)
	if filter, ok := root.(*plan.FilterNode); ok && len(tree.children) == 1 && (accessMethod == "" || accessMethod == "Full Scan") {
		tree.children[0].lookupIndex = r.btreeLookupIndex(filter)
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

func (r *Renderer) nodeChildren(tree *Tree, root, left, right plan.Node, estimates []plan.ExplainEstimate, synthetic []plan.Node) ([]plan.ExplainEstimate, error) {
	recursive, isRecursive := root.(*plan.RecursiveUnionNode)
	for _, child := range []plan.Node{left, right} {
		if child == nil {
			continue
		}
		saved := r.scope
		if derived, ok := root.(*plan.DerivedNode); ok && (derived.CTE == nil || derived.CTE.Folded()) {
			r.scope.foreign.identityReads = false // OpenDerivedNode constructs a fresh State.
		}
		if join, ok := root.(*plan.JoinNode); ok && join.CorrelatedRight && child == right {
			r.scope.foreign.invocation = true
		}
		childTree, err := r.node(child, synthetic...)
		r.scope = saved
		if err != nil {
			return nil, err
		}
		tree.children = append(tree.children, childTree)
		estimates = append(estimates, childTree.estimate)
		if isRecursive && child == left {
			r.scope.worktables[recursive.Definition] = min(plan.ExplainEstimateLimit, max(0, childTree.estimate.Rows*r.host.Operation().RecursiveWorktableFactor))
		}
	}
	return estimates, nil
}

func (r *Renderer) nodeVerboseOutput(tree *Tree, root plan.Node) error {
	if !r.options.Verbose {
		return nil
	}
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
				return err
			}
			if !ok {
				return fmt.Errorf("stuntgres: missing EXPLAIN output slot")
			}
			outputs = append(outputs, text)
		}
		tree.details = append(tree.details, "Output: "+strings.Join(outputs, ", "))
		r.property(tree, "Output", outputs)
	}
	return nil
}

func (r *Renderer) nodeEstimate(tree *Tree, root plan.Node, in nodeInputs) (plan.ExplainEstimate, error) {
	estimate, err := plan.EstimateExplainNode(root, in.estimates, in.sourceRows)
	if err != nil {
		return plan.ExplainEstimate{}, err
	}
	if filter, ok := root.(*plan.FilterNode); ok && len(in.estimates) != 0 {
		estimate, err = r.filterEstimateRelock(filter.Child, filter.Predicate, estimate, in.estimates[0].Rows)
		if err != nil {
			return plan.ExplainEstimate{}, err
		}
	}
	if tree.restriction != nil {
		inputRows := estimate.Rows
		estimate, err = plan.EstimateExplainNode(&plan.FilterNode{Predicate: tree.restriction}, []plan.ExplainEstimate{estimate}, 0)
		if err != nil {
			return plan.ExplainEstimate{}, err
		}
		estimate, err = r.filterEstimateRelock(root, tree.restriction, estimate, inputRows)
		if err != nil {
			return plan.ExplainEstimate{}, err
		}
	}
	return estimate, nil
}

func (r *Renderer) nodeAccessMethodLabel(root plan.Node) string {
	var accessMethod string
	switch {
	case root == r.scope.trigramQuery.Order && r.scope.scanDecision.Method == plan.GiSTTrigramOrder:
		accessMethod = "GiST Trigram Order"
	case root == r.scope.trigramQuery.Filter && r.scope.scanDecision.Method == plan.GINTrigramCandidates:
		accessMethod = "GIN Trigram Candidates"
	case root == r.scope.trigramQuery.Filter && r.scope.scanDecision.Method == plan.GiSTTrigramCandidates:
		accessMethod = "GiST Trigram Candidates"
	case root == r.scope.scanFilter && r.scope.scanDecision.Method != plan.GiSTTrigramOrder:
		switch r.scope.scanDecision.Method {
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
	return accessMethod
}

func (r *Renderer) nodeAccessMethodDetails(tree *Tree, accessMethod string) {
	if accessMethod == "" {
		return
	}
	firstDetail := len(tree.details)
	tree.details = append(tree.details, "Access Method: "+accessMethod)
	r.property(tree, "Access Method", accessMethod)
	if accessMethod != "Full Scan" {
		tree.details = append(tree.details, "Index: "+r.scope.scanDecision.IndexName)
		r.property(tree, "Index", r.scope.scanDecision.IndexName)
	}
	if r.options.Costs && r.scope.scanDecision.Method != plan.BtreeGiSTCandidates {
		tree.details = append(tree.details, fmt.Sprintf("CPU Cost: %.6g", r.scope.scanDecision.Cost()))
		r.property(tree, "CPU Cost", r.scope.scanDecision.Cost())
	}
	tree.scanDetails = len(tree.details) - firstDetail
}

type nodeInputs struct {
	estimates  []plan.ExplainEstimate
	sourceRows float64
}

func (r *Renderer) detailProperty(tree *Tree, label string, expression expr.Expr, context plan.Node) error {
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

func (r *Renderer) listProperty(tree *Tree, label string, expressions []expr.Expr, context plan.Node) error {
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
