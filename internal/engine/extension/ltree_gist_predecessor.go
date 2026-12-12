package extension

import (
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
)

// An uncounted predecessor never described the GiST suffix. The replay's
// installer must supply the current graph at the extension's actual placement,
// without any separate changes to the appended declarations.
func validateLegacyLtreeGiST(view catalog.Read, ext *catalog.Extension) error {
	if err := validateLtreeGiSTRecipe(view, ext, true); err != nil {
		return err
	}
	installation := ext.Installation
	for slot := LtreeGiSTStorageTypeSlot; slot < LtreeMemberCount; slot++ {
		live := view.Get(installation.Members[slot])
		released := installation.Declarations[slot]
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if live == nil || released == nil || live.Name() != released.Name() || owner != releasedOwner ||
			acl.Explicit != releasedACL.Explicit || !slices.Equal(acl.Entries, releasedACL.Entries) {
			return InvalidProviderDescriptor()
		}
		switch live := live.(type) {
		case *catalog.Type:
			released, ok := released.(*catalog.Type)
			if !ok || live.Comment != released.Comment || live.ACLSyntheticDefault != released.ACLSyntheticDefault {
				return InvalidProviderDescriptor()
			}
		case *catalog.Procedure:
			released, ok := released.(*catalog.Procedure)
			if !ok || live.Comment != released.Comment || live.Cost != released.Cost || live.Rows != released.Rows ||
				live.Transforms != released.Transforms || live.Configuration != released.Configuration || live.SecurityDefiner != released.SecurityDefiner {
				return InvalidProviderDescriptor()
			}
		}
	}
	return nil
}
