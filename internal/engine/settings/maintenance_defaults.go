package settings

import "context"

// WritableMaintenanceDefaults keeps internal cluster bootstrap and replay
// writable when ordinary client connections start with read-only transactions.
type WritableMaintenanceDefaults struct{}

func (WritableMaintenanceDefaults) SessionDefault(_ context.Context, d Definition) (string, bool, error) {
	return "off", lookupBehavior(d.Name).WritableMaintenance, nil
}
