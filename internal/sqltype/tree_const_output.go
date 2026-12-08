package sqltype

import (
	"context"
	"fmt"
	"strconv"
)

// StructuralConstantOutput is native immutable structural presentation, not
// nodeToString or physical payload authority. Routine/ACL identities are datum
// identities here, not names resolved from a replacement live catalog. The
// numeric formatter also reaches those members through ordinary containers.
func (v Value) StructuralConstantOutput(ctx context.Context) (string, error) {
	if v.typ == nil || v.null {
		return "", fmt.Errorf("invalid structural Const value")
	}
	identities := structuralConstantIdentities{}
	return v.typ.OutputWithEnvironment(ctx, v, OutputEnvironment{Regproc: identities, ACLItem: identities})
}

type structuralConstantIdentities struct{}

func (structuralConstantIdentities) FormatRegproc(id uint32) (string, error) {
	return strconv.FormatUint(uint64(id), 10), nil
}
func (structuralConstantIdentities) FormatRegprocedure(id uint32) (string, error) {
	return strconv.FormatUint(uint64(id), 10), nil
}
func (structuralConstantIdentities) FormatACLRole(authority *ACLAuthority, id uint32) (string, error) {
	if authority == nil {
		return "", fmt.Errorf("missing structural ACL identity authority")
	}
	return strconv.FormatUint(uint64(id), 10), nil
}
