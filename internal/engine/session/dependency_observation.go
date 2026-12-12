package session

import (
	"iter"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// DependencyObservation records a statement's ordered dependency targets and
// the immutable descriptor inventory against which it observed them.
type DependencyObservation struct {
	base      catalog.DescriptorVersion
	targets   []ids.ObjectAddress
	committed catalog.DescriptorVersion
	owners    []committedDependencyOwner
}

type committedDependencyOwner struct {
	address    ids.ObjectAddress
	descriptor catalog.Descriptor
}

// A larger delta still runs the original traversal without retaining it.
const maxCommittedDependencyOwners = 1024

// NewDependencyObservation retains the original inventory and copies targets
// in recording order. The caller captures base at the actual observation.
func NewDependencyObservation(base catalog.DescriptorVersion, targets []ids.ObjectAddress) DependencyObservation {
	return DependencyObservation{base: base, targets: slices.Clone(targets)}
}

// Base returns the observation's original descriptor inventory.
func (o DependencyObservation) Base() catalog.DescriptorVersion { return o.base }

// Targets iterates the immutable targets in recording order.
func (o DependencyObservation) Targets() iter.Seq[ids.ObjectAddress] { return slices.Values(o.targets) }

// CheckCommittedOwners visits eligible committed owners in the original order.
// A retained receipt is scoped to the exact committed inventory. Every replay
// still visits its owners against the caller's current private candidate.
func (o DependencyObservation) CheckCommittedOwners(current catalog.Read, retain bool, visit func(ids.ObjectAddress, catalog.Descriptor) error) (DependencyObservation, bool, error) {
	if o.base.Matches(current) {
		return DependencyObservation{}, false, nil
	}
	if o.committed.Matches(current) {
		for _, owner := range o.owners {
			if err := visit(owner.address, owner.descriptor); err != nil {
				return DependencyObservation{}, false, err
			}
		}
		return DependencyObservation{}, false, nil
	}
	retain = retain && o.base.SameAuthority(current)
	var owners []committedDependencyOwner
	for address, descriptor := range o.base.ChangedDescriptors(current) {
		if err := visit(address, descriptor); err != nil {
			return DependencyObservation{}, false, err
		}
		if retain {
			if len(owners) == maxCommittedDependencyOwners {
				owners, retain = nil, false
				continue
			}
			if len(owners) == cap(owners) {
				grown := make([]committedDependencyOwner, len(owners), min(max(4, 2*cap(owners)), maxCommittedDependencyOwners))
				copy(grown, owners)
				owners = grown
			}
			owners = append(owners, committedDependencyOwner{address, descriptor})
		}
	}
	if retain {
		o.committed, o.owners = current.CaptureDescriptorVersion(), owners
		return o, true, nil
	}
	return DependencyObservation{}, false, nil
}
