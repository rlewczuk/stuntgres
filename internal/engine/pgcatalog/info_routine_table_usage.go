package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// InfoRoutineTableUsageOID is a native source identity, not a PostgreSQL
// allocator-dependent information-schema relation OID.
const InfoRoutineTableUsageOID ids.OID = 16263

func captureInfoRoutineTableUsage(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if in.Runtime == nil {
		return nil, fmt.Errorf("stuntgres: missing routine_table_usage runtime")
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, InfoRoutineTableUsageOID); err != nil {
		return nil, err
	}
	if in.CatalogOwner != in.Catalog.CatalogOwner() || len(in.Source.Columns) != 9 || len(in.Source.Attributes) != 9 {
		return nil, fmt.Errorf("stuntgres: invalid routine_table_usage source")
	}
	domain, ok := in.Catalog.LookupType(13248)
	base, baseOK := in.Catalog.LookupType(sqltype.Name)
	if !ok || !baseOK || !domain.IsDomain() || domain.DomainBase().Type != base {
		return nil, fmt.Errorf("stuntgres: invalid routine_table_usage identifier domain")
	}
	for i, column := range in.Source.Columns {
		if column.Usage != domain.Usage() || in.Source.Attributes[i] != int32(i+1) {
			return nil, fmt.Errorf("stuntgres: foreign routine_table_usage identifier domain")
		}
	}
	rows := make([][]sqltype.Value, 0)
	for _, descriptor := range in.Catalog.Descriptors() {
		if err := in.Context.Err(); err != nil {
			return nil, err
		}
		routine, ok := descriptor.(*catalog.Procedure)
		if !ok {
			continue
		}
		var seen map[ids.OID]struct{}
		var prefix [7]sqltype.Value
		initialized := false
		var captureErr error
		complete := catalog.VisitProcedureDefinitionDependencies(in.Catalog, in.Catalog, routine, func(reference ids.ObjectAddress) bool {
			captureErr = func() error {
				if err := in.Context.Err(); err != nil {
					return err
				}
				if reference.ClassID != ids.RelationClassID {
					return nil
				}
				address := reference
				address.SubID = 0
				target, ok := in.Catalog.Relation(address)
				if !ok {
					return fmt.Errorf("stuntgres: missing routine_table_usage dependency")
				}
				// Validate every edge before collapsing columns into table pairs.
				// The shared attribute authority admits tableoid only on its supported relation kinds.
				if reference.SubID != 0 && !target.HasSupportedAttribute(reference.SubID) {
					return fmt.Errorf("stuntgres: invalid routine_table_usage dependency attribute")
				}
				if in.Runtime.Pinned(in.Catalog, address) {
					return nil
				}
				switch ClassKind(in.Catalog, target) {
				case "r", "v", "f", "p":
				default:
					return nil
				}
				if _, duplicate := seen[address.ObjectID]; duplicate {
					return nil
				}
				namespace, ok := in.Catalog.Namespace(target.Namespace())
				if !ok {
					return fmt.Errorf("stuntgres: missing routine_table_usage dependency namespace")
				}
				visible, err := in.Roles.InheritsRole(in.Runtime.CurrentPrincipal(), target.Owner)
				if err != nil {
					return err
				}
				if !visible {
					return nil
				}
				if !initialized {
					sourceNamespace, ok := in.Catalog.Namespace(routine.Namespace())
					if !ok {
						return fmt.Errorf("stuntgres: missing routine_table_usage routine namespace")
					}
					database := in.Runtime.DatabaseName()
					for i, text := range [7]string{database, sourceNamespace.Name(), routineSpecificName(routine.Name(), routine.Address().ObjectID), database, sourceNamespace.Name(), routine.Name(), database} {
						prefix[i], err = domain.Wrap(sqltype.String(base, text))
						if err != nil {
							return err
						}
					}
					initialized = true
				}
				row := make([]sqltype.Value, 9)
				copy(row, prefix[:])
				for i, text := range [2]string{namespace.Name(), target.Name()} {
					row[i+7], err = domain.Wrap(sqltype.String(base, text))
					if err != nil {
						return err
					}
				}
				rows = append(rows, row)
				if seen == nil {
					seen = make(map[ids.OID]struct{})
				}
				seen[address.ObjectID] = struct{}{}
				return nil
			}()
			return captureErr == nil
		})
		if captureErr != nil {
			return nil, captureErr
		}
		if !complete {
			return nil, fmt.Errorf("stuntgres: invalid routine_table_usage routine dependency capture")
		}
	}
	return rows, nil
}
