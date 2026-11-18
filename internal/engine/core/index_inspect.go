package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// InspectIndex projects authoritative immutable descriptor flags without
// deparsing definitions or allocating metadata vectors.
func (e *Engine) InspectIndex(ctx context.Context, schema, name string) (bool, bool, bool, bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return false, false, false, false, false, err
	}
	e.Mu.Lock()
	ready, valid, live, older, writers, err := e.inspectIndexStateLocked(schema, name)
	e.Mu.Unlock()
	if err != nil {
		return false, false, false, false, false, err
	}
	if err := ctx.Err(); err != nil {
		return false, false, false, false, false, err
	}
	// The unlocked context callback may overlap retirement. Do not publish flags
	// captured from an incarnation that ceased to be a live control destination.
	e.Mu.Lock()
	err = e.CheckDatabaseLiveLocked()
	e.Mu.Unlock()
	if err != nil {
		return false, false, false, false, false, err
	}
	return ready, valid, live, older, writers, nil
}

// inspectIndexStateLocked is the lock window of InspectIndex.
// Engine.Mu is held on entry and on every return.
func (e *Engine) inspectIndexStateLocked(schema string, name string) (bool, bool, bool, bool, bool, error) {
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		return false, false, false, false, false, err
	}
	catalogView := e.Catalog.Current()
	namespace, ok := catalogView.LookupName(ids.NameKey{ClassID: ids.NamespaceClassID, Name: schema})
	if !ok {
		return false, false, false, false, false, fmt.Errorf("stuntgres: index schema %s does not exist", catalog.QuoteIdentifier(schema))
	}
	address, ok := catalogView.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: name})
	if !ok {
		return false, false, false, false, false, fmt.Errorf("stuntgres: index %s.%s does not exist", catalog.QuoteIdentifier(schema), catalog.QuoteIdentifier(name))
	}
	idx, ok := catalogView.Relation(address)
	if !ok || idx.SQLIndex == nil {
		return false, false, false, false, false, fmt.Errorf(
			"stuntgres: relation %s.%s is not an index",
			catalog.QuoteIdentifier(schema),
			catalog.QuoteIdentifier(name),
		)
	}
	ready, valid, live := idx.SQLIndex.PublishState()
	wait, admitted := e.IndexWaits.LookupLocked(address)
	admitted = admitted && wait.Owner.Domain() == e.Catalog.Domain && wait.Owner.Epoch() == e.Catalog.State.Epoch() && live && !valid
	older := admitted && ready && wait.Kind == index.WaitOlderSnapshots
	writers := admitted && wait.Kind == index.WaitWriters
	return ready, valid, live, older, writers, nil
}
