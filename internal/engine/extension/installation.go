package extension

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// ValidateCurrentInstallation checks released provenance and current reciprocal
// membership independently. Complete recipe checks run only at install/update
// admission; removing a declaration does not invalidate its surviving siblings.
func ValidateCurrentInstallation(v catalog.Read, ext *catalog.Extension, implementation catalog.ExtensionImplementation) error {
	if err := validateInstallationHeader(v, ext, implementation); err != nil {
		return err
	}
	for _, a := range ext.Installation.Members {
		d := v.Get(a)
		if d == nil {
			continue
		}
		if !catalog.SameInstallation(d, ext.Installation) {
			return fmt.Errorf("stuntgres: invalid installed declaration provenance")
		}
		if err := validateInstalledDeclaration(v, d); err != nil {
			return err
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockCube {
			switch class.Origin.Declaration {
			case 17:
				if class.Method != 403 {
					return fmt.Errorf("stuntgres: invalid installed cube class method")
				}
				if err := validateCubeClassBindings(v, class, class.Origin.Installation.Members); err != nil {
					return err
				}
			case cubeGiSTClassSlot:
				family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
				if err := validateCubeGiSTClassBindings(v, class, family); err != nil {
					return err
				}
			default:
				return fmt.Errorf("stuntgres: invalid installed cube class declaration")
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockLtree {
			if class.Origin.Declaration == LtreeGiSTClassSlot || class.Origin.Declaration == LtreeArrayGiSTClassSlot {
				family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
				if err := ValidateLtreeGiSTClassBindings(v, class, family); err != nil {
					return err
				}
			} else if err := ValidateLtreeClassBindings(v, class); err != nil {
				return err
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockSeg {
			family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
			if err := validateSegGiSTClassBindings(v, class, family, false); err != nil {
				return err
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockIntarray {
			if class.Method == intarrayGINMethod || class.Origin.Declaration == IntarrayGINClassSlot {
				// Current installation admission checks the declaration, not
				// optional surviving family rows. A retired callback invalidates
				// new class binding without revoking unrelated declarations.
				if _, ok := intarrayGINClassInstallation(v, class); !ok {
					return fmt.Errorf("stuntgres: invalid installed intarray GIN class declaration")
				}
			} else {
				family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
				if err := ValidateIntarrayGiSTClassBindings(v, class, family); err != nil {
					return err
				}
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockIsn {
			if err := ValidateIsnClassBindings(v, class); err != nil {
				return err
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockBloom {
			if err := ValidateBloomClassBindings(v, class); err != nil {
				return err
			}
		}
		if class, ok := d.(*catalog.OperatorClass); ok && class.Origin.Installation.Implementation == StockBtreeGin {
			if _, err := BtreeGinClassBindings(v, class); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateInstallationHeader checks released provenance and current reciprocal
// membership: the installation facts that ALTER EXTENSION ADD/DROP can change.
func validateInstallationHeader(v catalog.Read, ext *catalog.Extension, implementation catalog.ExtensionImplementation) error {
	if ext == nil ||
		!ext.Installation.Valid() ||
		v.CatalogOwner() == nil ||
		v.CatalogOwner().Extensions[ext.Name()] != implementation ||
		ext.Installation.Implementation != implementation ||
		ext.Installation.Provider != ext.Name() ||
		ext.Installation.Version != ext.Version ||
		ext.Installation.Cohort != ext.Address() ||
		implementation.Versions().InstallPath(ext.Version) == nil {
		return fmt.Errorf("stuntgres: invalid extension installation provenance")
	}
	if implementation == StockIntarray && !ValidIntarrayMemberCount(len(ext.Installation.Members)) {
		return fmt.Errorf("stuntgres: invalid intarray installation recipe length")
	}
	if implementation == StockSeg {
		if _, ok := segGiSTClassDeclaration(ext.Installation); !ok {
			return invalidSegGiSTBinding()
		}
	}
	return catalog.ValidateExtensionMembership(v, ext)
}

// sealInstallation is called on a complete unpublished script candidate. New
// declarations acquire immutable release provenance; surviving UPDATE objects
// retain their original declaration recipe. This is not membership mutation.
func sealInstallation(stage Stage, ext *catalog.Extension, recipe []ids.ObjectAddress) error {
	implementation := stage.Read().CatalogOwner().Extensions[ext.Name()]
	previous := ext.Installation
	installation := catalog.NewInstallation(ext.Address(), ext.Name(), ext.Version, implementation, slices.Clone(recipe))
	installation.Declarations = make([]catalog.Descriptor, len(recipe))
	var previousDeclarations map[ids.ObjectAddress]catalog.Descriptor
	if previous != nil {
		previousDeclarations = make(map[ids.ObjectAddress]catalog.Descriptor, len(previous.Members))
		for i, a := range previous.Members {
			if i < len(previous.Declarations) {
				previousDeclarations[a] = previous.Declarations[i]
			}
		}
	}
	ext.Installation = installation
	for i, a := range recipe {
		d := stage.Get(a)
		canonical := previousDeclarations[a]
		if canonical == nil {
			if d == nil || catalog.DescriptorOrigin(d) != nil {
				return fmt.Errorf("stuntgres: missing canonical installed declaration")
			}
			canonical = d
		}
		installation.Declarations[i] = canonical
		if d == nil {
			continue
		}
		if catalog.DescriptorOrigin(d) != nil {
			continue
		}
		n := catalog.WithInstalledOrigin(d, &catalog.InstalledOrigin{Installation: installation, Declaration: i})
		if n == d {
			return fmt.Errorf("stuntgres: unsupported installed declaration class")
		}
		if err := stage.Replace(n); err != nil {
			return err
		}
	}
	return nil
}

func (p *AmcheckProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *citextProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *cubeProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *earthdistanceProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *FuzzystrmatchProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *hstoreProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *intaggProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *intarrayProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *IsnProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *loProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *ltreeProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *PgcryptoProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *PgrowlocksProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *SegProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *UnaccentProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}
func (p *uuidOsspProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}

func (p *SSLInfoProvider) ValidateExtension(v catalog.Read, e *catalog.Extension) error {
	return ValidateCurrentInstallation(v, e, p)
}

func ValidateProcedureOrigin(v catalog.Read, p *catalog.Procedure, implementation catalog.ExtensionImplementation) error {
	if p == nil || p.Implementation != implementation {
		return InvalidProviderDescriptor()
	}
	_, err := ProcedureSymbol(v, p)
	return err
}
