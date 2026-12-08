package sqltype

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// NodeTreeKind identifies a released analyzed node schema, never a SQL input
// grammar or an executable program. Field order belongs to this package.
type NodeTreeKind uint8

const (
	NodeTreeVar NodeTreeKind = iota + 1
	NodeTreeParam
	NodeTreeSQLValueFunction
	NodeTreeFuncExpr
	NodeTreeOpExpr
	NodeTreeDistinctExpr
	NodeTreeNullIfExpr
	NodeTreeScalarArrayOpExpr
	NodeTreeBoolExpr
	NodeTreeNullTest
	NodeTreeBooleanTest
	NodeTreeRelabelType
	NodeTreeCoerceViaIO
	NodeTreeArrayCoerceExpr
	NodeTreeCoerceToDomain
	NodeTreeCoerceToDomainValue
	NodeTreeCollateExpr
	NodeTreeArrayExpr
	NodeTreeRowExpr
	NodeTreeFieldSelect
	NodeTreeSubscriptingRef
	NodeTreeCaseExpr
	NodeTreeCaseWhen
	NodeTreeCaseTestExpr
	NodeTreeCoalesceExpr
	NodeTreeMinMaxExpr
	NodeTreeRowCompareExpr
	NodeTreeSubLink
	NodeTreeTargetEntry
	NodeTreeFromExpr
	NodeTreeRangeTblRef
	NodeTreeAlias
	NodeTreeSortGroupClause
	NodeTreeGroupingFunc
	NodeTreeGroupingSet
	NodeTreeQuery
	NodeTreePartitionBoundSpec
	NodeTreePartitionRangeDatum
	NodeTreeAggref
	NodeTreeWindowFunc
	NodeTreeNamedArgExpr
	NodeTreeMergeSupportFunc
	NodeTreeFieldStore
	NodeTreeXmlExpr
	NodeTreeJsonFormat
	NodeTreeJsonReturning
	NodeTreeJsonValueExpr
	NodeTreeJsonConstructorExpr
	NodeTreeJsonIsPredicate
	NodeTreeJsonBehavior
	NodeTreeJsonExpr
	NodeTreeJsonTablePath
	NodeTreeJsonTablePathScan
	NodeTreeJsonTableSiblingJoin
	NodeTreeMergeAction
	NodeTreeSetToDefault
	NodeTreeNextValueExpr
	NodeTreeInferenceElem
	NodeTreeReturningExpr
	NodeTreeOnConflictExpr
	NodeTreeJoinExpr
	NodeTreeWindowClause
	NodeTreeRowMarkClause
	NodeTreeCommonTableExpr
	NodeTreeCTESearchClause
	NodeTreeCTECycleClause
	NodeTreeSetOperationStmt
	NodeTreeRelationRTE
	NodeTreeSubqueryRTE
	NodeTreeJoinRTE
	NodeTreeFunctionRTE
	NodeTreeTableFuncRTE
	NodeTreeValuesRTE
	NodeTreeCTERTE
	NodeTreeGroupRTE
	NodeTreeRTEPermissionInfo
	NodeTreeRangeTblFunction
	NodeTreeTableFunc
	NodeTreeWithCheckOption
	NodeTreeCurrentOfExpr
	NodeTreeTableSampleClause
)

type nodeTreeFieldKind byte

const (
	nodeTreeInteger   nodeTreeFieldKind = 'i'
	nodeTreeUnsigned  nodeTreeFieldKind = 'u'
	nodeTreeBoolean   nodeTreeFieldKind = 'b'
	nodeTreeToken     nodeTreeFieldKind = 't'
	nodeTreeCharacter nodeTreeFieldKind = 'c'
	nodeTreeChild     nodeTreeFieldKind = 'n'
	nodeTreeLocation  nodeTreeFieldKind = 'l'
	nodeTreeBoolOp    nodeTreeFieldKind = 'B'
)

// NodeTreeField is a typed constructor operand. Its private representation
// prevents fragments, callbacks and claimed byte counts from entering a tree.
type NodeTreeField struct {
	kind       nodeTreeFieldKind
	number     uint64
	text       string
	node       *NodeTreePayload
	descriptor *Descriptor
}

func NodeTreeInt(n int64) NodeTreeField {
	return NodeTreeField{kind: nodeTreeInteger, number: uint64(n)}
}
func NodeTreeUint(n uint64) NodeTreeField { return NodeTreeField{kind: nodeTreeUnsigned, number: n} }

// NodeTreeType retains the genuine immutable source descriptor beside its OID.
// The constructor validates the field's schema role; it grants no catalog access.
func NodeTreeType(d *Descriptor) NodeTreeField {
	if d == nil {
		return NodeTreeField{}
	}
	return NodeTreeField{kind: nodeTreeUnsigned, number: uint64(d.ID()), descriptor: d}
}
func NodeTreeBool(b bool) NodeTreeField {
	var n uint64
	if b {
		n = 1
	}
	return NodeTreeField{kind: nodeTreeBoolean, number: n}
}
func NodeTreeToken(s string) NodeTreeField {
	return NodeTreeField{kind: nodeTreeToken, text: s, number: 1}
}
func NodeTreeNullToken() NodeTreeField { return NodeTreeField{kind: nodeTreeToken} }
func NodeTreeChar(c byte) NodeTreeField {
	return NodeTreeField{kind: nodeTreeCharacter, number: uint64(c)}
}
func NodeTreeChild(n *NodeTreePayload) NodeTreeField {
	return NodeTreeField{kind: nodeTreeChild, node: n}
}
func NodeTreeLocation() NodeTreeField { return NodeTreeField{kind: nodeTreeLocation} }

// NodeTreeBoolOperator uses PostgreSQL's AND=0, OR=1, NOT=2 enumeration.
func NodeTreeBoolOperator(n uint8) NodeTreeField {
	return NodeTreeField{kind: nodeTreeBoolOp, number: uint64(n)}
}

type nodeTreeSchema struct {
	tag    string
	fields []string
	kinds  string
}

// This closed inventory follows REL_18_6 node declaration order. Locations are
// dedicated operands: ordinary nodeToString always emits -1 for ParseLoc.
var nodeTreeSchemas = [...]nodeTreeSchema{
	NodeTreeVar:                  nodeTreeSchemaOf("VAR", "varno:i varattno:i vartype:u vartypmod:i varcollid:u varnullingrels:n varlevelsup:u varreturningtype:i varnosyn:u varattnosyn:i location:l"),
	NodeTreeParam:                nodeTreeSchemaOf("PARAM", "paramkind:i paramid:i paramtype:u paramtypmod:i paramcollid:u location:l"),
	NodeTreeSQLValueFunction:     nodeTreeSchemaOf("SQLVALUEFUNCTION", "op:i type:u typmod:i location:l"),
	NodeTreeFuncExpr:             nodeTreeSchemaOf("FUNCEXPR", "funcid:u funcresulttype:u funcretset:b funcvariadic:b funcformat:i funccollid:u inputcollid:u args:n location:l"),
	NodeTreeOpExpr:               nodeTreeSchemaOf("OPEXPR", "opno:u opfuncid:u opresulttype:u opretset:b opcollid:u inputcollid:u args:n location:l"),
	NodeTreeDistinctExpr:         nodeTreeSchemaOf("DISTINCTEXPR", "opno:u opfuncid:u opresulttype:u opretset:b opcollid:u inputcollid:u args:n location:l"),
	NodeTreeNullIfExpr:           nodeTreeSchemaOf("NULLIFEXPR", "opno:u opfuncid:u opresulttype:u opretset:b opcollid:u inputcollid:u args:n location:l"),
	NodeTreeScalarArrayOpExpr:    nodeTreeSchemaOf("SCALARARRAYOPEXPR", "opno:u opfuncid:u hashfuncid:u negfuncid:u useOr:b inputcollid:u args:n location:l"),
	NodeTreeBoolExpr:             nodeTreeSchemaOf("BOOLEXPR", "boolop:B args:n location:l"),
	NodeTreeNullTest:             nodeTreeSchemaOf("NULLTEST", "arg:n nulltesttype:i argisrow:b location:l"),
	NodeTreeBooleanTest:          nodeTreeSchemaOf("BOOLEANTEST", "arg:n booltesttype:i location:l"),
	NodeTreeRelabelType:          nodeTreeSchemaOf("RELABELTYPE", "arg:n resulttype:u resulttypmod:i resultcollid:u relabelformat:i location:l"),
	NodeTreeCoerceViaIO:          nodeTreeSchemaOf("COERCEVIAIO", "arg:n resulttype:u resultcollid:u coerceformat:i location:l"),
	NodeTreeArrayCoerceExpr:      nodeTreeSchemaOf("ARRAYCOERCEEXPR", "arg:n elemexpr:n resulttype:u resulttypmod:i resultcollid:u coerceformat:i location:l"),
	NodeTreeCoerceToDomain:       nodeTreeSchemaOf("COERCETODOMAIN", "arg:n resulttype:u resulttypmod:i resultcollid:u coercionformat:i location:l"),
	NodeTreeCoerceToDomainValue:  nodeTreeSchemaOf("COERCETODOMAINVALUE", "typeId:u typeMod:i collation:u location:l"),
	NodeTreeCollateExpr:          nodeTreeSchemaOf("COLLATEEXPR", "arg:n collOid:u location:l"),
	NodeTreeArrayExpr:            nodeTreeSchemaOf("ARRAYEXPR", "array_typeid:u array_collid:u element_typeid:u elements:n multidims:b list_start:l list_end:l location:l"),
	NodeTreeRowExpr:              nodeTreeSchemaOf("ROWEXPR", "args:n row_typeid:u row_format:i colnames:n location:l"),
	NodeTreeFieldSelect:          nodeTreeSchemaOf("FIELDSELECT", "arg:n fieldnum:i resulttype:u resulttypmod:i resultcollid:u"),
	NodeTreeSubscriptingRef:      nodeTreeSchemaOf("SUBSCRIPTINGREF", "refcontainertype:u refelemtype:u refrestype:u reftypmod:i refcollid:u refupperindexpr:n reflowerindexpr:n refexpr:n refassgnexpr:n"),
	NodeTreeCaseExpr:             nodeTreeSchemaOf("CASEEXPR", "casetype:u casecollid:u arg:n args:n defresult:n location:l"),
	NodeTreeCaseWhen:             nodeTreeSchemaOf("CASEWHEN", "expr:n result:n location:l"),
	NodeTreeCaseTestExpr:         nodeTreeSchemaOf("CASETESTEXPR", "typeId:u typeMod:i collation:u"),
	NodeTreeCoalesceExpr:         nodeTreeSchemaOf("COALESCEEXPR", "coalescetype:u coalescecollid:u args:n location:l"),
	NodeTreeMinMaxExpr:           nodeTreeSchemaOf("MINMAXEXPR", "minmaxtype:u minmaxcollid:u inputcollid:u op:i args:n location:l"),
	NodeTreeRowCompareExpr:       nodeTreeSchemaOf("ROWCOMPAREEXPR", "cmptype:i opnos:n opfamilies:n inputcollids:n largs:n rargs:n"),
	NodeTreeSubLink:              nodeTreeSchemaOf("SUBLINK", "subLinkType:i subLinkId:i testexpr:n operName:n subselect:n location:l"),
	NodeTreeTargetEntry:          nodeTreeSchemaOf("TARGETENTRY", "expr:n resno:i resname:t ressortgroupref:u resorigtbl:u resorigcol:i resjunk:b"),
	NodeTreeFromExpr:             nodeTreeSchemaOf("FROMEXPR", "fromlist:n quals:n"),
	NodeTreeRangeTblRef:          nodeTreeSchemaOf("RANGETBLREF", "rtindex:i"),
	NodeTreeAlias:                nodeTreeSchemaOf("ALIAS", "aliasname:t colnames:n"),
	NodeTreeSortGroupClause:      nodeTreeSchemaOf("SORTGROUPCLAUSE", "tleSortGroupRef:u eqop:u sortop:u reverse_sort:b nulls_first:b hashable:b"),
	NodeTreeGroupingFunc:         nodeTreeSchemaOf("GROUPINGFUNC", "args:n refs:n cols:n agglevelsup:u location:l"),
	NodeTreeGroupingSet:          nodeTreeSchemaOf("GROUPINGSET", "kind:i content:n location:l"),
	NodeTreeQuery:                nodeTreeSchemaOf("QUERY", "commandType:i querySource:i canSetTag:b utilityStmt:n resultRelation:i hasAggs:b hasWindowFuncs:b hasTargetSRFs:b hasSubLinks:b hasDistinctOn:b hasRecursive:b hasModifyingCTE:b hasForUpdate:b hasRowSecurity:b hasGroupRTE:b isReturn:b cteList:n rtable:n rteperminfos:n jointree:n mergeActionList:n mergeTargetRelation:i mergeJoinCondition:n targetList:n override:i onConflict:n returningOldAlias:t returningNewAlias:t returningList:n groupClause:n groupDistinct:b groupingSets:n havingQual:n windowClause:n distinctClause:n sortClause:n limitOffset:n limitCount:n limitOption:i rowMarks:n setOperations:n constraintDeps:n withCheckOptions:n stmt_location:l stmt_len:l"),
	NodeTreePartitionBoundSpec:   nodeTreeSchemaOf("PARTITIONBOUNDSPEC", "strategy:c is_default:b modulus:i remainder:i listdatums:n lowerdatums:n upperdatums:n location:l"),
	NodeTreePartitionRangeDatum:  nodeTreeSchemaOf("PARTITIONRANGEDATUM", "kind:i value:n location:l"),
	NodeTreeAggref:               nodeTreeSchemaOf("AGGREF", "aggfnoid:u aggtype:u aggcollid:u inputcollid:u aggtranstype:u aggargtypes:n aggdirectargs:n args:n aggorder:n aggdistinct:n aggfilter:n aggstar:b aggvariadic:b aggkind:c aggpresorted:b agglevelsup:u aggsplit:i aggno:i aggtransno:i location:l"),
	NodeTreeWindowFunc:           nodeTreeSchemaOf("WINDOWFUNC", "winfnoid:u wintype:u wincollid:u inputcollid:u args:n aggfilter:n runCondition:n winref:u winstar:b winagg:b location:l"),
	NodeTreeNamedArgExpr:         nodeTreeSchemaOf("NAMEDARGEXPR", "arg:n name:t argnumber:i location:l"),
	NodeTreeMergeSupportFunc:     nodeTreeSchemaOf("MERGESUPPORTFUNC", "msftype:u msfcollid:u location:l"),
	NodeTreeFieldStore:           nodeTreeSchemaOf("FIELDSTORE", "arg:n newvals:n fieldnums:n resulttype:u"),
	NodeTreeXmlExpr:              nodeTreeSchemaOf("XMLEXPR", "op:i name:t named_args:n arg_names:n args:n xmloption:i indent:b type:u typmod:i location:l"),
	NodeTreeJsonFormat:           nodeTreeSchemaOf("JSONFORMAT", "format_type:i encoding:i location:l"),
	NodeTreeJsonReturning:        nodeTreeSchemaOf("JSONRETURNING", "format:n typid:u typmod:i"),
	NodeTreeJsonValueExpr:        nodeTreeSchemaOf("JSONVALUEEXPR", "raw_expr:n formatted_expr:n format:n"),
	NodeTreeJsonConstructorExpr:  nodeTreeSchemaOf("JSONCONSTRUCTOREXPR", "type:i args:n func:n coercion:n returning:n absent_on_null:b unique:b location:l"),
	NodeTreeJsonIsPredicate:      nodeTreeSchemaOf("JSONISPREDICATE", "expr:n format:n item_type:i unique_keys:b location:l"),
	NodeTreeJsonBehavior:         nodeTreeSchemaOf("JSONBEHAVIOR", "btype:i expr:n coerce:b location:l"),
	NodeTreeJsonExpr:             nodeTreeSchemaOf("JSONEXPR", "op:i column_name:t formatted_expr:n format:n path_spec:n returning:n passing_names:n passing_values:n on_empty:n on_error:n use_io_coercion:b use_json_coercion:b wrapper:i omit_quotes:b collation:u location:l"),
	NodeTreeJsonTablePath:        nodeTreeSchemaOf("JSONTABLEPATH", "value:n name:t"),
	NodeTreeJsonTablePathScan:    nodeTreeSchemaOf("JSONTABLEPATHSCAN", "path:n errorOnError:b child:n colMin:i colMax:i"),
	NodeTreeJsonTableSiblingJoin: nodeTreeSchemaOf("JSONTABLESIBLINGJOIN", "lplan:n rplan:n"),
	NodeTreeMergeAction:          nodeTreeSchemaOf("MERGEACTION", "matchKind:i commandType:i override:i qual:n targetList:n updateColnos:n"),
	NodeTreeSetToDefault:         nodeTreeSchemaOf("SETTODEFAULT", "typeId:u typeMod:i collation:u location:l"),
	NodeTreeNextValueExpr:        nodeTreeSchemaOf("NEXTVALUEEXPR", "seqid:u typeId:u"),
	NodeTreeInferenceElem:        nodeTreeSchemaOf("INFERENCEELEM", "expr:n infercollid:u inferopclass:u"),
	NodeTreeReturningExpr:        nodeTreeSchemaOf("RETURNINGEXPR", "retlevelsup:i retold:b retexpr:n"),
	NodeTreeOnConflictExpr:       nodeTreeSchemaOf("ONCONFLICTEXPR", "action:i arbiterElems:n arbiterWhere:n constraint:u onConflictSet:n onConflictWhere:n exclRelIndex:i exclRelTlist:n"),
	NodeTreeJoinExpr:             nodeTreeSchemaOf("JOINEXPR", "jointype:i isNatural:b larg:n rarg:n usingClause:n join_using_alias:n quals:n alias:n rtindex:i"),
	NodeTreeWindowClause:         nodeTreeSchemaOf("WINDOWCLAUSE", "name:t refname:t partitionClause:n orderClause:n frameOptions:i startOffset:n endOffset:n startInRangeFunc:u endInRangeFunc:u inRangeColl:u inRangeAsc:b inRangeNullsFirst:b winref:u copiedOrder:b"),
	NodeTreeRowMarkClause:        nodeTreeSchemaOf("ROWMARKCLAUSE", "rti:u strength:i waitPolicy:i pushedDown:b"),
	NodeTreeCommonTableExpr:      nodeTreeSchemaOf("COMMONTABLEEXPR", "ctename:t aliascolnames:n ctematerialized:i ctequery:n search_clause:n cycle_clause:n location:l cterecursive:b cterefcount:i ctecolnames:n ctecoltypes:n ctecoltypmods:n ctecolcollations:n"),
	NodeTreeCTESearchClause:      nodeTreeSchemaOf("CTESEARCHCLAUSE", "search_col_list:n search_breadth_first:b search_seq_column:t location:l"),
	NodeTreeCTECycleClause:       nodeTreeSchemaOf("CTECYCLECLAUSE", "cycle_col_list:n cycle_mark_column:t cycle_mark_value:n cycle_mark_default:n cycle_path_column:t location:l cycle_mark_type:u cycle_mark_typmod:i cycle_mark_collation:u cycle_mark_neop:u"),
	NodeTreeSetOperationStmt:     nodeTreeSchemaOf("SETOPERATIONSTMT", "op:i all:b larg:n rarg:n colTypes:n colTypmods:n colCollations:n groupClauses:n"),
	NodeTreeRelationRTE:          nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i relid:u inh:b relkind:c rellockmode:i perminfoindex:u tablesample:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeSubqueryRTE:          nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i subquery:n security_barrier:b relid:u inh:b relkind:c rellockmode:i perminfoindex:u lateral:b inFromCl:b securityQuals:n"),
	NodeTreeJoinRTE:              nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i jointype:i joinmergedcols:i joinaliasvars:n joinleftcols:n joinrightcols:n join_using_alias:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeFunctionRTE:          nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i functions:n funcordinality:b lateral:b inFromCl:b securityQuals:n"),
	NodeTreeTableFuncRTE:         nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i tablefunc:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeValuesRTE:            nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i values_lists:n coltypes:n coltypmods:n colcollations:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeCTERTE:               nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i ctename:t ctelevelsup:u self_reference:b coltypes:n coltypmods:n colcollations:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeGroupRTE:             nodeTreeSchemaOf("RANGETBLENTRY", "alias:n eref:n rtekind:i groupexprs:n lateral:b inFromCl:b securityQuals:n"),
	NodeTreeRTEPermissionInfo:    nodeTreeSchemaOf("RTEPERMISSIONINFO", "relid:u inh:b requiredPerms:u checkAsUser:u selectedCols:n insertedCols:n updatedCols:n"),
	NodeTreeRangeTblFunction:     nodeTreeSchemaOf("RANGETBLFUNCTION", "funcexpr:n funccolcount:i funccolnames:n funccoltypes:n funccoltypmods:n funccolcollations:n funcparams:n"),
	NodeTreeTableFunc:            nodeTreeSchemaOf("TABLEFUNC", "functype:i ns_uris:n ns_names:n docexpr:n rowexpr:n colnames:n coltypes:n coltypmods:n colcollations:n colexprs:n coldefexprs:n colvalexprs:n passingvalexprs:n notnulls:n plan:n ordinalitycol:i location:l"),
	NodeTreeWithCheckOption:      nodeTreeSchemaOf("WITHCHECKOPTION", "kind:i relname:t polname:t qual:n cascaded:b"),
	NodeTreeCurrentOfExpr:        nodeTreeSchemaOf("CURRENTOFEXPR", "cvarno:i cursor_name:t cursor_param:i"),
	NodeTreeTableSampleClause:    nodeTreeSchemaOf("TABLESAMPLECLAUSE", "tsmhandler:u args:n repeatable:n"),
}

func nodeTreeSchemaOf(tag, specification string) nodeTreeSchema {
	fields := strings.Fields(specification)
	kinds := make([]byte, len(fields))
	for i, field := range fields {
		kinds[i] = field[len(field)-1]
		fields[i] = field[:len(field)-2]
	}
	return nodeTreeSchema{tag: tag, fields: fields, kinds: string(kinds)}
}

type nodeTreeForm uint8

const (
	nodeTreeRecord nodeTreeForm = iota + 1
	nodeTreeList
	nodeTreeIntList
	nodeTreeOidList
	nodeTreeBitmap
	nodeTreeString
	nodeTreeConst
	nodeTreeAbsent
)

// NodeTreePayload is checked, immutable release metadata. Construction copies
// all slice backing. A nil child is the released <> node/list, not SQL NULL.
// No context, live catalog, executable expression, or serialized cache is held.
type NodeTreePayload struct {
	form        nodeTreeForm
	kind        NodeTreeKind
	fields      []NodeTreeField
	children    []*NodeTreePayload
	numbers     []int64
	descriptors []*Descriptor
	text        string
	constant    *nodeTreeConstant
}

var errNodeTreeShape = errors.New("invalid PostgreSQL node-tree shape")

func NewNodeTreeNode(kind NodeTreeKind, fields ...NodeTreeField) (*NodeTreePayload, error) {
	if kind == 0 || int(kind) >= len(nodeTreeSchemas) {
		return nil, errNodeTreeShape
	}
	schema := &nodeTreeSchemas[kind]
	if len(fields) != len(schema.fields) {
		return nil, fmt.Errorf("%w: %s arity", errNodeTreeShape, schema.tag)
	}
	for i, field := range fields {
		if byte(field.kind) != schema.kinds[i] {
			return nil, fmt.Errorf("%w: %s.%s kind", errNodeTreeShape, schema.tag, schema.fields[i])
		}
		if field.kind == nodeTreeUnsigned && nodeTreeIdentityRole(kind, schema.fields[i]) != 0 && field.number > uint64(^uint32(0)) {
			return nil, errNodeTreeShape
		}
		if field.descriptor != nil && (field.kind != nodeTreeUnsigned || nodeTreeIdentityRole(kind, schema.fields[i]) != NodeTreeIdentityType || field.number != uint64(field.descriptor.ID())) {
			return nil, errNodeTreeShape
		}
		if field.kind == nodeTreeToken && (!utf8.ValidString(field.text) || strings.IndexByte(field.text, 0) >= 0) {
			return nil, errNodeTreeShape
		}
		if field.kind == nodeTreeCharacter && field.number > 127 {
			return nil, errNodeTreeShape
		}
		if field.kind == nodeTreeBoolOp && field.number > 2 {
			return nil, errNodeTreeShape
		}
		if field.kind == nodeTreeChild && field.node != nil && field.node.form == 0 {
			return nil, errNodeTreeShape
		}
		if field.kind == nodeTreeChild && field.node != nil && len(field.node.descriptors) != 0 && nodeTreeIdentityRole(kind, schema.fields[i]) != NodeTreeIdentityType {
			return nil, errNodeTreeShape
		}
	}
	if err := validateNodeTreeFields(kind, fields); err != nil {
		return nil, err
	}
	return &NodeTreePayload{form: nodeTreeRecord, kind: kind, fields: slices.Clone(fields)}, nil
}

// NewNodeTreeEmpty represents a genuine released absent node/list. Unlike a
// missing capability, its nonnil checked handle can be attached to a datum.
func NewNodeTreeEmpty() *NodeTreePayload { return &NodeTreePayload{form: nodeTreeAbsent} }

func NewNodeTreeList(children ...*NodeTreePayload) (*NodeTreePayload, error) {
	if len(children) == 0 {
		return NewNodeTreeEmpty(), nil
	}
	for _, child := range children {
		if child != nil && child.form == 0 {
			return nil, errNodeTreeShape
		}
	}
	return &NodeTreePayload{form: nodeTreeList, children: slices.Clone(children)}, nil
}
func NewNodeTreeIntList(numbers ...int32) *NodeTreePayload {
	if len(numbers) == 0 {
		return nil
	}
	owned := make([]int64, len(numbers))
	for i, n := range numbers {
		owned[i] = int64(n)
	}
	return &NodeTreePayload{form: nodeTreeIntList, numbers: owned}
}
func NewNodeTreeOidList(numbers ...uint32) *NodeTreePayload {
	if len(numbers) == 0 {
		return nil
	}
	owned := make([]int64, len(numbers))
	for i, n := range numbers {
		owned[i] = int64(n)
	}
	return &NodeTreePayload{form: nodeTreeOidList, numbers: owned}
}

// NewNodeTreeTypeList owns the descriptors for a schema-declared OID type list.
func NewNodeTreeTypeList(types ...*Descriptor) (*NodeTreePayload, error) {
	if len(types) == 0 {
		return nil, nil
	}
	numbers := make([]int64, len(types))
	for i, typ := range types {
		if typ == nil {
			return nil, errNodeTreeShape
		}
		numbers[i] = int64(typ.ID())
	}
	return &NodeTreePayload{form: nodeTreeOidList, numbers: numbers, descriptors: slices.Clone(types)}, nil
}
func NewNodeTreeBitmap(numbers ...uint32) *NodeTreePayload {
	owned := make([]int64, len(numbers))
	for i, n := range numbers {
		owned[i] = int64(n)
	}
	slices.Sort(owned)
	return &NodeTreePayload{form: nodeTreeBitmap, numbers: slices.Compact(owned)}
}
func NewNodeTreeString(text string) (*NodeTreePayload, error) {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, errNodeTreeShape
	}
	return &NodeTreePayload{form: nodeTreeString, text: text}, nil
}

// PayloadSize traverses retained fields directly, including on the first call.
// It does not serialize, allocate, evaluate, bind, or consult an owner.
func (p *NodeTreePayload) PayloadSize(ctx context.Context) (uint64, error) {
	w := nodeTreeWriter{ctx: ctx}
	if err := w.node(p); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return w.count, nil
}
func (p *NodeTreePayload) AppendPayload(ctx context.Context, dst []byte) ([]byte, error) {
	w := nodeTreeWriter{ctx: ctx, bytes: dst, emit: true}
	if err := w.node(p); err != nil {
		return dst, err
	}
	if err := ctx.Err(); err != nil {
		return dst, err
	}
	return w.bytes, nil
}
