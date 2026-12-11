package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoRoutineColumnUsageOID is a native view identity, not a PostgreSQL allocation.
const InfoRoutineColumnUsageOID ids.OID = 16262

// captureInfoRoutineColumnUsage projects the logical union of direct definition
// edges in SQL bodies and declaration defaults. Only enabled table owners see it.
func captureInfoRoutineColumnUsage(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, InfoRoutineColumnUsageOID); err != nil {
		return nil, err
	}
	if in.CatalogOwner != in.Catalog.CatalogOwner() || len(in.Source.Columns) != 10 {
		return nil, fmt.Errorf("stuntgres: invalid routine_column_usage source")
	}
	domain, ok := in.Catalog.LookupType(13248)
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing routine_column_usage identifier domain")
	}
	base, ok := in.Catalog.LookupType(sqltype.Name)
	if !ok || !domain.IsDomain() || domain.BaseType() != base {
		return nil, fmt.Errorf("stuntgres: invalid routine_column_usage identifier domain")
	}
	usage := domain.Usage()
	for _, column := range in.Source.Columns {
		if column.Usage != usage {
			return nil, fmt.Errorf("stuntgres: invalid routine_column_usage identifier domain")
		}
	}
	rows := make([][]sqltype.Value, 0)
	principal := in.Runtime.CurrentPrincipal()
	database := in.Runtime.DatabaseName()
	for _, descriptor := range in.Catalog.Descriptors() {
		if err := in.Context.Err(); err != nil {
			return nil, err
		}
		routine, ok := descriptor.(*catalog.Procedure)
		if !ok || routine.SQLBody == nil && routine.SQLDefaults == nil || routine.RoutineDefinition() == nil {
			continue
		}
		var seen map[ids.ObjectAddress]struct{}
		var prefix [7]sqltype.Value
		initialized := false
		// Keep the independent payloads and original lifetime-stamped refs. The
		// address-only dependency visitor would discard that validation authority.
		for phase := range 2 {
			var dependencies []catalog.ExpressionDependency
			if phase == 0 && routine.SQLBody != nil {
				dependencies = routine.SQLBody.Dependencies()
			} else if phase == 1 && routine.SQLDefaults != nil {
				dependencies = routine.SQLDefaults.Dependencies()
			}
			for _, dependency := range dependencies {
				if err := in.Context.Err(); err != nil {
					return nil, err
				}
				ref := dependency.Ref
				if dependency.Purpose != catalog.DefinitionDependency || ref.Address.ClassID != ids.RelationClassID {
					continue
				}
				if ref.Domain() != in.Ref.Domain() || ref.Epoch != in.Ref.Epoch {
					return nil, ids.ErrCatalogReplaced
				}
				owner := ref.Address
				owner.SubID = 0
				relation, ok := in.Catalog.Relation(owner)
				if !ok {
					return nil, fmt.Errorf("stuntgres: missing routine_column_usage dependency")
				}
				sub := ref.Address.SubID
				if sub == 0 {
					continue
				}
				var columnName string
				if sub > 0 {
					slot := relation.IndexForAttribute(sub)
					if slot < 0 {
						return nil, fmt.Errorf("stuntgres: invalid routine_column_usage attribute")
					}
					if slot >= len(relation.Columns) {
						return nil, fmt.Errorf("stuntgres: invalid routine_column_usage column layout")
					}
					columnName = relation.Columns[slot].Name
				} else {
					columnName = catalog.SystemAttributeName(sub)
					if columnName == "" || !relation.HasSystemAttributes() {
						return nil, fmt.Errorf("stuntgres: invalid routine_column_usage attribute")
					}
				}
				switch ClassKind(in.Catalog, relation) {
				case "r", "v", "f", "p":
				default:
					continue
				}
				if in.Runtime.Pinned(in.Catalog, owner) {
					continue
				}
				namespace, ok := in.Catalog.Namespace(relation.Namespace())
				if !ok {
					return nil, fmt.Errorf("stuntgres: missing routine_column_usage table namespace")
				}
				routineNamespace, ok := in.Catalog.Namespace(routine.Namespace())
				if !ok {
					return nil, fmt.Errorf("stuntgres: missing routine_column_usage routine namespace")
				}
				// Validate every original ref before DISTINCT, including later
				// stamps at an already emitted address. Revisions may lawfully
				// advance on rename or ownership replacement.
				if _, duplicate := seen[ref.Address]; duplicate {
					continue
				}
				visible, err := in.Roles.InheritsRole(principal, relation.Owner)
				if err != nil {
					return nil, err
				}
				if !visible {
					continue
				}
				if !initialized {
					for i, value := range [7]string{database, routineNamespace.Name(), routineSpecificName(routine.Name(), routine.Address().ObjectID), database, routineNamespace.Name(), routine.Name(), database} {
						prefix[i], err = domain.Wrap(sqltype.String(base, value))
						if err != nil {
							return nil, err
						}
					}
					initialized = true
				}
				row := make([]sqltype.Value, 10)
				copy(row, prefix[:])
				for i, value := range [3]string{namespace.Name(), relation.Name(), columnName} {
					row[i+7], err = domain.Wrap(sqltype.String(base, value))
					if err != nil {
						return nil, err
					}
				}
				rows = append(rows, row)
				if seen == nil {
					seen = make(map[ids.ObjectAddress]struct{})
				}
				seen[ref.Address] = struct{}{}
			}
		}
	}
	return rows, nil
}
