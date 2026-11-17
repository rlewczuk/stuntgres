package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
	"time"
)

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatSubscriptionLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	// SELECT uses the common column manifest. The backing routine has
	// independent current EXECUTE authority, including held statements.
	if err := auth.Check(
		access.Requirement{
			Object:     auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procPgStatGetSubscription}),
			Privileges: authorization.ExecutePrivilege,
		},
	); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	// Identity-only inactive rows need no cumulative Reader or provider
	// mutation. The shared provider still owns actual counter lifetime.
	return captureUnlocked, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatSubscriptionStatsLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	if err := auth.Check(
		access.Requirement{
			Object:     auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procPgStatGetSubscriptionStats}),
			Privileges: authorization.ExecutePrivilege,
		},
	); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
	captureDatabaseStats(c.engine, reader)
	c.in.SubscriptionStats = make(map[ids.ObjectAddress]statistics.Fact)
	owners := make(map[ids.ObjectAddress]*Engine)
	if c.engine.Cluster != nil {
		for _, target := range c.engine.Cluster.Targets {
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
		owner := c.engine
		epoch := auth.Catalog.Epoch()
		if subscription.Database != c.engine.Catalog.DatabaseAddress() {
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
	return captureUnlocked, nil
}
