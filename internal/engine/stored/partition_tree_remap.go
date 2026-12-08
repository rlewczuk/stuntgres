package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// The incumbent membership remapper has already mapped the semantic datums.
// Match each retained Const to that original-to-final association, never remap a
// mapped datum again or use an address-only number as a type descriptor.
func remapPartitionBoundTree(ctx context.Context, source, target *catalog.PartitionMembership, typ func(*sqltype.Descriptor) *sqltype.Descriptor, collation typedef.CollationRemapper) (*sqltype.NodeTreePayload, error) {
	ctx = nonNilContext(ctx)
	mapper := sqltype.NodeTreeRemapper{Const: func(ctx context.Context, original *sqltype.NodeTreePayload, usage sqltype.Usage, value sqltype.Value) (*sqltype.NodeTreePayload, error) {
		mapped := usage
		mapped.Type = typ(usage.Type)
		var err error
		if collation != nil {
			mapped.Collation, err = collation(usage.Collation)
			if err != nil {
				return nil, err
			}
		}
		for _, pair := range [3][2][]catalog.PartitionDatum{{source.Lower, target.Lower}, {source.Upper, target.Upper}, {source.Values, target.Values}} {
			for i, datum := range pair[0] {
				if datum.Kind != 0 {
					continue
				}
				same, err := datum.Value.SamePayload(ctx, value)
				if err != nil {
					return nil, err
				}
				if datum.Value.Type() == value.Type() && same {
					return original.RemapConst(ctx, mapped, pair[1][i].Value)
				}
			}
		}
		return nil, fmt.Errorf("stuntgres: partition Const is not a member of its retained bound")
	}}
	return mapper.Remap(ctx, source.ReleaseTree)
}
