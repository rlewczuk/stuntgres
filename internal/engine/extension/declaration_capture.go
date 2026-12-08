package extension

import (
	"context"
	"fmt"
	"strconv"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

type installedDeclarationCapture struct {
	proc.DeclarationAnalysis
	ctx     context.Context
	read    catalog.Read
	failure error
}

func (c *installedDeclarationCapture) literal(id sqltype.ID, text string) *sqltype.NodeTreePayload {
	d, ok := c.read.LookupType(id)
	if !ok {
		c.failure = fmt.Errorf("stuntgres: missing installed declaration type %d", id)
		return nil
	}
	return c.Const(c.ctx, d, text, false)
}
func (c *installedDeclarationCapture) call(id, result, coll, input uint32, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return c.Function(id, result, coll, input, 0, false, args...)
}
func (c *installedDeclarationCapture) finish(canonical sqltype.StructuralTree, payload *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if c.failure != nil {
		return nil, c.failure
	}
	if c.Err() != nil {
		return nil, c.Err()
	}
	return proc.CaptureRoutineDeclaration(c.ctx, canonical, payload)
}
func captureCitextDeclaration(ctx context.Context, read catalog.Read, typ *sqltype.Descriptor, index int, regexp bool) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if typ == nil || !typ.IsCitext() {
		return nil, InvalidProviderDescriptor()
	}
	c := installedDeclarationCapture{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: ctx, read: read}
	id := uint32(typ.ID())
	coll := typ.Usage().Collation.ID
	formal := func(n int, t uint32) *sqltype.NodeTreePayload {
		return c.Param(n, t, func() uint32 {
			if t == 23 {
				return 0
			}
			return coll
		}())
	}
	cast := func(n int) *sqltype.NodeTreePayload { return c.Relabel(formal(n, id), 25, 100, 1) }
	a, b := cast(1), cast(2)
	text := func(value string) *sqltype.NodeTreePayload { return c.literal(sqltype.Text, value) }
	f := c.call
	var canonical sqltype.StructuralTree
	var leaf *sqltype.NodeTreePayload
	set := false
	if regexp {
		if index < 0 || index >= len(CitextRegexpMembers) {
			return nil, InvalidProviderDescriptor()
		}
		canonical = citextRegexpDeclarationBodies[index]
		family, flagged := index/2, index%2 != 0
		ids := [5]uint32{3397, 2764, 2285, 2768, 2766}
		results := [5]uint32{1009, 1009, 25, 1009, 25}
		args := []*sqltype.NodeTreePayload{a, b}
		slot := 3
		if family == 2 {
			args = append(args, formal(3, 25))
			slot = 4
		}
		flag := text("i")
		if flagged {
			p := formal(slot, 25)
			condition := c.Operator(96, 65, 16, 0, 0, f(868, 23, 0, 100, p, text("c")), c.literal(sqltype.Int4, "0"))
			concat := c.Operator(654, 1258, 25, 100, 100, p, text("i"))
			flag = c.Case(25, 100, nil, p, c.When(condition, concat))
		}
		args = append(args, flag)
		set = family == 1 || family == 4
		leaf = c.Function(ids[family], results[family], 100, 100, 0, set, args...)
	} else {
		if index < 0 || index >= len(CitextStringMembers) {
			return nil, InvalidProviderDescriptor()
		}
		canonical = citextStringDeclarationBodies[index]
		escape := func() *sqltype.NodeTreePayload {
			return f(2285, 25, 100, 100, b, text("([^a-zA-Z_0-9])"), text("\\\\\\1"), text("g"))
		}
		switch index {
		case 0:
			leaf = f(868, 23, 0, 100, f(870, 25, 100, 100, a), f(870, 25, 100, 100, b))
		case 1:
			leaf = f(2285, 25, 100, 100, a, escape(), cast(3), text("gi"))
		case 2:
			split := f(2768, 1009, 100, 100, a, escape(), text("i"))
			leaf = c.Node(sqltype.NodeTreeSubscriptingRef, c.TypeField(1009), c.TypeField(25), c.TypeField(25), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(100), sqltype.NodeTreeChild(c.List(formal(3, 23))), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(split), sqltype.NodeTreeChild(nil))
		case 3:
			third := formal(3, 25)
			leaf = f(878, 25, 100, 100, f(878, 25, 100, 100, a, f(870, 25, 100, 100, b), third), f(871, 25, 100, 100, b), third)
		}
	}
	return c.finish(canonical, c.Return(leaf, set))
}

func captureEarthDeclaration(ctx context.Context, read catalog.Read, ext *catalog.Extension, earth, cube *sqltype.Descriptor, operation sqltype.EarthOperation, canonical sqltype.StructuralTree) (sqltype.StructuralTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if earth == nil || cube == nil || !earth.IsDomain() || earth.DomainBase().Type != cube {
		return nil, InvalidProviderDescriptor()
	}
	c := installedDeclarationCapture{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: ctx, read: read}
	earthID, cubeID := uint32(earth.ID()), uint32(cube.ID())
	radius := func() *sqltype.NodeTreePayload { return c.call(uint32(ext.Members[2].ObjectID), 701, 0, 0) }
	number := func(value string) *sqltype.NodeTreePayload { return c.literal(sqltype.Float8, value) }
	p := c.Param(1, 701, 0)
	binary := func(symbol string, left, right *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		id, implementation, result := uint32(0), uint32(0), uint32(701)
		switch symbol {
		case "*":
			id, implementation = 594, 216
		case "/":
			id, implementation = 593, 217
		case "<":
			id, implementation, result = 672, 295, 16
		case ">":
			id, implementation, result = 674, 297, 16
		}
		actual, ok := read.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: ids.OID(id)})
		if !ok || actual.Function != ids.OID(implementation) || actual.Left != 701 || actual.Right != 701 {
			c.failure = InvalidProviderDescriptor()
			return nil
		}
		return c.Operator(id, implementation, result, 0, 0, left, right)
	}
	twice := func() *sqltype.NodeTreePayload { return binary("*", number("2"), radius()) }
	f := func(id uint32, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		return c.call(id, 701, 0, 0, args...)
	}
	member := func(slot int, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		original, ok := read.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(cube.ID())})
		installation, valid := catalog.OriginInstallation(original)
		if !ok || !valid || installation.Provider != "cube" || slot < 0 || slot >= len(installation.Members) {
			c.failure = InvalidProviderDescriptor()
			return nil
		}
		d, ok := read.Procedure(installation.Members[slot])
		if !ok {
			c.failure = InvalidProviderDescriptor()
			return nil
		}
		origin := d.Origin
		if !origin.Valid(d.Address()) || origin.Installation != installation || origin.Declaration != slot {
			c.failure = InvalidProviderDescriptor()
			return nil
		}
		if err := catalog.ValidateExtensionMembership(read, d); err != nil {
			c.failure = err
			return nil
		}
		return c.call(uint32(d.Address().ObjectID), uint32(d.Result), 0, 0, args...)
	}
	coord := func(n int) *sqltype.NodeTreePayload {
		return member(26, c.Relabel(c.Param(1, earthID, 0), cubeID, 0, 2), c.literal(sqltype.Int4, strconv.Itoa(n)))
	}
	cubeArgument := func(n int) *sqltype.NodeTreePayload {
		return c.Relabel(c.Param(n, earthID, 0), cubeID, 0, 2)
	}
	own := func(op sqltype.EarthOperation, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		slot, _ := EarthOperationSlot(op)
		return c.Function(c.kernel(ext.Members, slot), 701, 0, 0, 0, false, args...)
	}
	var leaf *sqltype.NodeTreePayload
	switch operation {
	case sqltype.EarthRadiusOperation:
		leaf = number("6378168")
	case sqltype.EarthSecToGC, sqltype.EarthGCToSec:
		limit, denominator, top, trig := number("1"), twice(), binary("*", f(1610), radius()), uint32(1600)
		if operation == sqltype.EarthGCToSec {
			limit, denominator, top, trig = f(1610), radius(), twice(), 1604
		}
		leaf = c.Case(701, 0, nil, binary("*", twice(), f(trig, binary("/", p, twice()))), c.When(binary("<", p, number("0")), number("0")), c.When(binary(">", binary("/", p, denominator), limit), top))
	case sqltype.EarthLL:
		lat, lon := f(1609, p), f(1609, c.Param(2, 701, 0))
		x := binary("*", binary("*", radius(), f(1605, lat)), f(1605, lon))
		y := binary("*", binary("*", radius(), f(1605, lat)), f(1604, lon))
		z := binary("*", radius(), f(1604, lat))
		value := member(22, member(22, member(18, x), y), z)
		leaf = c.Node(sqltype.NodeTreeCoerceToDomain, sqltype.NodeTreeChild(value), c.TypeField(earthID), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeLocation())
	case sqltype.EarthLatitude:
		ratio := func() *sqltype.NodeTreePayload { return binary("/", coord(3), radius()) }
		leaf = c.Case(701, 0, nil, f(1608, f(1600, ratio())), c.When(binary("<", ratio(), number("-1")), number("-90")), c.When(binary(">", ratio(), number("1")), number("90")))
	case sqltype.EarthLongitude:
		leaf = f(1608, f(1603, coord(2), coord(1)))
	case sqltype.EarthDistance:
		chord := member(cubeSpatialProcedureStart+int(sqltype.CubeDistance), cubeArgument(1), cubeArgument(2))
		leaf = own(sqltype.EarthSecToGC, chord)
	case sqltype.EarthBox:
		chord := own(sqltype.EarthGCToSec, c.Param(2, 701, 0))
		leaf = member(cubeRoutineMember(cubeEnlargeRoutineIndex), cubeArgument(1), chord, c.literal(sqltype.Int4, "3"))
	default:
		return nil, InvalidProviderDescriptor()
	}
	return c.finish(canonical, c.Return(leaf, false))
}
