package typedef

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Declaration members, relation identity and reciprocal codecs publish in the
// same existing catalog stage. This relation never owns physical storage.
func StageCreateCompositeLocked(h StageHost, auth ddl.Authority, s *parser.CreateComposite) error {
	ns, err := h.ExistingCreationNamespace(auth, s.Name)
	if err != nil {
		return err
	}
	trustedDestination, err := h.TrustedRestoreDestination(auth, "composite destination")
	if err != nil {
		return err
	}
	view := h.AccessView(auth)
	if err := view.CheckCreate(auth, ns); err != nil {
		denied, ok := err.(*sqlstate.Error)
		if !trustedDestination || !ok || denied.Code != "42501" {
			return err
		}
	}
	if err := access.CheckPersistentCreationNamespace(view.Catalog, ns.Address); err != nil {
		return err
	}
	name := s.Name.Parts[len(s.Name.Parts)-1].Text
	available, err := h.DisplaceAssociatedArray(ns.Address, name)
	if err != nil {
		return err
	}
	if !available || catalog.RelationTypeNameOccupied(view.Catalog, ns.Address, name) {
		return sqlstate.New("42710", fmt.Sprintf(`type "%s" already exists`, name))
	}
	if h.Stage().LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns.Address, Name: name}) != (ids.ObjectAddress{}) {
		return sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, name))
	}
	if len(s.Members) > 1600 {
		return sqlstate.New("54011", "tables can have at most 1600 columns")
	}
	columns := make([]catalog.Column, len(s.Members))
	index := make(map[string]int, len(columns))
	invalidMember := false
	for i, member := range s.Members {
		if err := h.Context().Err(); err != nil {
			return err
		}
		if _, exists := index[member.Name]; exists {
			return sqlstate.New("42701", fmt.Sprintf(`column "%s" specified more than once`, member.Name))
		}
		index[member.Name] = i
		if member.TypeName.Name == "record" && (member.TypeName.Schema == nil || member.TypeName.Schema.Text == "pg_catalog") {
			return sqlstate.New("42P16", fmt.Sprintf(`column "%s" has pseudo-type record`, member.Name))
		}
		// CREATE TYPE member semantic errors have no SQL input location; syntax
		// errors remain parser-owned and retain their exact original position.
		raw := member.TypeName
		raw.Pos = parser.Position{}
		usage, err := ResolveCompositeAttributeType(h, raw)
		if err != nil {
			return err
		}
		if usage.Type.IsBuiltinGeometryCompanion() {
			unsupported, err := compositeGeometryCompanionUnsupported(h, raw, usage.Type)
			if err != nil {
				return err
			}
			if unsupported {
				return sqlstate.New("0A000", "unsupported column type")
			}
			invalidMember = true
		} else if usage.Type.IsBuiltinRefcursorCompanion() {
			invalidMember = true
		} else if usage.Type.IsBuiltinTSVectorCompanion() {
			// Preserve bracket spelling's rejection in private row-type validation.
			usage.Type = sqltype.LookupArray(usage.Type.ID(), usage.Type.Name(), usage.Type.Element())
		}
		if err := sqltype.CheckStoredColumn(member.Name, usage); err != nil {
			return err
		}
		collation := member.Collation
		if collation != nil {
			copy := *collation
			copy.Parts = append([]parser.Identifier(nil), collation.Parts...)
			copy.Parts[0].Pos = parser.Position{}
			collation = &copy
		}
		usage, err = h.ResolveColumnCollation(usage, collation)
		if err != nil {
			return err
		}
		ref := ddl.ObjectRef(h, auth, ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(usage.Type.ID())})
		if err := view.CanUse(auth, ref); err != nil {
			return err
		}
		h.AddDomainBase(view.Catalog.Get(ref.Address))
		columns[i] = catalog.Column{Name: member.Name, Usage: usage, DeclaredDimensions: int16(len(raw.ArrayBounds)), Nullable: true, NullabilityKnown: true}
	}
	if err := h.CheckCreationTablespace(auth, "", false); err != nil {
		return err
	}
	if invalidMember {
		return fmt.Errorf("invalid composite member")
	}
	relation, err := h.NewCompositeRelation(ns.Address, name, view.State.CurrentUser, columns, index)
	if err != nil {
		return err
	}
	if err := h.StageRowType(relation); err != nil {
		return err
	}
	ddl.RecordCommand(h.Stage(), "CREATE TYPE", ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(relation.RowType)})
	return h.Stage().Create(relation)
}

// ResolveCompositeAttributeType preserves early lookup rejection for direct
// ordinary-only companion names and for int4range bracket spellings. Refcursor
// and tsvector bracket spellings still reach the caller's later validation.
func ResolveCompositeAttributeType(h ddl.ColumnTypeResolver, raw parser.TypeName) (sqltype.Usage, error) {
	decorated := len(raw.Modifiers) != 0 || len(raw.ArrayBounds) != 0
	if decorated && raw.Name == "_refcursor" {
		// Preserve the builtin direct-name check before resolving modifiers.
		bare := raw
		bare.Modifiers, bare.ArrayBounds = nil, nil
		if usage, err := h.ResolveType(bare); err == nil &&
			(usage.Type.IsBuiltinRefcursorCompanion() || usage.Type.IsHstoreCompanion()) {
			return sqltype.Usage{}, TypeDiagnostic(raw, "0A000", "unsupported column type")
		}
	}
	if decorated && (raw.Name == "_tsvector" || raw.Name == "_int4range") {
		bare := raw
		bare.Modifiers, bare.ArrayBounds = nil, nil
		if usage, err := h.ResolveType(bare); err == nil && usage.Type.IsBuiltinTextStorageCompanion() {
			return sqltype.Usage{}, TypeDiagnostic(raw, "0A000", "unsupported column type")
		}
	}
	usage, err := h.ResolveType(raw)
	if err == nil {
		if usage.Type.IsHstoreCompanion() ||
			usage.Type.IsBuiltinInt4RangeCompanion() ||
			len(raw.ArrayBounds) == 0 && (usage.Type.IsBuiltinRefcursorCompanion() || usage.Type.IsBuiltinTSVectorCompanion()) {
			return sqltype.Usage{}, TypeDiagnostic(raw, "0A000", "unsupported column type")
		}
		return usage, nil
	}
	// Direct hstore companions are generated names and have neither typmods
	// nor a further array association. On a failed decorated declaration,
	// confirm the bare name to retain the earlier lookup-only error without
	// probing unrelated successful declarations.
	if decorated && len(raw.Name) != 0 && raw.Name[0] == '_' && raw.Name != "_refcursor" {
		bare := raw
		bare.Modifiers, bare.ArrayBounds = nil, nil
		if named, bareErr := h.ResolveType(bare); bareErr == nil && named.Type.IsHstoreCompanion() {
			return sqltype.Usage{}, TypeDiagnostic(raw, "0A000", "unsupported column type")
		}
	}
	return sqltype.Usage{}, err
}

// compositeGeometryCompanionUnsupported preserves explicit composite
// declarations' exclusion of the builtin geometry companions, which are
// concrete only for ordinary storage. Direct companion names and circle/lseg
// element arrays were unsupported column types; the other bracket spellings
// were lookup-only members that composite construction rejected.
func compositeGeometryCompanionUnsupported(h StageHost, raw parser.TypeName, companion *sqltype.Descriptor) (bool, error) {
	if element := companion.Element().ID(); element == sqltype.Circle || element == sqltype.Lseg || len(raw.ArrayBounds) == 0 {
		return true, nil
	}
	named := raw
	named.ArrayBounds = nil
	usage, err := h.ResolveType(named)
	if err != nil {
		return false, err
	}
	return usage.Type.IsArray(), nil
}
