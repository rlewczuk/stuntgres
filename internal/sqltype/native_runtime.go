package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// NativePageRuntime reuses the existing statement host's authority and notice
// capabilities. It performs no relation admission and owns no catalog/storage.
// The private value context is copied down recursive datums; ancestor frames
// are needed only for generic nested values, never fixed scalar decoding.
type NativePageRuntime interface {
	ACLAuthority() *ACLAuthority
	PageinspectNotice(sqlstate.Error)
	PageinspectType(ID) (*Descriptor, bool)
	PageinspectEnum(context.Context, uint32) (*Descriptor, error)
	PageinspectComposite(context.Context, *Descriptor) (NativeCompositeLayout, error)
}
type nativeDatumFrame struct {
	raw      string
	at, bias int
	typ      *Descriptor
}
type nativeDatumState struct {
	authority *ACLAuthority
	runtime   NativePageRuntime
	ancestors []nativeDatumFrame
}

func nativeLookupType(state nativeDatumState, declared *Descriptor, id ID, arrayElement bool) (*Descriptor, error) {
	if state.runtime != nil {
		if actual, ok := state.runtime.PageinspectType(id); ok {
			return actual, nil
		}
	} else if declared != nil && declared.ID() == id {
		return declared, nil
	}
	if arrayElement {
		return nil, sqlstate.New("XX000", fmt.Sprintf("cache lookup failed for type %d", id))
	}
	return nil, sqlstate.New("42704", fmt.Sprintf("type with OID %d does not exist", id))
}
