package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoTriggeredUpdateColumnsOID is the native source identity, distinct from
// the canonical row type and PostgreSQL's allocator-dependent relation identity.
const InfoTriggeredUpdateColumnsOID ids.OID = 16261

func captureInfoTriggeredUpdateColumns(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, InfoTriggeredUpdateColumnsOID); err != nil {
		return nil, err
	}
	if in.CatalogOwner != in.Catalog.CatalogOwner() || len(in.Source.Columns) != 7 || len(in.Source.Attributes) != 7 {
		return nil, fmt.Errorf("stuntgres: invalid triggered_update_columns source")
	}
	identifier, ok := in.Catalog.LookupType(13248)
	physical, present := in.Catalog.LookupType(sqltype.Name)
	if !ok || !present || !identifier.IsDomain() || identifier.DomainBase().Type != physical {
		return nil, fmt.Errorf("stuntgres: invalid triggered_update_columns source domain")
	}
	usage := identifier.Usage()
	for i, column := range in.Source.Columns {
		if column.Usage != usage || in.Source.Attributes[i] != int32(i+1) {
			return nil, fmt.Errorf("stuntgres: invalid triggered_update_columns source columns")
		}
	}

	rows := make([][]sqltype.Value, 0)
	database := in.Runtime.DatabaseName()
	principal := in.Runtime.CurrentPrincipal()
	temporary := in.Runtime.TemporaryOwner()
	for address, relation := range in.Catalog.Relations() {
		if err := in.Context.Err(); err != nil {
			return nil, err
		}
		if !relation.HasTriggers() {
			continue
		}
		namespace, ok := in.Catalog.Namespace(relation.Namespace())
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing triggered_update_columns namespace")
		}
		if namespace.Temporary != (ids.SessionToken{}) && namespace.Temporary != temporary {
			continue
		}
		var owner, ownerChecked bool
		err := relation.VisitTriggers(func(f catalog.TriggerFact) error {
			if err := in.Context.Err(); err != nil {
				return err
			}
			if len(f.UpdateColumns) == 0 {
				return nil
			}
			if !ownerChecked {
				var err error
				owner, err = in.Roles.InheritsRole(principal, relation.Owner)
				if err != nil {
					return err
				}
				ownerChecked = true
			}
			for _, attribute := range f.UpdateColumns {
				if err := in.Context.Err(); err != nil {
					return err
				}
				slot := relation.IndexForAttribute(attribute)
				if slot < 0 || slot >= len(relation.Columns) {
					return fmt.Errorf("stuntgres: missing triggered_update_columns attribute")
				}
				if !owner {
					address.SubID = attribute
					rights, err := in.Runtime.Effective(in.Ref.Domain().Ref(in.Ref.Epoch, address), false)
					if err != nil {
						return err
					}
					if rights&(authorization.InsertPrivilege|authorization.UpdatePrivilege|authorization.ReferencesPrivilege) == 0 {
						continue
					}
				}
				row := make([]sqltype.Value, 7)
				for i, text := range [7]string{database, namespace.Name(), f.Name, database, namespace.Name(), relation.Name(), relation.Columns[slot].Name} {
					value, err := identifier.Wrap(sqltype.String(physical, text))
					if err != nil {
						return err
					}
					row[i] = value
				}
				rows = append(rows, row)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}
