package regobj

import (
	"context"
	"fmt"
	"strconv"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqltype"
)

type aclItemOutputKey struct{}

func ACLItemOutputContext(ctx context.Context, output ACLItemOutput) context.Context {
	return context.WithValue(ctx, aclItemOutputKey{}, output)
}

func ACLItemContextFormatter(ctx context.Context) sqltype.ACLItemFormatter {
	output, ok := ctx.Value(aclItemOutputKey{}).(ACLItemOutput)
	if !ok {
		return nil
	}
	return output
}

// Captured role roots are immutable; formatting never consults a live Engine.
type ACLItemOutput struct {
	CatalogOwner *catalog.Owner
	Roles        authorization.Read
	Lossless     bool
}

func (r ACLItemOutput) FormatACLRole(authority *sqltype.ACLAuthority, id uint32) (string, error) {
	if r.CatalogOwner == nil || authority != r.CatalogOwner.ACLAuthority || !r.Roles.BelongsTo(r.CatalogOwner.Principals) {
		return "", fmt.Errorf("stuntgres: foreign ACL identity")
	}
	if id == 0 {
		if r.Lossless {
			return "", fmt.Errorf("stuntgres: dump cannot serialize zero ACL grantor")
		}
		return "0", nil
	}
	role, ok := r.Roles.Find(r.CatalogOwner.Principals.Principal(uint64(id)))
	if !ok {
		if r.Lossless {
			return "", fmt.Errorf("stuntgres: dump cannot serialize stale ACL identity %d", id)
		}
		return strconv.FormatUint(uint64(id), 10), nil
	}
	return role.Name, nil
}

// Validation checks immutable datum provenance without a role-liveness lookup:
// dropped role IDs remain valid stored ACL data. Its text is discarded and is
// never used for SQL replay, Dump, deparse or result presentation.
type ACLItemValidationOutput struct{ CatalogOwner *catalog.Owner }

func (r ACLItemValidationOutput) FormatACLRole(authority *sqltype.ACLAuthority, id uint32) (string, error) {
	if r.CatalogOwner == nil || authority != r.CatalogOwner.ACLAuthority {
		return "", fmt.Errorf("stuntgres: foreign ACL validation identity")
	}
	return strconv.FormatUint(uint64(id), 10), nil
}

func CaptureACLItemOutputValue(rows *exec.FinalRows, output ACLItemOutput, value sqltype.Value) error {
	if value.IsNull() || !value.Type().ContainsACLItem() {
		return nil
	}
	if value.Type().BaseType().RangeType() != nil {
		return value.VisitRangeEndpoints(func(leaf sqltype.Value) error { return CaptureACLItemOutputValue(rows, output, leaf) })
	}
	if value.Type().BaseType().IsComposite() {
		for i := range value.CompositeLen() {
			if err := CaptureACLItemOutputValue(rows, output, value.CompositeField(i)); err != nil {
				return err
			}
		}
		return nil
	}
	if value.Type().BaseType().IsArray() {
		for i := range value.ArrayLen() {
			if err := CaptureACLItemOutputValue(rows, output, value.ArrayElement(i)); err != nil {
				return err
			}
		}
		return nil
	}
	authority, grantee, grantor, _, _, err := value.ACLItem()
	if err != nil {
		return err
	}
	if output.CatalogOwner == nil || authority != output.CatalogOwner.ACLAuthority {
		return fmt.Errorf("stuntgres: foreign ACL result identity")
	}
	for _, id := range [2]uint32{grantee, grantor} {
		if _, ok := rows.AclitemOutput[id]; ok {
			continue
		}
		name, err := output.FormatACLRole(authority, id)
		if err != nil {
			return err
		}
		if rows.AclitemOutput == nil {
			rows.AclitemOutput = make(map[uint32]string)
			rows.ACLAuthority = authority
			rows.Output.ACLItem = rows
		}
		rows.AclitemOutput[id] = name
	}
	return nil
}
