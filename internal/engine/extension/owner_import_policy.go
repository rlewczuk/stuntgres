package extension

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// ownerImportState carries the facts one owner record import feeds to its
// provider policy. The generic importer owns every field: hooks read the
// generic facts below, may mark implicitly supplied legacy suffix members in
// `seen`, and may write only the documented provider scratch fields `legacy`
// and `installation` for the current record.
type ownerImportState struct {
	// Generic importer facts, read-only in hooks.
	view           catalog.Read
	roles          authorization.Read
	record         OwnerRecord
	implementation catalog.ExtensionImplementation
	ext            *catalog.Extension
	replay         bool
	replacements   map[ids.ObjectAddress]catalog.Descriptor
	declarations   map[string]bool
	ordinary       map[ids.ObjectAddress]bool
	cohort         ids.ObjectAddress
	// Shared generic membership state; hooks may mark implicit legacy suffix
	// members in it.
	seen map[ids.ObjectAddress]bool
	// Provider scratch fields written only by the selected policy's hooks for
	// the current record.
	legacy       bool
	installation *catalog.Installation
}

// ownerImportPolicy supplies the provider-specific hooks at the exact branch
// points of the generic owner-record import pipeline. Validation hooks return
// false when the generic importer reports invalid owner metadata;
// countedRelease and compositeBackingOwnerTransfer instead return
// classification booleans.
type ownerImportPolicy interface {
	// countedRelease reports the stock counted release and declaration count
	// for a record name and version belonging to that release.
	countedRelease(name, version string) (catalog.ExtensionImplementation, int, bool)
	// validDeclarationCount accepts an explicit declaration count beyond the
	// counted release rule.
	validDeclarationCount(state *ownerImportState, count int) bool
	// validPresentExtension checks provider header facts after the generic
	// extension lookup and version check.
	validPresentExtension(state *ownerImportState) bool
	// prepareRecord initializes the provider scratch fields legacy and
	// installation for the current record.
	prepareRecord(state *ownerImportState) bool
	// validReplayOrdinaryMember checks an ordinary member during replay.
	validReplayOrdinaryMember(state *ownerImportState, d catalog.Descriptor) bool
	// validLegacyMember rejects declaration slots absent from a predecessor.
	validLegacyMember(state *ownerImportState, declaration int) bool
	// validateMemberOrigin ties recorded members to the provider installation
	// and recipe count after the generic origin check.
	validateMemberOrigin(state *ownerImportState, origin *catalog.InstalledOrigin) bool
	// validateInstalledMember validates provider class bindings after the
	// generic installed declaration check.
	validateInstalledMember(state *ownerImportState, d catalog.Descriptor, origin *catalog.InstalledOrigin) bool
	// validateMemberTail validates the provider recipe after all members.
	validateMemberTail(state *ownerImportState) bool
	// validateLegacyCohort validates predecessor recipes and implicit suffix
	// marks in seen once the generic cohort and membership checks have run.
	validateLegacyCohort(state *ownerImportState) bool
	// compositeBackingOwnerTransfer reports whether a composite member type's
	// backing relation owner follows the type owner for this record.
	compositeBackingOwnerTransfer(state *ownerImportState) bool
}

type defaultOwnerImportPolicy struct{}

func (defaultOwnerImportPolicy) countedRelease(string, string) (catalog.ExtensionImplementation, int, bool) {
	return nil, 0, false
}
func (defaultOwnerImportPolicy) validDeclarationCount(*ownerImportState, int) bool { return false }
func (defaultOwnerImportPolicy) validPresentExtension(*ownerImportState) bool      { return true }
func (defaultOwnerImportPolicy) prepareRecord(*ownerImportState) bool              { return true }
func (defaultOwnerImportPolicy) validReplayOrdinaryMember(*ownerImportState, catalog.Descriptor) bool {
	return true
}
func (defaultOwnerImportPolicy) validLegacyMember(*ownerImportState, int) bool { return true }
func (defaultOwnerImportPolicy) validateMemberOrigin(*ownerImportState, *catalog.InstalledOrigin) bool {
	return true
}
func (defaultOwnerImportPolicy) validateInstalledMember(*ownerImportState, catalog.Descriptor, *catalog.InstalledOrigin) bool {
	return true
}
func (defaultOwnerImportPolicy) validateMemberTail(*ownerImportState) bool   { return true }
func (defaultOwnerImportPolicy) validateLegacyCohort(*ownerImportState) bool { return true }
func (defaultOwnerImportPolicy) compositeBackingOwnerTransfer(state *ownerImportState) bool {
	return state.record.Name == "tablefunc" || state.record.Name == "dblink"
}

func ownerImportPolicyFor(implementation catalog.ExtensionImplementation) ownerImportPolicy {
	if policy, ok := implementation.(ownerImportPolicy); ok {
		return policy
	}
	return defaultOwnerImportPolicy{}
}
