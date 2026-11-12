package exec

import (
	"fmt"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqltype"
)

func (c *Context) StatsSnapshotValue(clear bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: statistics snapshot lacks statement authority")
	}
	return host.StatsSnapshotValue(clear, result)
}

func (c *Context) StatsXactBlocksValue(kind functions.StatsXactBlocksKind, oid uint32, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: transaction block inquiry lacks statement authority")
	}
	return host.StatsXactBlocksValue(kind, oid, result)
}

func (c *Context) StatsResetReplication(kind functions.StatsResetReplicationKind, argument sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: replication statistics reset lacks statement authority")
	}
	return host.StatsResetReplication(kind, argument, result)
}

func (c *Context) StatsResetShared(kind functions.StatsResetSharedKind, argument sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: shared statistics reset lacks statement authority")
	}
	return host.StatsResetShared(kind, argument, result)
}

func (c *Context) StatsResetDatabase(kind functions.StatsResetDatabaseKind, argument sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: database statistics reset lacks statement authority")
	}
	return host.StatsResetDatabase(kind, argument, result)
}

var _ functions.TriggerDepthRuntime = (*Context)(nil)

func (c *Context) TriggerDepthValue(result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: trigger depth lacks statement authority")
	}
	return host.TriggerDepthValue(result)
}

var _ functions.EventTriggerRewriteRuntime = (*Context)(nil)

func (c *Context) EventTriggerRewriteValue(oid bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, functions.EventTriggerRewriteContextError(oid)
	}
	return host.EventTriggerRewriteValue(oid, result)
}

func (c *Context) LogicalDecoding(request functions.LogicalDecodingRequest) ([]functions.LogicalDecodingRow, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing logical decoding host")
	}
	return host.LogicalDecoding(request)
}

var _ functions.EventTriggerDroppedRuntime = (*Context)(nil)

func (c *Context) EventTriggerDroppedObjects() ([][]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, functions.EventTriggerDroppedContextError()
	}
	return host.EventTriggerDroppedObjects()
}

func (c *Context) EventTriggerDDLCommands() ([][]sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	host := c.LiveHost()
	if host == nil {
		return nil, functions.EventTriggerDDLCommandsContextError()
	}
	return host.EventTriggerDDLCommands()
}

func (c *Context) ReplicationSlot(kind functions.ReplicationSlotKind, arity uint8, values [5]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing replication slot host")
	}
	return host.ReplicationSlot(kind, arity, values, result)
}

func (c *Context) SyncReplicationSlots() error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: missing replication synchronization host")
	}
	return host.SyncReplicationSlots()
}

func (c *Context) ReplicationOrigin(kind functions.ReplicationOriginKind, values [2]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing replication origin host")
	}
	return host.ReplicationOrigin(kind, values, result)
}

func (c *Context) AttributeStatistics(clear, variadic bool, values []sqltype.Value) (bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, fmt.Errorf("stuntgres: missing attribute statistics host")
	}
	return host.AttributeStatistics(clear, variadic, values)
}

func (c *Context) RelationStatistics(clear, variadic bool, values []sqltype.Value) (bool, error) {
	host := c.LiveHost()
	if host == nil {
		return false, fmt.Errorf("stuntgres: missing relation statistics host")
	}
	return host.RelationStatistics(clear, variadic, values)
}
