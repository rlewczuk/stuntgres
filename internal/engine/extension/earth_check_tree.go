package extension

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// CaptureEarthCheckTrees seals the released domain constraints alongside the
// installed native checker. Serialized procedure identities do not grant
// runtime access or change the existing dependency/execution recipe.
func CaptureEarthCheckTrees(ctx context.Context, read catalog.Read, domain *catalog.Type) (value *sqltype.NodeTreePayload, roots [3]*sqltype.NodeTreePayload, err error) {
	if err := ctx.Err(); err != nil {
		return nil, roots, err
	}
	if domain == nil || domain.SQLType == nil || !domain.SQLType.IsDomain() {
		return nil, roots, InvalidProviderDescriptor()
	}
	cube, err := earthCube(read)
	if err != nil {
		return nil, roots, err
	}
	base := domain.SQLType.DomainBase()
	if base.Type != cube.SQLType {
		return nil, roots, InvalidProviderDescriptor()
	}
	point, err := EarthCheckHelper(read, cube, sqltype.EarthNotPoint)
	if err != nil {
		return nil, roots, err
	}
	dimension, err := EarthCheckHelper(read, cube, sqltype.EarthNot3D)
	if err != nil {
		return nil, roots, err
	}
	distance, err := EarthCheckHelper(read, cube, sqltype.EarthOnSurface)
	if err != nil {
		return nil, roots, err
	}
	// The staged installation has just created the radius routine.
	radius, ok := read.Procedure(read.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: domain.Namespace(), Name: "earth"}))
	if !ok || radius.Extension != domain.Extension || radius.Result != ids.OID(sqltype.Float8) || radius.Implementation != StockEarthdistance {
		return nil, roots, InvalidProviderDescriptor()
	}
	c := installedDeclarationCapture{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: ctx, read: read}
	value = c.Node(sqltype.NodeTreeCoerceToDomainValue, sqltype.NodeTreeType(base.Type), sqltype.NodeTreeInt(int64(base.Typmod)), sqltype.NodeTreeUint(uint64(base.Collation.ID)), sqltype.NodeTreeLocation())
	call := func(p *catalog.Procedure, arguments ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		return c.Function(uint32(p.Address().ObjectID), uint32(p.Result), 0, 0, 0, false, arguments...)
	}
	operator := func(oid ids.OID, left, right *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		p, ok := read.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: oid})
		if !ok || p.Function == 0 || p.Extension != (ids.ObjectAddress{}) {
			c.failure = InvalidProviderDescriptor()
			return nil
		}
		return c.Operator(uint32(oid), uint32(p.Function), uint32(p.Result), 0, 0, left, right)
	}
	roots[0] = call(point, value)
	roots[1] = operator(523, call(dimension, value), c.literal(sqltype.Int4, "3"))
	fromOrigin := call(distance, value, c.literal(base.Type.ID(), "(0)"))
	ratio := operator(593, fromOrigin, call(radius))
	delta := operator(592, ratio, c.literal(sqltype.Float8, "1"))
	absolute := c.Function(1395, uint32(sqltype.Float8), 0, 0, 0, false, delta)
	roots[2] = operator(672, absolute, c.literal(sqltype.Float8, "10e-7"))
	if c.failure != nil {
		return nil, [3]*sqltype.NodeTreePayload{}, c.failure
	}
	if err := c.Err(); err != nil {
		return nil, [3]*sqltype.NodeTreePayload{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, [3]*sqltype.NodeTreePayload{}, err
	}
	return value, roots, nil
}
