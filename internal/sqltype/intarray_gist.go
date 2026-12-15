package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// ValidateIntarrayGiSTKey borrows a key or probe, including an admitted domain,
// without changing its tag, shape or payload. A zero limit allows any number
// of distinct integers but still rejects NULL elements.
func ValidateIntarrayGiSTKey(ctx context.Context, value Value, maxDistinct int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base, err := value.BaseValue()
	if err != nil {
		return err
	}
	if base.typ.ID() != 1007 || !base.typ.IsArray() || base.typ.Element().ID() != Int4 {
		return fmt.Errorf("invalid intarray GiST value")
	}
	if base.null {
		return nil
	}
	// Check every element before any distinct counting so that the diagnostic
	// for a NULL element takes precedence over an oversized key.
	if err := validateIntarray(ctx, base); err != nil {
		return err
	}
	if maxDistinct == 0 || len(base.arrayPayload().elements) <= maxDistinct {
		return nil
	}
	distinct := make(map[int32]struct{})
	for _, element := range base.arrayPayload().elements {
		if err := ctx.Err(); err != nil {
			return err
		}
		distinct[int32(element.integer)] = struct{}{}
	}
	if len(distinct) > maxDistinct {
		return sqlstate.New("54000", fmt.Sprintf("input array is too big (%d maximum allowed, %d current), use gist__intbig_ops opclass instead", maxDistinct, len(distinct)))
	}
	return nil
}
