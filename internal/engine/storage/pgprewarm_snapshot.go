package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/marker"
)

const AuxiliaryForkSnapshotMarker = "stuntgres-auxiliary-forks-v1"

type AuxiliaryForkSnapshot struct {
	Schema, Relation string
	Forks            AuxiliaryForks
}

func (r AuxiliaryForkSnapshot) Validate() error {
	if r.Schema == "" || r.Relation == "" || !r.Forks.Valid() || r.Forks == (AuxiliaryForks{}) {
		return fmt.Errorf("stuntgres: invalid auxiliary fork snapshot")
	}
	return nil
}
func CaptureAuxiliaryForkSnapshots(ctx context.Context, read catalog.Read, relations map[ids.ObjectAddress]*Relation) ([]AuxiliaryForkSnapshot, error) {
	var records []AuxiliaryForkSnapshot
	for address, store := range relations {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if store == nil || store.Auxiliary == (AuxiliaryForks{}) {
			continue
		}
		relation, ok := read.Relation(address)
		if !ok {
			continue
		}
		ns, ok := read.Namespace(relation.Namespace())
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		if ns.Temporary != (ids.SessionToken{}) {
			continue
		}
		record := AuxiliaryForkSnapshot{Schema: ns.Name(), Relation: relation.Name(), Forks: store.Auxiliary}
		if err := record.Validate(); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b AuxiliaryForkSnapshot) int {
		if n := strings.Compare(a.Schema, b.Schema); n != 0 {
			return n
		}
		return strings.Compare(a.Relation, b.Relation)
	})
	return records, ctx.Err()
}
func RestoreAuxiliaryForkSnapshots(ctx context.Context, read catalog.Read, records []AuxiliaryForkSnapshot) (map[ids.ObjectAddress]AuxiliaryForks, error) {
	var result map[ids.ObjectAddress]AuxiliaryForks
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := record.Validate(); err != nil {
			return nil, err
		}
		ns := read.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: record.Schema})
		relation, ok := read.Relation(read.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: record.Relation}))
		if !ok || relation.RelationKind != catalog.TableRelation && relation.RelationKind != catalog.MaterializedViewRelation {
			return nil, fmt.Errorf("stuntgres: invalid auxiliary fork relation")
		}
		if read.MustNamespace(ns).Temporary != (ids.SessionToken{}) {
			return nil, fmt.Errorf("stuntgres: temporary auxiliary fork snapshot")
		}
		if _, duplicate := result[relation.Address()]; duplicate {
			return nil, fmt.Errorf("stuntgres: duplicate auxiliary fork snapshot")
		}
		if result == nil {
			result = make(map[ids.ObjectAddress]AuxiliaryForks, len(records))
		}
		result[relation.Address()] = record.Forks
	}
	return result, ctx.Err()
}
func EncodeAuxiliaryForkSnapshot(r AuxiliaryForkSnapshot) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	return marker.Line(AuxiliaryForkSnapshotMarker, r)
}
func DecodeAuxiliaryForkSnapshot(comment string) (AuxiliaryForkSnapshot, bool, error) {
	var record AuxiliaryForkSnapshot
	matched, err := decodeStrictSnapshotPayload(comment, "stuntgres-auxiliary-forks-", AuxiliaryForkSnapshotMarker, &record)
	if !matched {
		return record, false, nil
	}
	if err != nil || record.Validate() != nil {
		return record, true, fmt.Errorf("stuntgres: invalid auxiliary fork snapshot")
	}
	return record, true, nil
}
