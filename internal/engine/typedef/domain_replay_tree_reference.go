package typedef

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const replayConstraintClass ids.OID = 2606

// A replay reference names a whole catalog object, never a source OID.
// Published builtin lookup-only routines are the sole OID-addressed records;
// their ids are canonical released identities, not local allocator results.
type DomainReplayReference struct {
	Class     ids.OID             `json:"class"`
	Schema    string              `json:"schema,omitempty"`
	Name      string              `json:"name"`
	Flavor    uint8               `json:"flavor,omitempty"`
	Fixed     ids.OID             `json:"fixed,omitempty"`
	Arguments []DomainReplayName  `json:"arguments,omitempty"`
	Result    *DomainReplayName   `json:"result,omitempty"`
	Method    string              `json:"method,omitempty"`
	Relation  string              `json:"relation,omitempty"`
	Origin    *DomainReplayOrigin `json:"origin,omitempty"`
}

type DomainReplayName struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

type DomainReplayOrigin struct {
	Provider string `json:"provider"`
	Version  string `json:"version"`
	Slot     int    `json:"slot"`
}

func replayReferenceError(class ids.OID, name string) error {
	return fmt.Errorf("stuntgres: invalid native node tree replay reference %d/%q", class, name)
}

func replayTreeIdentityClass(kind sqltype.NodeTreeIdentityKind) ids.OID {
	switch kind {
	case sqltype.NodeTreeIdentityType:
		return ids.TypeClassID
	case sqltype.NodeTreeIdentityCollation:
		return ids.CollationClassID
	case sqltype.NodeTreeIdentityRoutine:
		return ids.ProcedureClassID
	case sqltype.NodeTreeIdentityOperator:
		return ids.OperatorClassID
	case sqltype.NodeTreeIdentityOperatorFamily:
		return ids.OperatorFamilyClassID
	case sqltype.NodeTreeIdentityOperatorClass:
		return ids.OperatorClassCatalogID
	case sqltype.NodeTreeIdentityRelation:
		return ids.RelationClassID
	case sqltype.NodeTreeIdentityRole:
		return ids.RoleClassID
	case sqltype.NodeTreeIdentityConstraint:
		return replayConstraintClass
	}
	return 0
}

func replayQualifiedName(read catalog.Read, d catalog.Descriptor) (DomainReplayName, error) {
	if d == nil || d.Name() == "" {
		return DomainReplayName{}, replayReferenceError(0, "")
	}
	name := DomainReplayName{Name: d.Name()}
	if namespace := d.Namespace(); namespace != (ids.ObjectAddress{}) {
		schema, ok := read.Namespace(namespace)
		if !ok {
			return DomainReplayName{}, replayReferenceError(d.Address().ClassID, d.Name())
		}
		name.Schema = schema.Name()
	}
	return name, nil
}

func replayTypeName(read catalog.Read, id ids.OID, add func(ids.ObjectAddress) error) (DomainReplayName, error) {
	if id == 0 { // Unused left operand of a prefix operator.
		return DomainReplayName{}, nil
	}
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: id}
	d, ok := read.Type(address)
	if !ok {
		return DomainReplayName{}, replayReferenceError(ids.TypeClassID, strconv.FormatUint(uint64(id), 10))
	}
	if add != nil {
		if err := add(address); err != nil {
			return DomainReplayName{}, err
		}
	}
	return replayQualifiedName(read, d)
}

func replayTypeFlavor(d *sqltype.Descriptor) uint8 {
	switch {
	case d.IsDomain():
		return 1
	case d.IsArray():
		return 2
	case d.IsComposite():
		return 3
	case d.IsEnum():
		return 4
	case d.IsRange():
		return 5
	case d.IsMultirange():
		return 6
	default:
		return 7
	}
}

func replayUniqueFlavor(primary bool) uint8 {
	if primary {
		return 3
	}
	return 1
}

func (r DomainReplayReference) resolveConstraint(read catalog.Read) (ids.ObjectAddress, error) {
	namespace, ok := resolveReplayNamespace(read, r.Schema)
	if ok && namespace != (ids.ObjectAddress{}) {
		key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: r.Relation}
		if address, ok := read.LookupName(key); ok {
			if relation, ok := read.Relation(address); ok {
				for _, c := range relation.Constraints.Unique {
					if c.Name == r.Name && r.same(DomainReplayReference{Class: replayConstraintClass, Schema: r.Schema, Name: c.Name, Flavor: replayUniqueFlavor(c.Primary), Relation: relation.Name()}) {
						return ids.ObjectAddress{ClassID: replayConstraintClass, ObjectID: c.OID}, nil
					}
				}
				for _, c := range relation.Constraints.Exclusion {
					if c.Name == r.Name && r.same(DomainReplayReference{Class: replayConstraintClass, Schema: r.Schema, Name: c.Name, Flavor: 2, Relation: relation.Name()}) {
						return ids.ObjectAddress{ClassID: replayConstraintClass, ObjectID: c.OID}, nil
					}
				}
			}
		}
	}
	return ids.ObjectAddress{}, replayReferenceError(replayConstraintClass, r.Name)
}

func captureDomainReplayReference(read catalog.Read, roles authorization.Read, address ids.ObjectAddress, add func(ids.ObjectAddress) error) (DomainReplayReference, error) {
	bad := func(name string) (DomainReplayReference, error) {
		return DomainReplayReference{}, replayReferenceError(address.ClassID, name)
	}
	if address.ObjectID == 0 || address.SubID != 0 {
		return bad("")
	}
	if address.ClassID == ids.RoleClassID {
		if read.CatalogOwner() == nil || !roles.BelongsTo(read.CatalogOwner().Principals) {
			return bad("role")
		}
		role, ok := roles.Find(read.CatalogOwner().Principals.Principal(uint64(address.ObjectID)))
		if !ok {
			return bad("role")
		}
		return DomainReplayReference{Class: address.ClassID, Name: role.Name}, nil
	}
	if address.ClassID == replayConstraintClass {
		for a, relation := range read.Relations() {
			for _, c := range relation.Constraints.Unique {
				if c.OID == address.ObjectID {
					return captureReplayConstraint(read, a, relation, c.Name, replayUniqueFlavor(c.Primary), c.Index, add)
				}
			}
			for _, c := range relation.Constraints.Exclusion {
				if c.OID == address.ObjectID {
					return captureReplayConstraint(read, a, relation, c.Name, 2, c.Index, add)
				}
			}
		}
		return bad("constraint")
	}
	d, ok := read.Descriptor(address)
	if !ok {
		if address.ClassID == ids.ProcedureClassID {
			if fixed, ok := catalog.BuiltinRoutineIdentityByOID(address.ObjectID); ok {
				return DomainReplayReference{Class: address.ClassID, Schema: "pg_catalog", Name: fixed.Name, Fixed: fixed.ID}, nil
			}
		}
		return bad(strconv.FormatUint(uint64(address.ObjectID), 10))
	}
	if add != nil {
		if err := add(address); err != nil {
			return DomainReplayReference{}, err
		}
	}
	name, err := replayQualifiedName(read, d)
	if err != nil {
		return DomainReplayReference{}, err
	}
	ref := DomainReplayReference{Class: address.ClassID, Name: name.Name, Schema: name.Schema}
	if origin := catalog.DescriptorOrigin(d); origin != nil {
		if !origin.Valid(address) {
			return bad(name.Name)
		}
		ref.Origin = &DomainReplayOrigin{Provider: origin.Installation.Provider, Version: origin.Installation.Version, Slot: origin.Declaration}
	}
	setSignature := func(args []ids.OID, result ids.OID) error {
		if len(args) != 0 {
			ref.Arguments = make([]DomainReplayName, len(args))
			for i, arg := range args {
				typ, err := replayTypeName(read, arg, add)
				if err != nil {
					return err
				}
				ref.Arguments[i] = typ
			}
		}
		if result != 0 {
			typ, err := replayTypeName(read, result, add)
			if err != nil {
				return err
			}
			ref.Result = &typ
		}
		return nil
	}
	setMethod := func(oid ids.OID) error {
		method, ok := read.AccessMethod(oid)
		if !ok {
			return replayReferenceError(address.ClassID, name.Name)
		}
		ref.Method = method.Name()
		return nil
	}
	switch d := d.(type) {
	case *catalog.Type:
		ref.Flavor = replayTypeFlavor(d.SQLType)
	case *catalog.Relation:
		ref.Flavor = uint8(d.RelationKind)
	case *catalog.Procedure:
		// Canonical builtins can mention lookup-only parameter types; their
		// fixed released signature is already checked by the actual inventory.
		if fixed, ok := catalog.BuiltinRoutineIdentityByOID(address.ObjectID); ok && fixed.Signature == d.Signature && fixed.Name == d.Name() && fixed.Namespace == d.Namespace().ObjectID {
			return DomainReplayReference{Class: address.ClassID, Schema: name.Schema, Name: name.Name, Fixed: fixed.ID}, nil
		}
		ref.Flavor = uint8(d.RoutineKind)
		var args []ids.OID
		if d.Signature != "" {
			for part := range strings.SplitSeq(string(d.Signature), ",") {
				id, err := strconv.ParseUint(part, 10, 32)
				if err != nil || id == 0 {
					return bad(d.Name())
				}
				args = append(args, ids.OID(id))
			}
		}
		if err := setSignature(args, d.Result); err != nil {
			return DomainReplayReference{}, err
		}
	case *catalog.Operator:
		if err := setSignature([]ids.OID{d.Left, d.Right}, d.Result); err != nil {
			return DomainReplayReference{}, err
		}
	case *catalog.OperatorClass:
		if err := setMethod(d.Method); err != nil {
			return DomainReplayReference{}, err
		}
	case *catalog.OperatorFamily:
		if err := setMethod(d.Method); err != nil {
			return DomainReplayReference{}, err
		}
	case *catalog.Collation, *catalog.Namespace, *catalog.TSConfiguration, *catalog.TSDictionary:
	default:
		return bad(d.Name())
	}
	return ref, nil
}

func captureReplayConstraint(read catalog.Read, address ids.ObjectAddress, relation *catalog.Relation, name string, flavor uint8, index ids.ObjectAddress, add func(ids.ObjectAddress) error) (DomainReplayReference, error) {
	qualified, err := replayQualifiedName(read, relation)
	if err != nil {
		return DomainReplayReference{}, err
	}
	if add != nil {
		if err := add(address); err != nil {
			return DomainReplayReference{}, err
		}
		if index != (ids.ObjectAddress{}) {
			if err := add(index); err != nil {
				return DomainReplayReference{}, err
			}
		}
	}
	return DomainReplayReference{Class: replayConstraintClass, Schema: qualified.Schema, Name: name, Flavor: flavor, Relation: relation.Name()}, nil
}

func (r DomainReplayReference) same(actual DomainReplayReference) bool {
	if r.Class != actual.Class || r.Schema != actual.Schema || r.Name != actual.Name || r.Flavor != actual.Flavor ||
		r.Fixed != actual.Fixed || r.Method != actual.Method || r.Relation != actual.Relation ||
		(r.Arguments == nil) != (actual.Arguments == nil) || !slices.Equal(r.Arguments, actual.Arguments) ||
		(r.Origin == nil) != (actual.Origin == nil) || (r.Result == nil) != (actual.Result == nil) {
		return false
	}
	return (r.Origin == nil || *r.Origin == *actual.Origin) && (r.Result == nil || *r.Result == *actual.Result)
}

func (r DomainReplayReference) resolve(read catalog.Read, roles authorization.Read, class ids.OID) (ids.ObjectAddress, error) {
	bad := func() (ids.ObjectAddress, error) { return ids.ObjectAddress{}, replayReferenceError(class, r.Name) }
	if r.Class != class || class == 0 || r.Name == "" {
		return bad()
	}
	if class == replayConstraintClass {
		return r.resolveConstraint(read)
	}
	var address ids.ObjectAddress
	if class == ids.RoleClassID {
		role, ok := roles.Lookup(r.Name)
		if !ok || role.Ref.ID() == 0 || role.Ref.ID() > uint64(^uint32(0)) {
			return bad()
		}
		address = ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(role.Ref.ID())}
	} else if r.Fixed != 0 {
		if class != ids.ProcedureClassID {
			return bad()
		}
		address = ids.ObjectAddress{ClassID: class, ObjectID: r.Fixed}
	} else {
		namespace, ok := resolveReplayNamespace(read, r.Schema)
		if !ok {
			return bad()
		}
		key := ids.NameKey{ClassID: class, Namespace: namespace, Name: r.Name}
		if class == ids.ProcedureClassID || class == ids.OperatorClassID {
			var signature strings.Builder
			for i, arg := range r.Arguments {
				if i != 0 {
					signature.WriteByte(',')
				}
				if class == ids.OperatorClassID && arg == (DomainReplayName{}) {
					signature.WriteByte('0')
					continue
				}
				typ, ok := resolveReplayTypeName(read, arg)
				if !ok {
					return bad()
				}
				signature.WriteString(strconv.FormatUint(uint64(typ.ObjectID), 10))
			}
			key.Signature = signature.String()
		} else if class == ids.OperatorClassCatalogID || class == ids.OperatorFamilyClassID {
			method, ok := read.LookupAccessMethod(r.Method)
			if !ok {
				return bad()
			}
			if class == ids.OperatorClassCatalogID {
				key = catalog.ClassNameKey(namespace, method.Address().ObjectID, r.Name)
			} else {
				key = catalog.FamilyNameKey(namespace, method.Address().ObjectID, r.Name)
			}
		}
		address, ok = read.LookupName(key)
		if !ok {
			return bad()
		}
	}
	actual, err := captureDomainReplayReference(read, roles, address, nil)
	if err != nil || !r.same(actual) {
		return bad()
	}
	return address, nil
}

func resolveReplayNamespace(read catalog.Read, name string) (ids.ObjectAddress, bool) {
	if name == "" {
		return ids.ObjectAddress{}, true
	}
	return read.LookupName(ids.NameKey{ClassID: ids.NamespaceClassID, Name: name})
}

func resolveReplayTypeName(read catalog.Read, name DomainReplayName) (ids.ObjectAddress, bool) {
	namespace, ok := resolveReplayNamespace(read, name.Schema)
	if !ok || name.Name == "" || namespace == (ids.ObjectAddress{}) {
		return ids.ObjectAddress{}, false
	}
	return read.LookupName(ids.NameKey{ClassID: ids.TypeClassID, Namespace: namespace, Name: name.Name})
}
