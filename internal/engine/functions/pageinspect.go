package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

var pageinspectNames = [...]string{
	"brin_page_type", "brin_metapage_info", "brin_revmap_data", "brin_page_items",
	"bt_page_items", "fsm_page_contents", "gin_metapage_info", "gin_page_opaque_info", "gin_leafpage_items",
	"page_header", "page_checksum", "hash_page_type", "hash_page_stats", "hash_page_items", "hash_metapage_info",
	"heap_page_items", "heap_tuple_infomask_flags", "tuple_data_split", "heap_page_item_attrs",
	"gist_page_opaque_info", "gist_page_items_bytea", "gist_page_items",
}

type Pageinspect struct {
	expr.Info
	Args   []expr.Expr
	Slots  [6]uint8
	Member string
}

func pageinspectFormals(member string, arity int) ([]string, []sqltype.ID) {
	if member == "tuple_data_split" {
		if arity == 6 {
			return []string{"rel_oid", "t_data", "t_infomask", "t_infomask2", "t_bits", "do_detoast"}, []sqltype.ID{
				sqltype.Oid,
				sqltype.Bytea,
				sqltype.Int4,
				sqltype.Int4,
				sqltype.Text,
				sqltype.Bool,
			}
		}
		return []string{"rel_oid", "t_data", "t_infomask", "t_infomask2", "t_bits"}, []sqltype.ID{
			sqltype.Oid,
			sqltype.Bytea,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Text,
		}
	}
	if member == "heap_page_item_attrs" {
		if arity == 3 {
			return []string{"page", "rel_oid", "do_detoast"}, []sqltype.ID{sqltype.Bytea, sqltype.Regclass, sqltype.Bool}
		}
		return []string{"page", "rel_oid"}, []sqltype.ID{sqltype.Bytea, sqltype.Regclass}
	}
	if member == "brin_page_items" || member == "gist_page_items" {
		return []string{"page", "index_oid"}, []sqltype.ID{sqltype.Bytea, sqltype.Regclass}
	}
	if member == "page_checksum" {
		return []string{"page", "blkno"}, []sqltype.ID{sqltype.Bytea, sqltype.Int8}
	}
	if member == "heap_tuple_infomask_flags" {
		return []string{"t_infomask", "t_infomask2"}, []sqltype.ID{sqltype.Int4, sqltype.Int4}
	}
	return []string{"page"}, []sqltype.ID{sqltype.Bytea}
}
func bindPageinspect(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	operands := make([]Argument, len(raw.Args))
	for i, child := range raw.Args {
		v, err := b.AnalyzeArgument(child, AnalysisRequest{Intent: ComparisonArgument})
		if err != nil {
			return nil, err
		}
		operands[i] = v
	}
	if err := ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	member := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	labels, types := pageinspectFormals(member, len(raw.Args))
	signature := "17"
	if member == "brin_page_items" || member == "gist_page_items" {
		signature = "17,2205"
	}
	if member == "page_checksum" {
		signature = "17,20"
	}
	if member == "heap_tuple_infomask_flags" {
		signature = "23,23"
	}
	if member == "tuple_data_split" {
		signature = "26,17,23,23,25"
		if len(raw.Args) == 6 {
			signature = "26,17,23,23,25,16"
		}
	}
	if member == "heap_page_item_attrs" {
		signature = "17,2205"
		if len(raw.Args) == 3 {
			signature = "17,2205,16"
		}
	}
	routine, err := b.InstalledRoutine(raw.Name, PageinspectExtension, signature)
	if err != nil {
		return nil, err
	}
	slots, valid := namedSlots(raw, labels, len(labels))
	if !valid || len(operands) != len(types) || routine == nil || raw.ResolutionOnly || raw.Variadic {
		return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
	}
	if err := routine.Validate(); err != nil {
		return nil, err
	}
	if err := CallDecorationError(raw); err != nil {
		return nil, err
	}
	if raw.Star {
		return nil, expr.ErrorAt("42809", member+"(*) specified, but "+member+" is not an aggregate function", raw.Pos)
	}
	call := Pageinspect{Member: member, Args: make([]expr.Expr, len(operands))}
	properties := expr.Properties{Volatility: expr.Volatile, StageDependent: true}
	for i, operand := range operands {
		formal := slots[i]
		target := b.Type(types[formal]).Usage()
		if operand.Usage.Type != nil {
			if _, err := sqltype.PlanCoercion(operand.Usage, target, sqltype.Implicit); err != nil {
				return nil, b.SignatureError(raw.Name, raw.Pos, installedArgumentNames(b, raw, operands))
			}
		}
		child, err := b.CoerceArgument(operand, CoercionRequest{Intent: DirectFormalArgument, Target: target})
		if err != nil {
			return nil, err
		}
		call.Args[i] = child
		call.Slots[i] = uint8(formal)
		properties = expr.MergeProperties(properties, child.Properties())
	}
	usage := b.Type(sqltype.Text).Usage()
	names := []string(nil)
	ids := []sqltype.ID(nil)
	switch member {
	case "tuple_data_split":
		usage = b.Type(1001).Usage()
	case "heap_page_item_attrs":
		names = []string{
			"lp",
			"lp_off",
			"lp_flags",
			"lp_len",
			"t_xmin",
			"t_xmax",
			"t_field3",
			"t_ctid",
			"t_infomask2",
			"t_infomask",
			"t_hoff",
			"t_bits",
			"t_oid",
			"t_attrs",
		}
		ids = []sqltype.ID{
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Xid,
			sqltype.Xid,
			sqltype.Int4,
			sqltype.Tid,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Int2,
			sqltype.Text,
			sqltype.Oid,
			1001,
		}
	case "brin_revmap_data":
		usage = b.Type(sqltype.Tid).Usage()
	case "brin_metapage_info":
		names = []string{"magic", "version", "pagesperrange", "lastrevmappage"}
		ids = []sqltype.ID{sqltype.Text, sqltype.Int4, sqltype.Int4, sqltype.Int8}
	case "brin_page_items":
		names = []string{"itemoffset", "blknum", "attnum", "allnulls", "hasnulls", "placeholder", "empty", "value"}
		ids = []sqltype.ID{sqltype.Int4, sqltype.Int8, sqltype.Int4, sqltype.Bool, sqltype.Bool, sqltype.Bool, sqltype.Bool, sqltype.Text}
	case "bt_page_items":
		names = []string{"itemoffset", "ctid", "itemlen", "nulls", "vars", "data", "dead", "htid", "tids"}
		ids = []sqltype.ID{sqltype.Int2, sqltype.Tid, sqltype.Int2, sqltype.Bool, sqltype.Bool, sqltype.Text, sqltype.Bool, sqltype.Tid, 1010}
	case "gin_metapage_info":
		names = []string{
			"pending_head",
			"pending_tail",
			"tail_free_size",
			"n_pending_pages",
			"n_pending_tuples",
			"n_total_pages",
			"n_entry_pages",
			"n_data_pages",
			"n_entries",
			"version",
		}
		ids = []sqltype.ID{sqltype.Int8, sqltype.Int8, sqltype.Int4, sqltype.Int8, sqltype.Int8, sqltype.Int8, sqltype.Int8, sqltype.Int8, sqltype.Int8, sqltype.Int4}
	case "gin_page_opaque_info":
		names = []string{"rightlink", "maxoff", "flags"}
		ids = []sqltype.ID{sqltype.Int8, sqltype.Int4, 1009}
	case "gin_leafpage_items":
		names = []string{"first_tid", "nbytes", "tids"}
		ids = []sqltype.ID{sqltype.Tid, sqltype.Int2, 1010}
	case "gist_page_opaque_info":
		names = []string{"lsn", "nsn", "rightlink", "flags"}
		ids = []sqltype.ID{sqltype.PgLSN, sqltype.PgLSN, sqltype.Int8, 1009}
	case "gist_page_items_bytea", "gist_page_items":
		names = []string{"itemoffset", "ctid", "itemlen", "dead", "key_data"}
		ids = []sqltype.ID{sqltype.Int2, sqltype.Tid, sqltype.Int2, sqltype.Bool, sqltype.Bytea}
		if member == "gist_page_items" {
			names[4], ids[4] = "keys", sqltype.Text
		}
	case "page_header":
		names = []string{"lsn", "checksum", "flags", "lower", "upper", "special", "pagesize", "version", "prune_xid"}
		ids = []sqltype.ID{sqltype.PgLSN, sqltype.Int2, sqltype.Int2, sqltype.Int4, sqltype.Int4, sqltype.Int4, sqltype.Int4, sqltype.Int2, sqltype.Xid}
	case "page_checksum":
		usage = b.Type(sqltype.Int2).Usage()
	case "hash_page_stats":
		names = []string{"live_items", "dead_items", "page_size", "free_size", "hasho_prevblkno", "hasho_nextblkno", "hasho_bucket", "hasho_flag", "hasho_page_id"}
		ids = []sqltype.ID{sqltype.Int4, sqltype.Int4, sqltype.Int4, sqltype.Int4, sqltype.Int8, sqltype.Int8, sqltype.Int8, sqltype.Int4, sqltype.Int4}
	case "hash_page_items":
		names = []string{"itemoffset", "ctid", "data"}
		ids = []sqltype.ID{sqltype.Int4, sqltype.Tid, sqltype.Int8}
	case "hash_metapage_info":
		names = []string{
			"magic",
			"version",
			"ntuples",
			"ffactor",
			"bsize",
			"bmsize",
			"bmshift",
			"maxbucket",
			"highmask",
			"lowmask",
			"ovflpoint",
			"firstfree",
			"nmaps",
			"procid",
			"spares",
			"mapp",
		}
		ids = []sqltype.ID{
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Float8,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Int8,
			sqltype.Oid,
			1016,
			1016,
		}
	case "heap_page_items":
		names = []string{
			"lp",
			"lp_off",
			"lp_flags",
			"lp_len",
			"t_xmin",
			"t_xmax",
			"t_field3",
			"t_ctid",
			"t_infomask2",
			"t_infomask",
			"t_hoff",
			"t_bits",
			"t_oid",
			"t_data",
		}
		ids = []sqltype.ID{
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Int2,
			sqltype.Xid,
			sqltype.Xid,
			sqltype.Int4,
			sqltype.Tid,
			sqltype.Int4,
			sqltype.Int4,
			sqltype.Int2,
			sqltype.Text,
			sqltype.Oid,
			sqltype.Bytea,
		}
	case "heap_tuple_infomask_flags":
		names = []string{"raw_flags", "combined_flags"}
		ids = []sqltype.ID{1009, 1009}
	}
	if names != nil {
		members := make([]sqltype.CompositeMember, len(names))
		for i, name := range names {
			members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: name, Usage: b.Type(ids[i]).Usage()}
		}
		shape, err := sqltype.RecordShape(members)
		if err != nil {
			return nil, err
		}
		usage = shape.Usage()
	}
	call.Info = b.Info(usage, raw.Pos, properties)
	return routine.Attach(call)
}
func namedPageinspect(b callTypeContext, raw parser.FunctionExpr, args []Argument, declared []sqltype.Usage) ([]sqltype.Usage, []sqltype.Usage, bool) {
	labels, types := pageinspectFormals(raw.Name.Parts[len(raw.Name.Parts)-1].Text, len(args))
	slots, ok := namedSlots(raw, labels, len(labels))
	if !ok || raw.Variadic || len(args) != len(types) || !declaredTypes(declared, types) {
		return nil, nil, false
	}
	return namedInputs(b, args, declared, slots[:len(args)])
}
func (n Pageinspect) Eval(expr.Context) (sqltype.Value, error) {
	return sqltype.Value{}, fmt.Errorf("stuntgres: pageinspect requires installed invocation authority")
}
func (n Pageinspect) Children() []expr.Expr { return n.Args }

// ValidateArguments checks immutable operands without rebuilding or copying them.
func (n Pageinspect) ValidateArguments(children []expr.Expr) error {
	count := 1
	switch n.Member {
	case "brin_page_type",
		"brin_metapage_info",
		"brin_revmap_data",
		"bt_page_items",
		"fsm_page_contents",
		"gin_metapage_info",
		"gin_page_opaque_info",
		"gin_leafpage_items",
		"gist_page_opaque_info",
		"gist_page_items_bytea",
		"page_header",
		"heap_page_items",
		"hash_page_type",
		"hash_page_stats",
		"hash_page_items",
		"hash_metapage_info":
	case "brin_page_items", "gist_page_items", "page_checksum", "heap_tuple_infomask_flags":
		count = 2
	case "tuple_data_split":
		count = 5
		if len(children) == 6 {
			count = 6
		}
	case "heap_page_item_attrs":
		count = 2
		if len(children) == 3 {
			count = 3
		}
	default:
		return fmt.Errorf("stuntgres: invalid pageinspect member")
	}
	if len(children) != count {
		return fmt.Errorf("stuntgres: invalid pageinspect arguments")
	}
	seen := uint8(0)
	for i, child := range children {
		slot := n.Slots[i]
		if int(slot) >= count || seen&(1<<slot) != 0 || child == nil || child.ResultUsage().Type == nil {
			return fmt.Errorf("stuntgres: invalid pageinspect argument")
		}
		expected := sqltype.Bytea
		switch n.Member {
		case "tuple_data_split":
			switch slot {
			case 0:
				expected = sqltype.Oid
			case 2, 3:
				expected = sqltype.Int4
			case 4:
				expected = sqltype.Text
			case 5:
				expected = sqltype.Bool
			}
		case "heap_page_item_attrs":
			if slot == 1 {
				expected = sqltype.Regclass
			}
			if slot == 2 {
				expected = sqltype.Bool
			}
		case "heap_tuple_infomask_flags":
			expected = sqltype.Int4
		default:
			if slot == 1 {
				expected = sqltype.Regclass
				if n.Member == "page_checksum" {
					expected = sqltype.Int8
				}
			}
		}
		if child.ResultUsage().Type.BaseType().ID() != expected {
			return fmt.Errorf("stuntgres: invalid pageinspect argument")
		}
		seen |= 1 << slot
	}
	return nil
}
func (n Pageinspect) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	if err := n.ValidateArguments(children); err != nil {
		return nil, err
	}
	n.Info = info
	n.Args = append([]expr.Expr(nil), children...)
	return n, nil
}
func (Pageinspect) IntrinsicVolatility() expr.Volatility { return expr.Volatile }
func (Pageinspect) PlanningFold() expr.Fold              { return expr.FoldNever }
func (Pageinspect) PreflightFold() expr.Preflight        { return expr.PreflightChildren }
func (n Pageinspect) Written(kind expr.WrittenKind) (expr.WrittenOperands, bool, error) {
	return expr.WrittenOperands{Args: n.Args, Count: len(n.Args)}, kind == expr.WrittenFunction, nil
}
func (n Pageinspect) SourceAllowed() (bool, bool) {
	return true, n.Member == "brin_page_items" ||
		n.Member == "brin_revmap_data" ||
		n.Member == "bt_page_items" ||
		n.Member == "gin_leafpage_items" ||
		n.Member == "gist_page_items_bytea" ||
		n.Member == "gist_page_items" ||
		n.Member == "hash_page_items" ||
		n.Member == "heap_page_items" ||
		n.Member == "heap_page_item_attrs"
}
func (n Pageinspect) ScalarSourceOutName() string {
	if n.Member == "fsm_page_contents" || n.Member == "tuple_data_split" {
		return ""
	}
	if n.Member == "brin_revmap_data" {
		return "pages"
	}
	return n.Member
}
