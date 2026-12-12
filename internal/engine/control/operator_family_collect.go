package control

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

func isDumpOperatorFamily(d catalog.Descriptor) bool {
	switch d.(type) {
	case *catalog.OperatorClass, *catalog.OperatorFamily, *catalog.OperatorFamilyOperator, *catalog.OperatorFamilySupport:
		return true
	}
	return false
}
func collectOperatorFamilyDump(_ context.Context, c *dumpCollection, _ ids.ObjectAddress, d catalog.Descriptor) error {
	if origin := catalog.DescriptorOrigin(d); origin != nil {
		if class, ok := d.(*catalog.OperatorClass); ok && origin.Installation.Implementation == extension.StockIntarray &&
			origin.Declaration == extension.IntarrayGINClassSlot {
			// Keep this class only until the replay owner has selected its products.
			c.OperatorFamilies = append(c.OperatorFamilies, class)
		}
		if f, ok := d.(*catalog.OperatorFamily); ok {
			extension.VisitIntarrayGiSTLooseMembers(c.Catalog, f, func(stock catalog.Descriptor, left, right ids.OID, number int16, support, recreated bool) {
				if stock != nil {
					if c.stockFamilyMembers == nil {
						c.stockFamilyMembers = make(map[ids.ObjectAddress]bool)
					}
					c.stockFamilyMembers[stock.Address()] = true
				} else if recreated {
					c.operatorFamilyDrops = append(c.operatorFamilyDrops, index.OperatorFamilyMemberDrop{
						Family: f.Address(), Left: left, Right: right, Number: number, Function: support,
					})
				}
			})
		}
		return nil
	}
	if catalog.SameOperatorFamilyMember(d, c.recreatedFamilyMembers[d.Address()]) {
		return nil
	}
	var family ids.OID
	switch d := d.(type) {
	case *catalog.OperatorFamilyOperator:
		family = d.Family
	case *catalog.OperatorFamilySupport:
		family = d.Family
	}
	if family != 0 {
		owner, ok := c.Catalog.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: family})
		if ok && catalog.DescriptorOrigin(owner) != nil {
			installation, genuine := catalog.OriginInstallation(owner)
			if !genuine {
				return nil
			}
			switch installation.Implementation {
			case extension.StockBtreeGiST, extension.StockPgTrgm, extension.StockSeg:
			case extension.StockHstore:
				if extension.HstoreRecipeFamilyMember(c.Catalog, owner, d) {
					return nil
				}
			case extension.StockLtree:
				if extension.LtreeRecipeFamilyMember(c.Catalog, owner, d) {
					return nil
				}
			case extension.StockIntarray:
				if owner.Origin.Declaration == extension.IntarrayGINFamilySlot {
					break
				}
				if !extension.IsIntarrayGiSTFamily(owner) {
					return nil
				}
				internal := catalog.OperatorFamilyMemberOwner(d)
				if internal.ClassID == ids.OperatorClassCatalogID && catalog.DescriptorOrigin(c.Catalog.Get(internal)) != nil {
					return nil // The installed class creates its own INTERNAL members.
				}
			default:
				return nil
			}
		}
		if ok {
			if ns, ok := c.Catalog.Namespace(owner.Namespace()); ok && ns.Temporary != (ids.SessionToken{}) {
				return nil
			}
		}
	}
	if class, ok := d.(*catalog.OperatorClass); ok {
		if err := catalog.Validate(catalog.OperatorClassProvider{}, c.Catalog, class); err != nil {
			return err
		}
		if !catalog.OperatorClassSeeded(class) || catalog.OperatorClassSeedModified(class) {
			c.OperatorFamilies = append(c.OperatorFamilies, class)
		}
		return nil
	}
	if err := catalog.Validate(catalog.OperatorFamilyProvider{Class: d.Address().ClassID}, c.Catalog, d); err != nil {
		return err
	}
	include := !catalog.OperatorFamilySeeded(d)
	if family, ok := d.(*catalog.OperatorFamily); ok {
		include = include || catalog.OperatorFamilySeedModified(family)
	}
	if include {
		c.OperatorFamilies = append(c.OperatorFamilies, d)
	}
	return nil
}

// CREATE EXTENSION regenerates the installed class's recipe member rows.
// Ordinary loose additions, even to the same family and with the same support
// number for different types, keep their own independent declaration events.
func (s *dumpScript) prepareIntarrayGINFamilies() error {
	var emitted map[ids.ObjectAddress]bool
	for _, d := range s.OperatorFamilies {
		class, ok := d.(*catalog.OperatorClass)
		if !ok || class.Origin == nil {
			continue
		}
		bindings, family, err := extension.IntarrayGINClassRecipe(s.Catalog, class)
		if err != nil {
			return err
		}
		if emitted == nil {
			emitted = make(map[ids.ObjectAddress]bool)
		}
		emitted[class.Address()] = true
		strategies := [...]struct {
			number      int16
			left, right ids.OID
			operator    ids.OID
		}{
			{3, 1007, 1007, bindings.Operators[0]},
			{6, 2277, 2277, bindings.Operators[1]},
			{7, 1007, 1007, bindings.Operators[2]},
			{8, 1007, 1007, bindings.Operators[3]},
			{20, 1007, bindings.QueryType, bindings.Operators[4]},
		}
		for _, strategy := range strategies {
			if member, ok := s.Catalog.FamilyOperator(class.Family, strategy.left, strategy.right, strategy.number, 's'); ok && member.Operator == strategy.operator {
				emitted[member.Address()] = true
			}
		}
		for i, function := range bindings.Support {
			if member, ok := s.Catalog.FamilySupport(class.Family, 1007, 1007, int16(i+1)); ok && member.Function == function {
				emitted[member.Address()] = true
			}
		}
		if family.Origin == nil {
			if emitted[family.Address()] {
				return extension.InvalidProviderDescriptor()
			}
			emitted[family.Address()] = true
			if s.installation.intarrayGINFamilies == nil {
				s.installation.intarrayGINFamilies = make(map[*catalog.Installation]*catalog.OperatorFamily)
			}
			s.installation.intarrayGINFamilies[class.Origin.Installation] = family
		}
	}
	if len(emitted) != 0 {
		s.OperatorFamilies = slices.DeleteFunc(s.OperatorFamilies, func(d catalog.Descriptor) bool {
			return emitted[d.Address()]
		})
	}
	return nil
}

func (c *dumpCollection) finishOperatorFamilyCollection() {
	if len(c.stockFamilyMembers) != 0 {
		c.OperatorFamilies = slices.DeleteFunc(c.OperatorFamilies, func(d catalog.Descriptor) bool {
			return c.stockFamilyMembers[d.Address()]
		})
	}
}

// The installed family's final name exists in the installation prefix. Free
// its released keys there; replacements and additions then use the ordinary
// declaration graph (which can wait on user-owned routines, types and operators).
func (s *dumpScript) renderOperatorFamilyDrops() error {
	if len(s.operatorFamilyDrops) == 0 {
		return nil
	}
	drops := make([]string, 0, len(s.operatorFamilyDrops))
	for _, drop := range s.operatorFamilyDrops {
		sql, err := drop.SQL(Presenter{}, s.Catalog)
		if err != nil {
			return err
		}
		drops = append(drops, sql)
	}
	slices.Sort(drops)
	s.installation.statements = append(s.installation.statements, drops...)
	return nil
}
