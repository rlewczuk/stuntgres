package typecmds

import (
	"fmt"
	"iter"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// TypeHost is the family host of the type, domain, collation and conversion
// decisions: the typedef.StageHost methods beyond what TableHost provides
// (ddl.TypeStaging, row types, type resolution) and the shared DDLHost.
type TypeHost struct {
	tablecmds.TableHost
}

// NewTypeHost returns the type family host of one statement; see NewTableHost.
func NewTypeHost(e *core.Engine, op *session.Operation, stage *core.CatalogStage) TypeHost {
	return TypeHost{tablecmds.NewTableHost(e, op, stage)}
}

var _ typedef.StageHost = TypeHost{}

func (h TypeHost) AllocateEnumMember() (int64, error) {
	return h.E.Catalog.AllocateEnumMemberLocked()
}

func (h TypeHost) ReplaceUnsynchronized(d catalog.Descriptor) error {
	if next, ok := d.(*catalog.Type); ok {
		if old, ok := h.CatalogStage.Base.Type(d.Address()); ok && old.DomainNotNull != nil && next.DomainNotNull == nil {
			p := core.StageDropProvider(nil, h.CatalogStage, nil, nil, nil)
			records, err := p.CaptureTypeProjection(old, next)
			if err != nil {
				return err
			}
			if err := h.CatalogStage.ReplaceDescriptor(d, false, false); err != nil {
				return err
			}
			for _, record := range records {
				h.CatalogStage.MarkDrop(record.Address, catalog.DropProvenance{Original: true})
			}
			h.CatalogStage.DropRecords = append(h.CatalogStage.DropRecords, records...)
			return nil
		}
	}
	return h.CatalogStage.ReplaceDescriptor(d, false, false)
}

func (h TypeHost) ReplaceDomainIdentity(d *catalog.Type) error {
	return h.CatalogStage.ReplaceDescriptor(d, false, true)
}

func (h TypeHost) RemoveDomainCheck(d *catalog.Type, oid ids.OID) error {
	h.CatalogStage.MarkDrop(ids.ObjectAddress{ClassID: 2606, ObjectID: oid}, catalog.DropProvenance{Original: true})
	return table.RemoveDomainCheck(core.StageDropProvider(nil, h.CatalogStage, nil, nil, nil), d, oid)
}

func (h TypeHost) FindCollation(a ddl.Authority, name parser.ObjectName) (*catalog.Collation, error) {
	return h.E.FindCollation(core.DDLAuthorityOf(a), name)
}

func (h TypeHost) ResolveDomainBase(raw parser.TypeName) (sqltype.Usage, error) {
	return h.E.ResolveAnnotationTypeMode(raw, h.Op, false, true)
}

// refcursorRecipeDefinitions shadows only the canonical array's SQL type
// during recipe binding. Spelling and all other reads use the existing reader.
type refcursorRecipeDefinitions struct {
	catalog.DefinitionReader
	array *catalog.Type
}

func (r refcursorRecipeDefinitions) Descriptor(address ids.ObjectAddress) (catalog.Descriptor, bool) {
	if address == r.array.Address() {
		return r.array, true
	}
	return r.DefinitionReader.Descriptor(address)
}

func (r refcursorRecipeDefinitions) Descriptors() iter.Seq2[ids.ObjectAddress, catalog.Descriptor] {
	return func(yield func(ids.ObjectAddress, catalog.Descriptor) bool) {
		array := r.array.Address()
		for address, descriptor := range r.DefinitionReader.Descriptors() {
			if address == array {
				descriptor = r.array
			}
			if !yield(address, descriptor) {
				return
			}
		}
	}
}

func refcursorRecipeDefinition(view catalog.Read, previous catalog.DefinitionReader, concrete, lookup *sqltype.Descriptor) catalog.DefinitionReader {
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(concrete.ID())}
	descriptor, exists := catalog.DescriptorAt(view, previous, address)
	array, ok := descriptor.(*catalog.Type)
	if !exists || !ok || array.SQLType != concrete {
		return previous
	}
	copy := *array
	copy.SQLType = lookup
	if previous == nil {
		previous = (&catalog.Candidate{Base: view}).Definitions()
	}
	return refcursorRecipeDefinitions{DefinitionReader: previous, array: &copy}
}

func (h TypeHost) BindDomainDefault(a ddl.Authority, d *catalog.Type, raw parser.Expr, input sqltype.InputEnvironment, output sqltype.OutputEnvironment) error {
	// Lookup-only geometry domains expose the concrete base for catalog lookup, not default binding.
	if raw != nil && !d.SQLType.Concrete() && d.SQLType.DomainBase().Type.IsBuiltinGeometryCompanion() {
		return fmt.Errorf("invalid input usage")
	}
	if restored, err := h.BindRestoredDomainDefault(a, d, raw, input, output); restored || err != nil {
		return err
	}
	auth := core.DDLAuthorityOf(a)
	if raw != nil && !d.SQLType.Concrete() {
		base := d.SQLType.DomainBase()
		if concrete := base.Type; concrete.IsBuiltinRefcursorCompanion() {
			// Keep both assignment and explicit cast targets lookup-only.
			base.Type = sqltype.LookupArray(concrete.ID(), concrete.Name(), concrete.Element())
			previous := h.Op.Definition
			h.Op.Definition = refcursorRecipeDefinition(auth.Catalog, previous, concrete, base.Type)
			defer func() { h.Op.Definition = previous }()
			return h.E.BindDomainDefaultUsage(h.Op.Context(), h.Op, auth, h.CatalogStage, d, raw, base, input, output)
		}
	}
	return h.E.BindDomainDefault(h.Op.Context(), h.Op, auth, h.CatalogStage, d, raw, input, output)
}

func (h TypeHost) BindDomainConstraints(a ddl.Authority, d *catalog.Type, raw []parser.ColumnConstraint, input sqltype.InputEnvironment) error {
	auth := core.DDLAuthorityOf(a)
	typ := d.SQLType
	base := typ.DomainBase()
	if typ.Concrete() || !(base.Type.IsBuiltinGeometryCompanion() || base.Type.IsBuiltinRefcursorCompanion()) {
		return h.E.BindDomainConstraintDefinitions(h.Op.Context(), h.Op, auth, h.CatalogStage, d, raw, input)
	}
	// These lookup-only domains bind constraints against the lookup-only base
	// their recipes had before the companion became concrete, so VALUE stays
	// unrenderable. Only the binder's constraint writes transfer back.
	lookup := base
	lookup.Type = sqltype.LookupArray(base.Type.ID(), base.Type.Name(), base.Type.Element())
	probe := *d
	probe.SQLType = sqltype.LookupDomain(typ.ID(), typ.Name(), typ.SQLName(), lookup, typ.HasDomainChecks(), typ.OwnDomainNotNull())
	if len(raw) != 0 && base.Type.IsBuiltinRefcursorCompanion() {
		previous := h.Op.Definition
		h.Op.Definition = refcursorRecipeDefinition(auth.Catalog, previous, base.Type, lookup.Type)
		defer func() { h.Op.Definition = previous }()
	}
	if err := h.E.BindDomainConstraintDefinitions(h.Op.Context(), h.Op, auth, h.CatalogStage, &probe, raw, input); err != nil {
		return err
	}
	d.DomainChecks, d.DomainNotNull = probe.DomainChecks, probe.DomainNotNull
	return nil
}

func (h TypeHost) NewCompositeRelation(
	namespace ids.ObjectAddress,
	name string,
	owner authorization.PrincipalRef,
	columns []catalog.Column,
	index map[string]int,
) (*catalog.Relation, error) {
	relation, err := table.NewRelation(h, namespace, name, owner, columns, index)
	if err != nil {
		return nil, err
	}
	relation.RelationKind = catalog.CompositeRelation
	return relation, nil
}

func (h TypeHost) RangeClass(a ddl.Authority, u sqltype.Usage, name *parser.ObjectName) (sqltype.IndexClass, error) {
	view := h.AccessView(a).Catalog
	var class sqltype.IndexClass
	var ok bool
	if name != nil {
		var err error
		class, err = index.LookupClass(h, a, *name, 403)
		if err != nil {
			return class, err
		}
		if !class.Accepts(u.Type) {
			return class, sqlstate.New("42804", fmt.Sprintf(`operator class "%s" does not accept data type %s`, catalog.ObjectNameText(*name), u.Type.DiagnosticName()))
		}
		ok = true
	} else {
		var err error
		class, ok, err = view.DefaultIndexClass(403, u.Type)
		if err != nil {
			return class, index.DefaultClassDiagnostic(h, a, err)
		}
	}
	if !ok {
		d := sqlstate.New("42704", fmt.Sprintf(`data type %s has no default operator class for access method "btree"`, u.Type.DiagnosticName()))
		d.Hint = "You must specify an operator class for the range type or define a default operator class for the subtype."
		return class, d
	}
	return routine.BindClassSupport(view, class)
}
