package fdw

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// StageTable stages CREATE or DROP FOREIGN TABLE. CREATE stages the table
// through table.StageCreateTable and returns its table validator followed by
// ordered raw configured-column schedules, prepared only at each column's turn.
// DROP returns roots whose dependents the engine stages.
// A nil, nil, nil result means there is nothing to publish.
func StageTable(h Host, auth ddl.Authority, s *parser.ForeignDDL, input sqltype.InputEnvironment) ([]Validation, []ids.ObjectAddress, error) {
	return StageTableUsing(h, auth, s, input, nil)
}

// StageTableUsing keeps SQL/MED admission and validator schedules common while
// allowing the hierarchy owner to construct a partition in this same stage.
func StageTableUsing(
	h Host,
	auth ddl.Authority,
	s *parser.ForeignDDL,
	input sqltype.InputEnvironment,
	create func(*parser.CreateTable, ids.ObjectAddress) error,
) ([]Validation, []ids.ObjectAddress, error) {
	if s.Action == "drop" {
		return stageTableDrop(h, auth, s)
	}
	view := h.AccessView(auth)
	ns, err := h.ExistingCreationNamespace(auth, s.Name)
	if err != nil {
		return nil, nil, err
	}
	if err = view.CheckCreate(auth, ns); err != nil {
		return nil, nil, ddl.CreationError(err, s.Name)
	}
	key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns.Address, Name: s.Name.Parts[len(s.Name.Parts)-1].Text}
	if h.Stage().LookupName(key) != (ids.ObjectAddress{}) {
		if s.IfNotExists {
			h.EmitNotice(session.LevelNotice, session.ExistingRelation(key.Name))
			return nil, nil, nil
		}
		return nil, nil, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, key.Name))
	}
	server, err := Find(view.Catalog, ids.ForeignServerClassID, s.Server.Text)
	if err != nil {
		return nil, nil, err
	}
	if err = ddl.Check(h, auth, access.Requirement{Object: ObjectRef(view, server), Privileges: authorization.UsagePrivilege}); err != nil {
		return nil, nil, err
	}
	if err = checkTableDeclaration(s.Table); err != nil {
		return nil, nil, err
	}
	syntax := TableSyntax(s.Table)
	if create != nil {
		err = create(syntax, ns.Address)
	} else {
		err = table.StageCreateTable(h, auth, syntax, ns.Address, view.State.CurrentUser, input, nil, catalog.ForeignRelation)
	}
	if err != nil {
		return nil, nil, err
	}
	d, ok := h.Stage().Get(h.Stage().LookupName(key)).(*catalog.Relation)
	if !ok {
		return nil, nil, fmt.Errorf("stuntgres: missing staged foreign relation")
	}
	d.RelationKind = catalog.ForeignRelation
	d.Foreign = &catalog.ForeignTableDefinition{Server: server.Address(), Columns: make(map[int32][]catalog.ForeignOption)}
	d.Foreign.Options, err = transformOptions(nil, s.Options)
	if err != nil {
		return nil, nil, err
	}
	wrapper, ok := view.Catalog.Foreign(server.Wrapper)
	if !ok {
		return nil, nil, fmt.Errorf("stuntgres: missing foreign-data wrapper")
	}
	h.AddDomainBase(server)
	h.AddDomainBase(wrapper)
	job, err := stageValidatorJob(h, wrapper, catalog.ForeignTable, d.Foreign.Options)
	if err != nil {
		return nil, nil, err
	}
	jobs := []Validation{job}
	for _, attribute := range d.Attributes {
		column := d.Columns[d.IndexForAttribute(attribute)]
		raw := s.ColumnOptions[column.Name]
		if len(raw) == 0 {
			continue
		}
		jobs = append(jobs, Validation{Attribute: attribute, raw: raw, wrapper: wrapper.Address()})
	}
	return jobs, nil, nil
}

// stageTableDrop stages DROP FOREIGN TABLE: IF EXISTS skips missing names
// with a notice, every target must be a foreign table its actor owns.
func stageTableDrop(h Host, auth ddl.Authority, s *parser.ForeignDDL) ([]Validation, []ids.ObjectAddress, error) {
	view := h.AccessView(auth)
	var roots []ids.ObjectAddress
	for _, name := range s.Names {
		ref, err := h.ResolveRelation(auth, name)
		if err != nil {
			if s.IfExists && table.RenameMissing(err) {
				ddl.Notice(h, "00000", fmt.Sprintf(`foreign table "%s" does not exist, skipping`, catalog.ObjectNameText(name)))
				continue
			}
			if table.RenameMissing(err) {
				return nil, nil, sqlstate.New("42704", fmt.Sprintf(`foreign table "%s" does not exist`, catalog.ObjectNameText(name)))
			}
			return nil, nil, err
		}
		d := view.Catalog.MustRelation(ref.Address)
		if d.RelationKind != catalog.ForeignRelation {
			diagnostic := sqlstate.New("42809", fmt.Sprintf(`"%s" is not a foreign table`, d.Name()))
			if d.RelationKind == catalog.TableRelation || d.RelationKind == catalog.PartitionedRelation {
				diagnostic.Hint = "Use DROP TABLE to remove a table."
			}
			return nil, nil, diagnostic
		}
		if err := ddl.Check(h, auth, access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
			return nil, nil, err
		}
		if err := h.SelectDropRoot(ref, false); err != nil {
			return nil, nil, err
		}
		roots = append(roots, d.Address())
	}
	return nil, roots, nil
}
