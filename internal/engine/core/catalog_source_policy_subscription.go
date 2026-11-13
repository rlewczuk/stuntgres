package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
	"time"
)

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatSubscriptionLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	// SELECT uses the common column manifest. The backing routine has
	// independent current EXECUTE authority, including held statements.
	if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procPgStatGetSubscription}), Privileges: authorization.ExecutePrivilege}); err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	e.Mu.Unlock()
	// Identity-only inactive rows need no cumulative Reader or provider
	// mutation. The shared provider still owns actual counter lifetime.
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatSubscriptionStatsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procPgStatGetSubscriptionStats}), Privileges: authorization.ExecutePrivilege}); err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
	captureDatabaseStats(e, reader)
	c.in.SubscriptionStats = make(map[ids.ObjectAddress]statistics.Fact)
	owners := make(map[ids.ObjectAddress]*Engine)
	if e.Cluster != nil {
		for _, target := range e.Cluster.Targets {
			owners[target.Catalog.DatabaseAddress()] = target
		}
	}
	subscriptionStats := c.in.SubscriptionStats
	source := c.source
	keep := c.keep
	for _, subscription := range auth.Catalog.Subscriptions() {
		// Only catalog-owned subname constrains getter demand. The initial
		// full snapshot above still captures every genuine owning fact.
		if keep.Rejects(pgcatalog.StatSubscriptionStatsNameColumn, func() (sqltype.Value, error) {
			return sqltype.String(source.Columns[pgcatalog.StatSubscriptionStatsNameColumn].Usage.Type, subscription.Name()), nil
		}) {
			continue
		}
		owner := e
		epoch := auth.Catalog.Epoch()
		if subscription.Database != e.Catalog.DatabaseAddress() {
			owner = owners[subscription.Database]
			if owner != nil {
				epoch = owner.Catalog.Current().Epoch()
			}
		}
		if owner != nil {
			key := statistics.Key{Object: owner.Catalog.Domain.Ref(epoch, subscription.Address()), Category: statistics.Subscription}
			subscriptionStats[subscription.Address()] = reader.Read(&owner.Statistics, key, time.Time{})
		}
	}
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}
