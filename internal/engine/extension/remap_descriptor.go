package extension

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type descriptorRemap struct {
	mapping      map[ids.ObjectAddress]ids.ObjectAddress
	installation func(*catalog.Installation) *catalog.Installation
}

type procedureRemapPolicy interface {
	remapProcedure(n, d *catalog.Procedure, address func(ids.ObjectAddress) ids.ObjectAddress)
}

func (r descriptorRemap) address(a ids.ObjectAddress) ids.ObjectAddress {
	if next, ok := r.mapping[a]; ok {
		return next
	}
	return a
}

func (r descriptorRemap) origin(o *catalog.InstalledOrigin) *catalog.InstalledOrigin {
	if o == nil {
		return nil
	}
	i := r.installation(o.Installation)
	if i == o.Installation {
		return o
	}
	n := *o
	n.Installation = i
	return &n
}

func (r descriptorRemap) remapTransformDescriptor(d *catalog.Transform) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(d.Address())
	n.Type, n.Language, n.From, n.To = r.address(d.Type), r.address(d.Language), r.address(d.From), r.address(d.To)
	return &n
}

func (r descriptorRemap) remapEventTriggerDescriptor(d *catalog.EventTrigger) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(d.Address())
	n.Extension = r.address(d.Extension)
	if n.ObjectAddress == d.ObjectAddress && n.Extension == d.Extension {
		return d
	}
	return &n
}

func (r descriptorRemap) remapLanguageDescriptor(d *catalog.Language) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(d.Address())
	n.Extension = r.address(d.Extension)
	n.Origin = r.origin(d.Origin)
	n.Call, n.Inline, n.Validator = r.address(d.Call), r.address(d.Inline), r.address(d.Validator)
	if n.ObjectAddress == d.ObjectAddress &&
		n.Call == d.Call &&
		n.Inline == d.Inline &&
		n.Validator == d.Validator &&
		n.Extension == d.Extension &&
		n.Origin == d.Origin {
		return d
	}
	return &n
}

func (r descriptorRemap) remapTypeDescriptor(d *catalog.Type) catalog.Descriptor {
	next := r.address(d.Extension)
	o := r.origin(d.Origin)
	if next == d.Extension && o == d.Origin {
		return d
	}
	n := *d
	n.Extension = next
	n.Origin = o
	return &n
}

func (r descriptorRemap) remapRelationDescriptor(d *catalog.Relation) catalog.Descriptor {
	var addresses []ids.ObjectAddress
	for i, a := range d.AutoExtensions {
		next := r.address(a)
		if next != a && addresses == nil {
			addresses = append([]ids.ObjectAddress(nil), d.AutoExtensions...)
		}
		if addresses != nil {
			addresses[i] = next
		}
	}
	if addresses == nil && r.address(d.Extension) == d.Extension {
		return d
	}
	if addresses != nil {
		sort.Slice(addresses, func(i, j int) bool { return addresses[i].ObjectID < addresses[j].ObjectID })
	}
	n := *d
	n.Extension = r.address(d.Extension)
	if addresses != nil {
		n.AutoExtensions = addresses
	}
	return &n
}

func (r descriptorRemap) remapExtensionDescriptor(d *catalog.Extension) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.TargetNamespace = r.address(n.TargetNamespace)
	n.Installation = r.installation(d.Installation)
	var members []ids.ObjectAddress
	for i, a := range d.Members {
		mapped := r.address(a)
		if mapped != a && members == nil {
			members = slices.Clone(d.Members)
		}
		if members != nil {
			members[i] = mapped
		}
	}
	if members != nil {
		n.Members = members
	}
	if n.Address() == d.Address() && n.TargetNamespace == d.TargetNamespace && members == nil && n.Installation == d.Installation {
		return d
	}
	return &n
}

func (r descriptorRemap) remapProcedureDescriptor(d *catalog.Procedure) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.ObjectNamespace = r.address(n.Namespace())
	n.Extension = r.address(n.Extension)
	n.Origin = r.origin(d.Origin)
	n.Dictionary = r.address(n.Dictionary)
	n.Language = r.address(d.Language)
	if len(d.DeclarationDependencies) != 0 {
		copied := false
		for i, old := range d.DeclarationDependencies {
			base := old
			base.SubID = 0
			next := r.address(base)
			next.SubID = old.SubID
			if next != old {
				if !copied {
					n.DeclarationDependencies = append([]ids.ObjectAddress(nil), d.DeclarationDependencies...)
					copied = true
				}
				n.DeclarationDependencies[i] = next
			}
		}
	}
	if d.Aggregate != nil && d.DynamicCallable() {
		owned := *d.Aggregate
		owned.Definition.Function = n.Address().ObjectID
		for i, oid := range owned.Definition.Functions {
			owned.Definition.Functions[i] = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}).ObjectID
		}
		owned.Definition.TransitionType = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: owned.Definition.TransitionType}).ObjectID
		if owned.Definition.MovingType != 0 {
			owned.Definition.MovingType = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: owned.Definition.MovingType}).ObjectID
		}
		if owned.Definition.SortOperator != 0 {
			owned.Definition.SortOperator = r.address(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: owned.Definition.SortOperator}).ObjectID
		}
		if d.Aggregate.BinaryRecipe != nil {
			original := d.Aggregate.BinaryRecipe
			var recipe *catalog.AggregateBinaryRecipe
			for i, old := range original.Casts {
				next := old
				next.Source = sqltype.ID(r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.Source)}).ObjectID)
				next.Target = sqltype.ID(r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.Target)}).ObjectID)
				if next != old {
					if recipe == nil {
						recipe = &catalog.AggregateBinaryRecipe{Casts: append([]catalog.Cast(nil), original.Casts...)}
					}
					recipe.Casts[i] = next
				}
			}
			if recipe != nil {
				owned.BinaryRecipe = recipe
			}
		}
		n.Aggregate = &owned
		n.Result = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: d.Result}).ObjectID
		if n.Signature != "" {
			n.Signature = remapSignatureTypeOIDs(n.Signature, r.address, true)
		}
	} else {
		n.Aggregate = remapOwnedAggregate(d.Aggregate, n.Address(), r.mapping)
	}
	if usesInstalledTypes(d) || n.RangeConstructor != nil {
		n.Result = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Result}).ObjectID
		n.Signature = remapSignatureTypeOIDs(n.Signature, r.address, false)
	}
	if policy, ok := d.Implementation.(procedureRemapPolicy); ok {
		policy.remapProcedure(&n, d, r.address)
	}
	if n.Address() == d.Address() &&
		n.Namespace() == d.Namespace() &&
		n.Extension == d.Extension &&
		n.Dictionary == d.Dictionary &&
		n.Signature == d.Signature &&
		n.Result == d.Result &&
		n.Aggregate == d.Aggregate &&
		n.Origin == d.Origin {
		return d
	}
	return &n
}

func remapSignatureTypeOIDs(signature catalog.ProcedureSignature,
	address func(ids.ObjectAddress) ids.ObjectAddress, canonical bool) catalog.ProcedureSignature {
	if canonical {
		parts := strings.Split(string(signature), ",")
		for i, part := range parts {
			if oid, err := strconv.ParseUint(part, 10, 32); err == nil {
				parts[i] = strconv.FormatUint(uint64(address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(oid)}).ObjectID), 10)
			}
		}
		return catalog.ProcedureSignature(strings.Join(parts, ","))
	}
	var parts []string
	i := 0
	for part := range strings.SplitSeq(string(signature), ",") {
		if oid, err := strconv.ParseUint(part, 10, 32); err == nil {
			mapped := address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(oid)}).ObjectID
			if mapped != ids.OID(oid) {
				if parts == nil {
					parts = strings.Split(string(signature), ",")
				}
				parts[i] = strconv.FormatUint(uint64(mapped), 10)
			}
		}
		i++
	}
	if parts == nil {
		return signature
	}
	return catalog.ProcedureSignature(strings.Join(parts, ","))
}

func (r descriptorRemap) remapOperatorClassDescriptor(d *catalog.OperatorClass) catalog.Descriptor {
	n := catalog.RemapOperatorClass(d, r.mapping)
	o := r.origin(d.Origin)
	if o == d.Origin {
		return n
	}
	if n == d {
		copy := *d
		n = &copy
	}
	n.Origin = o
	return n
}

func (r descriptorRemap) remapOperatorFamilyDescriptor(d *catalog.OperatorFamily) catalog.Descriptor {
	n := catalog.RemapOperatorFamily(d, r.mapping).(*catalog.OperatorFamily)
	o := r.origin(d.Origin)
	if o == d.Origin {
		return n
	}
	if n == d {
		copy := *d
		n = &copy
	}
	n.Origin = o
	return n
}

func (r descriptorRemap) remapOperatorFamilyMemberDescriptor(d catalog.Descriptor) catalog.Descriptor {
	return catalog.RemapOperatorFamily(d, r.mapping)
}

func (r descriptorRemap) remapOperatorDescriptor(d *catalog.Operator) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.ObjectAddress)
	n.ObjectNamespace = r.address(n.ObjectNamespace)
	n.Extension = r.address(n.Extension)
	n.Origin = r.origin(d.Origin)
	n.Left = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Left}).ObjectID
	n.Right = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Right}).ObjectID
	n.Result = r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Result}).ObjectID
	n.Function = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: n.Function}).ObjectID
	n.Commutator = r.address(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: n.Commutator}).ObjectID
	n.Negator = r.address(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: n.Negator}).ObjectID
	n.Restriction = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: n.Restriction}).ObjectID
	n.Join = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: n.Join}).ObjectID
	if n == *d {
		return d
	}
	return &n
}

func (r descriptorRemap) remapTSTemplateDescriptor(d *catalog.TSTemplate) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.ObjectNamespace = r.address(n.Namespace())
	n.Extension = r.address(n.Extension)
	n.Origin = r.origin(d.Origin)
	n.Init = r.address(n.Init)
	n.Lexize = r.address(n.Lexize)
	if n.ObjectAddress == d.ObjectAddress &&
		n.ObjectNamespace == d.ObjectNamespace &&
		n.Extension == d.Extension &&
		n.Origin == d.Origin &&
		n.Init == d.Init &&
		n.Lexize == d.Lexize {
		return d
	}
	return &n
}

func (r descriptorRemap) remapTSParserDescriptor(d *catalog.TSParser) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.ObjectNamespace = r.address(n.Namespace())
	n.Extension = r.address(n.Extension)
	n.Start = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Start}).ObjectID
	n.Token = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Token}).ObjectID
	n.End = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.End}).ObjectID
	if d.Headline != 0 {
		n.Headline = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Headline}).ObjectID
	}
	n.LexType = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.LexType}).ObjectID
	return &n
}

func (r descriptorRemap) remapTSConfigurationDescriptor(d *catalog.TSConfiguration) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.ObjectNamespace = r.address(n.Namespace())
	n.Extension = r.address(d.Extension)
	n.Parser = r.address(n.Parser)
	n.Mappings = catalog.CloneTSMappings(d.Mappings)
	for i := range n.Mappings {
		for j, a := range n.Mappings[i].Dictionaries {
			n.Mappings[i].Dictionaries[j] = r.address(a)
		}
	}
	return &n
}

func (r descriptorRemap) remapTSDictionaryDescriptor(d *catalog.TSDictionary) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(n.Address())
	n.ObjectNamespace = r.address(n.Namespace())
	n.Extension = r.address(n.Extension)
	n.Origin = r.origin(d.Origin)
	n.Template = r.address(n.Template)
	n.NormalizerNamespace = r.address(n.NormalizerNamespace)
	if n.ObjectAddress == d.ObjectAddress &&
		n.ObjectNamespace == d.ObjectNamespace &&
		n.Extension == d.Extension &&
		n.Origin == d.Origin &&
		n.Template == d.Template &&
		n.NormalizerNamespace == d.NormalizerNamespace {
		return d
	}
	return &n
}

func (r descriptorRemap) remapNamespaceDescriptor(d *catalog.Namespace) catalog.Descriptor {
	e := r.address(d.Extension)
	if e == d.Extension {
		return d
	}
	n := *d
	n.Extension = e
	return &n
}

func (r descriptorRemap) remapAccessMethodDescriptor(d *catalog.AccessMethod) catalog.Descriptor {
	n := *d
	n.ObjectAddress = r.address(d.Address())
	n.Handler = r.address(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Handler}).ObjectID
	n.Extension = r.address(d.Extension)
	n.Origin = r.origin(d.Origin)
	if n.ObjectAddress == d.ObjectAddress && n.Handler == d.Handler && n.Extension == d.Extension && n.Origin == d.Origin {
		return d
	}
	return &n
}

func (r descriptorRemap) remapCollationDescriptor(d *catalog.Collation) catalog.Descriptor {
	e := r.address(d.Extension)
	if e == d.Extension {
		return d
	}
	n := *d
	n.Extension = e
	return &n
}

func (r descriptorRemap) remapConversionDescriptor(d *catalog.Conversion) catalog.Descriptor {
	e := r.address(d.Extension)
	if e == d.Extension {
		return d
	}
	n := *d
	n.Extension = e
	return &n
}

func (r descriptorRemap) remapForeignObjectDescriptor(d *catalog.ForeignObject) catalog.Descriptor {
	n := *d
	n.Extension = r.address(d.Extension)
	n.Origin = r.origin(d.Origin)
	if n.Extension == d.Extension && n.Origin == d.Origin {
		return d
	}
	return &n
}

func (r descriptorRemap) remapCastDescriptor(d *catalog.Cast) catalog.Descriptor {
	n := *d
	n.OID = r.address(d.Address()).ObjectID
	n.Source = sqltype.ID(r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.Source)}).ObjectID)
	n.Target = sqltype.ID(r.address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.Target)}).ObjectID)
	n.Function, n.InputCast, n.ResultCast = r.address(d.Function), r.address(d.InputCast), r.address(d.ResultCast)
	n.GeneratedRange, n.Extension = r.address(d.GeneratedRange), r.address(d.Extension)
	n.Origin = r.origin(d.Origin)
	if n == *d {
		return d
	}
	return &n
}
