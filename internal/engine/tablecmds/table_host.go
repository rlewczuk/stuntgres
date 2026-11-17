package tablecmds

import (
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// TableHost is the family host of the index, table, partition and FDW
// decisions: it implements table.Host here, index.Host in index_host.go,
// partition.Host in partition_host.go and fdw.Host (fdw_host.go), for CREATE
// TABLE and the staging it shares with PARTITION OF children, ADD IDENTITY,
// FOREIGN KEY and index staging. It also holds the type staging that
// table.Host shares with typedef.StageHost and view.CreateHost, which is why
// typecmds.TypeHost and viewcmds.ViewHost embed it. Methods enter and return under Engine.Mu;
// index-definition preflight and generation-definition simplification borrow the
// actual statement and suspend Mu and its replacement reservation for initialized
// constant work.
type TableHost struct {
	core.DDLHost
}

// NewTableHost returns the table family host of one statement. op is nil for
// a decision that needs no operation and stage is nil before a stage exists.
func NewTableHost(e *core.Engine, op *session.Operation, stage *core.CatalogStage) TableHost {
	return TableHost{core.DDLHost{E: e, Op: op, CatalogStage: stage}}
}

var _ table.Host = TableHost{}
var _ view.CreateHost = TableHost{}

func (h TableHost) TableStage() *table.Stage { return tableStage(h.CatalogStage) }

func (h TableHost) SequenceStage() *sequence.Stage { return h.CatalogStage.SequenceState() }

// SequenceColumns reads the fixed INT8/BOOL builtin shape, not a sequence
// definition or dependency. Transaction-private definitions use stage authority.
func (h TableHost) SequenceColumns() []catalog.Column {
	return sequence.Columns(h.E.Catalog.Current())
}

func (h TableHost) NameBinding(key ids.NameKey) (ids.ObjectAddress, bool) {
	return h.CatalogStage.NameBinding(key)
}

// StageChanged counts the stage's own entries; StageRead alone would clone
// the state and change the identity of the authority's catalog.
func (h TableHost) StageChanged() bool {
	return h.CatalogStage.DescriptorCount() != 0 || h.CatalogStage.RemovalCount() != 0 || h.CatalogStage.OldNameCount() != 0
}

func (h TableHost) StagedTemporary(a ddl.Authority, namespace *catalog.Namespace) ddl.Authority {
	v := core.DDLAuthorityOf(a)
	if namespace != nil && !namespace.TemporaryToast && v.Session != nil && namespace.Temporary == v.Session.SessionToken {
		v.StagedTemporary = namespace.Address()
	}
	return v
}

func (h TableHost) ResolveReference(a ddl.Authority, name parser.ObjectName) (ids.ObjectRef, error) {
	return h.E.ResolveReference(core.DDLAuthorityOf(a), name)
}

func (h TableHost) ResolveRestoredRelation(a ddl.Authority, name parser.ObjectName) (ids.ObjectRef, error) {
	return h.E.ResolveRelationReference(core.DDLAuthorityOf(a), name, false)
}

func (h TableHost) DescribeCreateTable(a ddl.Authority, s *parser.CreateTable, input sqltype.InputEnvironment) (analyze.Binding, error) {
	return core.Describe(h.Op.Context(), h.E.AnalysisHost(h.Op), s, core.DDLAuthorityOf(a), ids.ObjectRef{}, input, nil, nil)
}

func (h TableHost) BindColumnDefaults(
	a ddl.Authority,
	columns []catalog.Column,
	declarations []analyze.ColumnDeclaration,
	input sqltype.InputEnvironment,
	temporary ids.SessionToken,
) (map[int32]catalog.ColumnDefault, error) {
	v := core.DDLAuthorityOf(a)
	binder := core.NewExpressionBinder(h.Op.Context(), h.E, input, h.Op, nil)
	binder.Query.Auth = &v
	binder.Consumer.DefaultTemporary = temporary
	return bindCreateDefaults(binder, columns, declarations)
}

func (h TableHost) BindGenerations(
	a ddl.Authority,
	relation *catalog.Relation,
	declarations []analyze.ColumnDeclaration,
	input sqltype.InputEnvironment,
) error {
	return bindCreateGenerations(h.DDLHost, core.DDLAuthorityOf(a), relation, declarations, input)
}

func (h TableHost) BindCheckExpression(a ddl.Authority, relation *catalog.Relation, raw parser.Expr, input sqltype.InputEnvironment) (expr.Expr, []int, error) {
	auth := core.DDLAuthorityOf(a)
	ref := h.E.Catalog.Domain.Ref(auth.Catalog.Epoch(), relation.Address())
	namespace := analyze.RelationNamespace(auth.Catalog, relation, ref, 0)
	binder := core.NewExpressionBinder(h.Op.Context(), h.E, input, h.Op, nil)
	binder.Consumer.CheckConsumer, binder.Params.NoParameters = true, true
	binder.Query.Auth = &auth
	binder.Query.Namespace = &namespace
	binder.Query.Sources = []exec.Leaf{{Ref: ref, Relation: relation}}
	node, err := binder.BindBoolean(raw, analyze.ProjectionContext, "CHECK")
	if err != nil {
		return nil, nil, err
	}
	return node, binder.Query.Sources[0].Uses, nil
}

func (h TableHost) OperationDefinition() catalog.DefinitionReader { return h.Op.Definition }

func (h TableHost) LiveEpoch() ids.CatalogEpoch { return h.E.Catalog.State.Epoch() }

func (h TableHost) TrustedRestoreDestination(a ddl.Authority, what string) (bool, error) {
	if h.Op == nil || !core.OperationReplayOrZero(h.Op).Ambient.TableDestination {
		return false, nil
	}
	auth := core.DDLAuthorityOf(a)
	bootstrap, err := auth.Roles.Descriptor(auth.State.Authenticated)
	if err != nil || !bootstrap.Superuser || h.E.Import.Targets == nil {
		return true, fmt.Errorf("stuntgres: invalid trusted restore %s authority", what)
	}
	return true, nil
}

func (h TableHost) CreationTypeACL(owner authorization.PrincipalRef, schema ids.ObjectAddress) (authorization.ACLValue, bool) {
	return h.CatalogStage.CreationTypeACL(owner, schema)
}

func (h TableHost) ResolveType(raw parser.TypeName) (sqltype.Usage, error) {
	return h.E.ResolveType(raw, h.Op)
}

func (h TableHost) ResolveColumnCollation(u sqltype.Usage, raw *parser.ObjectName) (sqltype.Usage, error) {
	return h.E.ResolveColumnCollation(u, raw, h.Op)
}

func (h TableHost) DisplaceAssociatedArray(namespace ids.ObjectAddress, name string) (bool, error) {
	return h.E.DisplaceAssociatedArrayLocked(h.CatalogStage, namespace, name)
}

func (h TableHost) AssociatedArrayName(namespace ids.ObjectAddress, name string) string {
	return core.AssociatedArrayName(h.CatalogStage, namespace, name)
}

func (h TableHost) StageRowType(relation *catalog.Relation) error {
	return h.E.StageRowTypeLocked(h.CatalogStage, relation)
}

func (h TableHost) TemporaryOwner(a ddl.Authority) ids.SessionToken {
	return core.CatalogSourceTemporaryOwner(core.DDLAuthorityOf(a))
}

// ReownDisplacedTypes reowns the type generations a displacement renamed;
// it does nothing when the stage vacated no name.
func (h TableHost) ReownDisplacedTypes() error {
	if h.CatalogStage.OldNameCount() == 0 {
		return nil
	}
	return h.E.ReownStagedTypeGenerationsLocked(h.CatalogStage)
}
