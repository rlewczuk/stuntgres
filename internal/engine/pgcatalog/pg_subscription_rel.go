package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const SubscriptionRelOID ids.OID = 6102

func capturePGSubscriptionRel(in Input) ([][]sqltype.Value, error) {
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: SubscriptionRelOID}
	if in.Context == nil ||
		in.CatalogOwner == nil ||
		in.Catalog.CatalogOwner() != in.CatalogOwner ||
		!RegisteredSource(in.Catalog, in.Source) ||
		in.Source.Address() != address ||
		in.Ref.Domain() != in.CatalogOwner.Domain ||
		in.Ref.Epoch != in.Catalog.Epoch() ||
		in.Ref.Address != address ||
		!in.Roles.BelongsTo(in.CatalogOwner.Principals) ||
		in.Runtime == nil {
		return nil, fmt.Errorf("stuntgres: invalid subscription relation source")
	}
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, SubscriptionRelOID); err != nil {
		return nil, err
	}
	// Execute's current used-column manifest owns SELECT admission. Subscription
	// commands own mapping population and remote synchronization; no mappings exist.
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	return [][]sqltype.Value{}, nil
}
