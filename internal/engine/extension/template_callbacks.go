package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

type templateProvider interface {
	templateSlots() (template, helper, members int)
}

func validateTemplate(v catalog.Read, d *catalog.TSTemplate) error {
	if d.Snowball() {
		return catalog.ValidateSnowballTemplate(v, d)
	}
	if d.Pinned() && !SimpleTemplate(d) && !IspellTemplate(d) &&
		!(d.Address().ObjectID == 3730 &&
			d.Implementation == nil &&
			d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3728}) &&
			d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3729})) &&
		!(d.Address().ObjectID == 3742 &&
			d.Implementation == nil &&
			d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3740}) &&
			d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3741})) {
		return InvalidProviderDescriptor()
	}
	for i, a := range [2]ids.ObjectAddress{d.Init, d.Lexize} {
		if i == 0 && a == (ids.ObjectAddress{}) {
			continue
		}
		p, ok := v.Procedure(a)
		if !ok ||
			p.RoutineKind == catalog.ProcedureRoutine ||
			p.Result != 2281 ||
			p.Signature != [2]catalog.ProcedureSignature{catalog.UnaccentInitSignature, catalog.UnaccentLexizeSignature}[i] {
			return InvalidProviderDescriptor()
		}
		if err := ValidateProviderHeader(v, p, ids.ProcedureClassID); err != nil {
			return err
		}
		if v.CatalogOwner() == nil ||
			v.CatalogOwner().Principals == nil ||
			p.Owner.ID() == 0 ||
			p.Owner != v.CatalogOwner().Principals.Principal(p.Owner.ID()) ||
			v.CatalogOwner().Provider(ids.ProcedureClassID) == nil {
			return InvalidProviderDescriptor()
		}
		if err := catalog.Validate(v.CatalogOwner().Provider(ids.ProcedureClassID), v, p); err != nil {
			return err
		}
	}
	if d.Origin == nil {
		if d.Implementation != nil {
			return InvalidProviderDescriptor()
		}
		return nil
	}
	installation, ok := catalog.OriginInstallation(d)
	if !ok || v.Get(d.Address()) != d || v.CatalogOwner() == nil || v.CatalogOwner().Extensions[installation.Provider] != installation.Implementation {
		return InvalidProviderDescriptor()
	}
	provider, ok := installation.Implementation.(templateProvider)
	if !ok {
		return InvalidProviderDescriptor()
	}
	if d.Implementation != installation.Implementation || !installation.Implementation.Versions().CanInstall(installation.Version) {
		return InvalidProviderDescriptor()
	}
	templateSlot, helperSlot, members := provider.templateSlots()
	if d.Origin.Declaration != templateSlot || len(installation.Members) != members {
		return InvalidProviderDescriptor()
	}
	canonical, ok := installation.Declarations[d.Origin.Declaration].(*catalog.TSTemplate)
	if !ok || d.Init != canonical.Init || d.Lexize != canonical.Lexize {
		return InvalidProviderDescriptor()
	}
	for i, a := range [2]ids.ObjectAddress{d.Init, d.Lexize} {
		p, ok := v.Procedure(a)
		if !ok || !catalog.SameInstallation(p, installation) || p.Origin.Declaration != i+helperSlot {
			return InvalidProviderDescriptor()
		}
	}
	return nil
}
