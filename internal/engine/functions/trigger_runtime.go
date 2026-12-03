package functions

import (
	"stuntgres/internal/sqltype"
)

// TriggerRuntime is what the trigger functions call on the statement: the
// trigger depth and the event-trigger records. Results are detached typed
// values, never catalog or command authority.
type TriggerRuntime interface {
	// TriggerDepthValue borrows the current invocation owner, never a bound value.
	TriggerDepthValue(*sqltype.Descriptor) (sqltype.Value, error)

	// EventTriggerDroppedObjects returns detached typed fields, not catalog or
	// command authority. Repeated invocations do not consume the command's records.
	EventTriggerDroppedObjects() ([][]sqltype.Value, error)

	// EventTriggerDDLCommands returns detached typed fields, not catalog or
	// command authority. Repeated invocations do not consume the command's records.
	EventTriggerDDLCommands() ([][]sqltype.Value, error)

	// EventTriggerRewriteValue supplies execution-time lexical values, never
	// command authority or state retained by a prepared expression.
	EventTriggerRewriteValue(bool, *sqltype.Descriptor) (sqltype.Value, error)
}
