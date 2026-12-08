package extension

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// sameDeclarationBody accepts only the capture of this member's private
// canonical declaration, or no body for a member that declares none.
func sameDeclarationBody(body, canonical sqltype.StructuralTree) bool {
	if canonical == nil {
		return body == nil
	}
	return proc.IsRoutineDeclarationCapture(body, canonical)
}

func newInstalledDeclarationCapture(ctx context.Context, read catalog.Read) *installedDeclarationCapture {
	return &installedDeclarationCapture{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: ctx, read: read}
}

// kernel returns the OID of an installed callee.
func (c *installedDeclarationCapture) kernel(members []ids.ObjectAddress, slot int) uint32 {
	if slot < 0 || slot >= len(members) || members[slot].ObjectID == 0 {
		c.failure = InvalidProviderDescriptor()
		return 0
	}
	return uint32(members[slot].ObjectID)
}

func captureXML2Declaration(ctx context.Context, read catalog.Read, members []ids.ObjectAddress, slot int) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := newInstalledDeclarationCapture(ctx, read)
	kernel := functions.XML2Members[slot].Kernel
	formal := func(n int) *sqltype.NodeTreePayload { return c.Param(n, 25, 100) }
	text := func(value string) *sqltype.NodeTreePayload { return c.literal(sqltype.Text, value) }
	args := []*sqltype.NodeTreePayload{formal(1), formal(2)}
	switch slot {
	case 6:
		args = append(args, text(""), formal(3))
	case 7:
		args = append(args, text(""), text(""))
	case 9:
		args = append(args, text(","))
	default:
		return nil, InvalidProviderDescriptor()
	}
	callee := c.kernel(members, kernel)
	return c.finish(xml2Bodies[slot], c.Return(c.Function(callee, 25, 100, 100, 0, false, args...), false))
}

func capturePgFreespaceDeclaration(ctx context.Context, read catalog.Read, members []ids.ObjectAddress) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := newInstalledDeclarationCapture(ctx, read)
	relation := func() *sqltype.NodeTreePayload { return c.Param(1, 2205, 0) }
	number := func(value string) *sqltype.NodeTreePayload { return c.literal(sqltype.Int8, value) }
	setting := c.call(2077, 25, 100, 100, c.literal(sqltype.Text, "block_size"))
	blocks := c.Operator(687, 466, 20, 0, 0, c.call(2325, 20, 0, 0, relation()),
		c.Node(sqltype.NodeTreeCoerceViaIO, sqltype.NodeTreeChild(setting), c.TypeField(20), sqltype.NodeTreeUint(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeLocation()))
	series := c.Function(1069, 20, 0, 0, 0, true, number("0"), c.Operator(685, 464, 20, 0, 0, blocks, number("1")))
	block := func() *sqltype.NodeTreePayload { return c.Var(1, 1, 20, 0, 0) }
	callee := c.kernel(members, 0)
	query := c.Query(proc.DeclarationQuery{
		RTable: c.List(c.FunctionRelation("", "blkno", []string{"blkno"}, series)),
		From:   c.List(c.Reference(1)),
		Targets: c.List(
			c.Target(block(), 1, "blkno", 0, 0, 0, false),
			c.Target(c.Function(callee, 21, 0, 0, 0, false, relation(), block()), 2, "avail", 0, 0, 0, false),
		),
	})
	return c.finish(pgFreespaceBody, c.List(c.List(query)))
}

// capturePageinspectDeclaration seals heap_page_item_attrs: the three-argument
// body reads heap_page_items and splits tuples, the two-argument body calls it.
func capturePageinspectDeclaration(ctx context.Context, read catalog.Read, members []ids.ObjectAddress, slot int) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := newInstalledDeclarationCapture(ctx, read)
	columns := []string{
		"lp", "lp_off", "lp_flags", "lp_len", "t_xmin", "t_xmax", "t_field3", "t_ctid",
		"t_infomask2", "t_infomask", "t_hoff", "t_bits", "t_oid", "t_data",
	}
	types := []uint32{21, 21, 21, 21, 28, 28, 23, 27, 23, 23, 21, 25, 26, 17}
	v := func(n int) *sqltype.NodeTreePayload {
		collation := uint32(0)
		if types[n-1] == 25 {
			collation = 100
		}
		return c.Var(1, n, types[n-1], collation, 0)
	}
	page, relation := c.Param(1, 17, 0), c.Param(2, 2205, 0)
	var source, attributes *sqltype.NodeTreePayload
	name := "heap_page_items"
	switch slot {
	case 19:
		source = c.Function(c.kernel(members, 15), 2249, 0, 0, 0, true, page)
		split := c.kernel(members, 18)
		attributes = c.Function(split, 1001, 0, 100, 0, false, c.Relabel(relation, 26, 0, 1), v(14), v(10), v(9), v(12), c.Param(3, 16, 0))
	case 20:
		name, columns[13], types[13] = "heap_page_item_attrs", "t_attrs", 1001
		source = c.Function(c.kernel(members, 19), 2249, 0, 0, 0, true, page, relation, c.literal(sqltype.Bool, "false"))
		attributes = v(14)
	default:
		return nil, InvalidProviderDescriptor()
	}
	targets := make([]*sqltype.NodeTreePayload, 0, len(columns))
	for i, column := range columns[:13] {
		targets = append(targets, c.Target(v(i+1), i+1, column, 0, 0, 0, false))
	}
	targets = append(targets, c.Target(attributes, 14, "t_attrs", 0, 0, 0, false))
	query := c.Query(proc.DeclarationQuery{
		RTable:  c.List(c.FunctionRelation(name, "", columns, source)),
		From:    c.List(c.Reference(1)),
		Targets: c.List(targets...),
	})
	return c.finish(pageinspectAttrsBodies[slot-pageinspectAttrsFirstSlot], c.List(c.List(query)))
}
