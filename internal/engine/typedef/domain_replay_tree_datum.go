package typedef

import (
	"bytes"
	"context"
	"encoding/binary"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Datum slots encode constructor facts, not a cached PostgreSQL Const image.
// Relocatable aliases and container headers are reconstructed by destination
// constructors. Binary is restricted to identity-free leaf codecs.
type DomainReplayTreeDatum struct {
	Null    *bool                     `json:"null,omitempty"`
	Unknown *string                   `json:"unknown,omitempty"`
	Alias   *uint32                   `json:"alias,omitempty"`
	Number  *uint32                   `json:"number,omitempty"` // A reg* leaf that names no object.
	Binary  *[]byte                   `json:"binary,omitempty"`
	Leaf    *DomainReplayNode         `json:"leaf,omitempty"`
	Base    *DomainReplayTreeDatum    `json:"base,omitempty"`
	Array   *DomainReplayTreeArray    `json:"array,omitempty"`
	Members *[]DomainReplayTreeMember `json:"members,omitempty"`
	// Endpoints replaces every endpoint of a range over reg* values, whose
	// Binary form gives only its shape.
	Endpoints *[]DomainReplayTreeDatum `json:"endpoints,omitempty"`
}

type DomainReplayTreeArray struct {
	Dimensions *[]DomainReplayDimension `json:"dimensions"`
	Elements   *[]DomainReplayTreeDatum `json:"elements"`
}

type DomainReplayTreeMember struct {
	Name  string                 `json:"name"`
	Value *DomainReplayTreeDatum `json:"value"`
}

func (d *DomainReplayTreeDatum) validShape() bool {
	if d == nil {
		return false
	}
	count := 0
	for _, present := range [...]bool{d.Null != nil, d.Unknown != nil, d.Alias != nil, d.Number != nil, d.Binary != nil, d.Leaf != nil, d.Base != nil, d.Array != nil, d.Members != nil} {
		if present {
			count++
		}
	}
	if count != 1 || d.Endpoints != nil && d.Binary == nil {
		return false
	}
	switch {
	case d.Null != nil:
		return *d.Null
	case d.Number != nil:
		return *d.Number != 0
	case d.Unknown != nil:
		return replayTreeText(*d.Unknown)
	case d.Endpoints != nil:
		for i := range *d.Endpoints {
			if !(*d.Endpoints)[i].validShape() {
				return false
			}
		}
	case d.Leaf != nil:
		return d.Leaf.Shape("scalar") || d.Leaf.Shape("seg")
	case d.Base != nil:
		return d.Base.validShape()
	case d.Array != nil:
		if d.Array.Elements == nil || d.Array.Dimensions == nil {
			return false
		}
		for i := range *d.Array.Elements {
			if !(*d.Array.Elements)[i].validShape() {
				return false
			}
		}
	case d.Members != nil:
		for _, member := range *d.Members {
			if member.Name == "" || !member.Value.validShape() {
				return false
			}
		}
	}
	return true
}

func (d *DomainReplayTreeDatum) isUnknown() bool { return d.Null != nil || d.Unknown != nil }

func constAliasClass(id sqltype.ID) ids.OID {
	switch id {
	case sqltype.Regclass:
		return ids.RelationClassID
	case sqltype.Regtype:
		return ids.TypeClassID
	case sqltype.Regproc, sqltype.Regprocedure:
		return ids.ProcedureClassID
	case sqltype.Regoper, sqltype.Regoperator:
		return ids.OperatorClassID
	case sqltype.Regcollation:
		return ids.CollationClassID
	case sqltype.Regnamespace:
		return ids.NamespaceClassID
	case sqltype.Regrole:
		return ids.RoleClassID
	case sqltype.Regconfig:
		return ids.TSConfigurationClassID
	case sqltype.Regdictionary:
		return ids.TSDictionaryClassID
	}
	return 0
}

func constBinaryCodec(id sqltype.ID) bool {
	switch id {
	case sqltype.Bool, sqltype.Char, sqltype.Int2, sqltype.Int4, sqltype.Int8,
		sqltype.Oid, sqltype.Xid, sqltype.Cid, sqltype.Xid8, sqltype.PgLSN, sqltype.Money,
		sqltype.Date, sqltype.Time, sqltype.Timestamp, sqltype.Timestamptz, sqltype.Interval,
		sqltype.Float4, sqltype.Float8, sqltype.Circle, sqltype.UUID,
		sqltype.Refcursor, sqltype.Text, sqltype.VarChar, sqltype.BPChar, sqltype.Name,
		sqltype.JSON, sqltype.JSONB, sqltype.JSONPath, sqltype.Bytea, sqltype.Numeric,
		sqltype.Bit, sqltype.VarBit, sqltype.Inet, sqltype.Cidr:
		return true
	}
	return false
}

// treeDatumCapture captures one Const. Its reg* leaves are numbered in the
// order of catalog.VisitAliasLeaves, the numbering of the captured provenance.
type treeDatumCapture struct {
	root   *sqltype.NodeTreePayload
	ref    func(context.Context, ids.ObjectAddress) (uint32, error)
	scalar func(context.Context, sqltype.Usage, sqltype.Value) (DomainReplayNode, error)
	leaf   int
}

func (c *treeDatumCapture) datum(ctx context.Context, u sqltype.Usage, v sqltype.Value) (DomainReplayTreeDatum, error) {
	if err := ctx.Err(); err != nil {
		return DomainReplayTreeDatum{}, err
	}
	if v.Type() != u.Type || u.Type == nil {
		return DomainReplayTreeDatum{}, badDomainReplayTree()
	}
	if v.IsNull() {
		isNull := true
		return DomainReplayTreeDatum{Null: &isNull}, nil
	}
	d := u.Type
	switch {
	case d.IsDomain():
		base, err := v.BaseValue()
		if err != nil {
			return DomainReplayTreeDatum{}, err
		}
		child, err := c.datum(ctx, u.BaseUsage(), base)
		return DomainReplayTreeDatum{Base: &child}, err
	case d.IsArray():
		dimensions := make([]DomainReplayDimension, v.ArrayRank())
		for i := range dimensions {
			dim := v.ArrayDimension(i)
			dimensions[i] = DomainReplayDimension{Lower: dim.Lower, Length: dim.Length}
		}
		elements := make([]DomainReplayTreeDatum, v.ArrayLen())
		u.Type = d.Element()
		for i := range elements {
			child, err := c.datum(ctx, u, v.ArrayElement(i))
			if err != nil {
				return DomainReplayTreeDatum{}, err
			}
			elements[i] = child
		}
		return DomainReplayTreeDatum{Array: &DomainReplayTreeArray{Dimensions: &dimensions, Elements: &elements}}, nil
	case d.IsComposite():
		members := make([]DomainReplayTreeMember, v.CompositeLen())
		for i := range members {
			m := d.CompositeMember(i)
			child, err := c.datum(ctx, m.Usage, v.CompositeField(i))
			if err != nil {
				return DomainReplayTreeDatum{}, err
			}
			members[i] = DomainReplayTreeMember{Name: m.Name, Value: &child}
		}
		return DomainReplayTreeDatum{Members: &members}, nil
	case d.ID() == sqltype.Unknown:
		text, ok := sqltype.NodeTreeUnknownText(v)
		if !ok {
			return DomainReplayTreeDatum{}, badDomainReplayTree()
		}
		return DomainReplayTreeDatum{Unknown: &text}, nil
	}
	if class := constAliasClass(d.ID()); class != 0 {
		var raw [4]byte
		p, err := d.AppendBinaryWithEnvironment(ctx, raw[:0], v, sqltype.OutputEnvironment{})
		if err != nil {
			return DomainReplayTreeDatum{}, err
		}
		c.leaf++
		var token uint32
		if id := binary.BigEndian.Uint32(p); id != 0 {
			if c.root.UnownedAlias(c.leaf) {
				return DomainReplayTreeDatum{Number: &id}, nil
			}
			token, err = c.ref(ctx, ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(id)})
			if err != nil {
				return DomainReplayTreeDatum{}, err
			}
		}
		return DomainReplayTreeDatum{Alias: &token}, nil
	}
	if constBinaryCodec(d.ID()) {
		p, err := d.AppendBinaryWithEnvironment(ctx, []byte{}, v, sqltype.OutputEnvironment{})
		return DomainReplayTreeDatum{Binary: &p}, err
	}
	if aliasRange(d) {
		shaped, err := aliasRangeShape(ctx, v)
		if err != nil {
			return DomainReplayTreeDatum{}, err
		}
		shape, err := d.AppendBinaryWithEnvironment(ctx, []byte{}, shaped, sqltype.OutputEnvironment{})
		if err != nil {
			return DomainReplayTreeDatum{}, err
		}
		endpoints := []DomainReplayTreeDatum{}
		err = v.VisitRangeEndpoints(func(endpoint sqltype.Value) error {
			child, err := c.datum(ctx, endpoint.Type().Usage(), endpoint)
			endpoints = append(endpoints, child)
			return err
		})
		return DomainReplayTreeDatum{Binary: &shape, Endpoints: &endpoints}, err
	}
	if c.scalar == nil {
		return DomainReplayTreeDatum{}, badDomainReplayTree()
	}
	leaf, err := c.scalar(ctx, u, v)
	return DomainReplayTreeDatum{Leaf: &leaf}, err
}

// aliasRange reports a range or multirange over reg* identities.
func aliasRange(d *sqltype.Descriptor) bool {
	return d.RangeType() != nil && catalog.ContainsAliasLeaf(d)
}

// aliasRangeShape numbers the endpoints of a range over plain reg* values. An
// identity remap keeps the bounds in place, so their own OIDs may be out of order.
func aliasRangeShape(ctx context.Context, v sqltype.Value) (sqltype.Value, error) {
	if definition, ok := v.Type().RangeType().RangeDefinition(); !ok || constAliasClass(definition.Subtype.Type.ID()) == 0 {
		return v, nil
	}
	var ordinal uint32
	return v.MapRange(v.Type(), sqltype.RangeMapIdentity, func(_ sqltype.Value, subtype *sqltype.Descriptor) (sqltype.Value, error) {
		ordinal++
		var raw [4]byte
		binary.BigEndian.PutUint32(raw[:], ordinal)
		return subtype.BinaryInputWithEnvironment(ctx, raw[:], -1, sqltype.InputEnvironment{})
	})
}

func (r *domainTreeReplay) datum(ctx context.Context, u sqltype.Usage, datum *DomainReplayTreeDatum) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	if !u.Valid() {
		return sqltype.Value{}, badDomainReplayTree()
	}
	d := u.Type
	if datum.Null != nil {
		return sqltype.Null(d), nil
	}
	switch {
	case d.IsDomain():
		if datum.Base == nil {
			return sqltype.Value{}, badDomainReplayTree()
		}
		base, err := r.datum(ctx, u.BaseUsage(), datum.Base)
		if err != nil {
			return sqltype.Value{}, err
		}
		if base.IsNull() {
			return sqltype.Value{}, badDomainReplayTree()
		}
		// This is a previously accepted Const, not a new SQL assignment.
		// Reapplying destination CHECK would evaluate a stored expression.
		return d.Wrap(base)
	case d.IsArray():
		if datum.Array == nil {
			return sqltype.Value{}, badDomainReplayTree()
		}
		array := datum.Array
		dimensions := make([]sqltype.ArrayDimension, len(*array.Dimensions))
		for i, dim := range *array.Dimensions {
			dimensions[i] = sqltype.ArrayDimension{Lower: dim.Lower, Length: dim.Length}
		}
		elements := make([]sqltype.Value, len(*array.Elements))
		u.Type = d.Element()
		for i := range elements {
			value, err := r.datum(ctx, u, &(*array.Elements)[i])
			if err != nil {
				return sqltype.Value{}, err
			}
			elements[i] = value
		}
		if d.ID() == sqltype.ACLItemArray && len(dimensions) == 1 && dimensions[0] == (sqltype.ArrayDimension{Lower: 1}) && len(elements) == 0 {
			return sqltype.EmptyACLArrayValue(d)
		}
		return sqltype.OwnedArrayValue(d, dimensions, elements)
	case d.IsComposite():
		if datum.Members == nil || len(*datum.Members) != d.CompositeLen() {
			return sqltype.Value{}, badDomainReplayTree()
		}
		members := make([]sqltype.Value, len(*datum.Members))
		for i, captured := range *datum.Members {
			member := d.CompositeMember(i)
			if captured.Name != member.Name {
				return sqltype.Value{}, badDomainReplayTree()
			}
			value, err := r.datum(ctx, member.Usage, captured.Value)
			if err != nil {
				return sqltype.Value{}, err
			}
			members[i] = value
		}
		return sqltype.OwnedCompositeValue(d, members)
	}
	if class := constAliasClass(d.ID()); class != 0 {
		r.leaf++
		var id ids.OID
		if datum.Number != nil {
			// An explicit number is reconstructed, never resolved: an equal
			// destination OID is a coincidence, not this datum's object.
			id = ids.OID(*datum.Number)
			r.unowned = append(r.unowned, r.leaf)
		} else if datum.Alias == nil {
			return sqltype.Value{}, badDomainReplayTree()
		} else if *datum.Alias != 0 {
			a, err := r.reference(ctx, *datum.Alias, class)
			if err != nil {
				return sqltype.Value{}, err
			}
			id = a.ObjectID
		}
		var raw [4]byte
		binary.BigEndian.PutUint32(raw[:], uint32(id))
		return d.BinaryInputWithEnvironment(ctx, raw[:], -1, sqltype.InputEnvironment{})
	}
	if constBinaryCodec(d.ID()) {
		if datum.Binary == nil || datum.Endpoints != nil {
			return sqltype.Value{}, badDomainReplayTree()
		}
		value, err := d.BinaryInputWithEnvironment(ctx, *datum.Binary, -1, sqltype.InputEnvironment{})
		if err != nil {
			return sqltype.Value{}, err
		}
		canonical, err := d.AppendBinaryWithEnvironment(ctx, nil, value, sqltype.OutputEnvironment{})
		if err != nil {
			return sqltype.Value{}, err
		}
		if !bytes.Equal(canonical, *datum.Binary) {
			return sqltype.Value{}, badDomainReplayTree()
		}
		return value, nil
	}
	if aliasRange(d) {
		return r.aliasRange(ctx, u, datum)
	}
	if datum.Leaf == nil || datum.Leaf.Shape("seg") != d.IsSeg() {
		return sqltype.Value{}, badDomainReplayTree()
	}
	value, _, err := RestoreDomainReplayNode(r.env, u, datum.Leaf)
	return value, err
}

func (r *domainTreeReplay) aliasRange(ctx context.Context, u sqltype.Usage, datum *DomainReplayTreeDatum) (sqltype.Value, error) {
	if datum.Binary == nil || datum.Endpoints == nil {
		return sqltype.Value{}, badDomainReplayTree()
	}
	value, err := u.Type.BinaryInputWithEnvironment(ctx, *datum.Binary, -1, sqltype.InputEnvironment{})
	if err != nil {
		return sqltype.Value{}, err
	}
	rest := *datum.Endpoints
	value, err = value.MapRange(u.Type, sqltype.RangeMapIdentity, func(endpoint sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
		if len(rest) == 0 {
			return sqltype.Value{}, badDomainReplayTree()
		}
		next := &rest[0]
		rest = rest[1:]
		return r.datum(ctx, endpoint.Type().Usage(), next)
	})
	if err == nil && len(rest) != 0 {
		err = badDomainReplayTree()
	}
	return value, err
}
