package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

type installedTypeUser interface {
	usesInstalledTypes(*catalog.Procedure) bool
}

func usesInstalledTypes(d *catalog.Procedure) bool {
	user, ok := d.Implementation.(installedTypeUser)
	return ok && user.usesInstalledTypes(d)
}

// ProcedureRemapper maps the original declaration graph without resolving its
// addresses through a newer catalog root. The memo is shared by all consumers
// in one replacement.
func ProcedureRemapper(
	descriptor func(catalog.Descriptor) (catalog.Descriptor, error),
	principal catalog.ProcedureRemapper,
	prepare func(*catalog.Procedure) error,
) catalog.ProcedureRemapper {
	procedures := make(map[*catalog.Procedure]*catalog.Procedure)
	var procedure catalog.ProcedureRemapper
	procedure = func(p *catalog.Procedure) (*catalog.Procedure, error) {
		if p == nil {
			return nil, nil
		}
		if n := procedures[p]; n != nil {
			return n, nil
		}
		original := p
		if principal != nil {
			var err error
			p, err = principal(p)
			if err != nil {
				return nil, err
			}
		}
		if n := procedures[p]; n != nil {
			procedures[original] = n
			return n, nil
		}
		mapped, err := descriptor(p)
		if err != nil {
			return nil, err
		}
		remapped := mapped.(*catalog.Procedure)
		if len(p.Body) == 0 && prepare == nil {
			procedures[original] = remapped
			return remapped, nil
		}
		n := *remapped
		procedures[original] = &n
		procedures[&n] = &n
		if prepare != nil {
			if err := prepare(&n); err != nil {
				return nil, err
			}
		}
		n.Body = append([]catalog.RoutineBodyEdge(nil), p.Body...)
		for i := range p.Body {
			var err error
			// Principal remapping has its own memo; recurse from the source
			// graph so composition never reapplies a domain conversion.
			n.Body[i].Routine, err = procedure(original.Body[i].Routine)
			if err != nil {
				return nil, err
			}
		}
		return &n, nil
	}
	return procedure
}

func remapDescriptor(
	d catalog.Descriptor,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	installation func(*catalog.Installation) *catalog.Installation,
) catalog.Descriptor {
	r := descriptorRemap{mapping: mapping, installation: installation}
	switch d := d.(type) {
	case *catalog.Transform:
		return r.remapTransformDescriptor(d)
	case *catalog.EventTrigger:
		return r.remapEventTriggerDescriptor(d)
	case *catalog.Language:
		return r.remapLanguageDescriptor(d)
	case *catalog.Type:
		return r.remapTypeDescriptor(d)
	case *catalog.Relation:
		return r.remapRelationDescriptor(d)
	case *catalog.Extension:
		return r.remapExtensionDescriptor(d)
	case *catalog.Procedure:
		return r.remapProcedureDescriptor(d)
	case *catalog.OperatorClass:
		return r.remapOperatorClassDescriptor(d)
	case *catalog.OperatorFamily:
		return r.remapOperatorFamilyDescriptor(d)
	case *catalog.OperatorFamilyOperator, *catalog.OperatorFamilySupport:
		return r.remapOperatorFamilyMemberDescriptor(d)
	case *catalog.Operator:
		return r.remapOperatorDescriptor(d)
	case *catalog.TSTemplate:
		return r.remapTSTemplateDescriptor(d)
	case *catalog.TSParser:
		return r.remapTSParserDescriptor(d)
	case *catalog.TSConfiguration:
		return r.remapTSConfigurationDescriptor(d)
	case *catalog.TSDictionary:
		return r.remapTSDictionaryDescriptor(d)
	case *catalog.Namespace:
		return r.remapNamespaceDescriptor(d)
	case *catalog.AccessMethod:
		return r.remapAccessMethodDescriptor(d)
	case *catalog.Collation:
		return r.remapCollationDescriptor(d)
	case *catalog.Conversion:
		return r.remapConversionDescriptor(d)
	case *catalog.ForeignObject:
		return r.remapForeignObjectDescriptor(d)
	case *catalog.Cast:
		return r.remapCastDescriptor(d)
	}
	return d
}
