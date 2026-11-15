package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
)

// functionHost provides host-backed function Runtime entry points;
// contribHost implements exec.ContribRuntime. Like statementHost, each is a
// defined type over StatementScope, so an accessor is a free pointer conversion:
// the one-word interface it returns never allocates. Shared state stays on
// the scope.
type (
	// functionHost implements host-backed Runtime interfaces of package functions.
	// Its methods are entry points only: each enters a leaf package or
	// statement code with the statement host.
	functionHost StatementScope
	contribHost  StatementScope
)

var (
	_ exec.ContribRuntime = (*contribHost)(nil)
)

func (h *statementHost) Contrib() exec.ContribRuntime { return (*contribHost)(h) }

func (h *statementHost) FunctionHost() any     { return (*functionHost)(h) }
func (h *functionHost) host() *statementHost   { return (*statementHost)(h) }
func (h *functionHost) scope() *StatementScope { return (*StatementScope)(h) }

// evaluation is the executor context a function node was evaluated in.
// *exec.Context is the only expr.Context that reaches a statement.
func evaluation(c expr.Context) *exec.Context {
	e, _ := c.(*exec.Context)
	return e
}

var (
	_ functions.StatsSnapshotRuntime           = (*functionHost)(nil)
	_ functions.StatsXactBlocksRuntime         = (*functionHost)(nil)
	_ functions.StatsResetDatabaseRuntime      = (*functionHost)(nil)
	_ functions.StatsResetReplicationRuntime   = (*functionHost)(nil)
	_ functions.StatsResetSharedRuntime        = (*functionHost)(nil)
	_ functions.AttributeStatisticsRuntime     = (*functionHost)(nil)
	_ functions.RelationStatisticsRuntime      = (*functionHost)(nil)
	_ functions.LogicalDecodingRuntime         = (*functionHost)(nil)
	_ functions.ReplicationSlotRuntime         = (*functionHost)(nil)
	_ functions.SyncReplicationSlotsRuntime    = (*functionHost)(nil)
	_ functions.ReplicationOriginRuntime       = (*functionHost)(nil)
	_ functions.SessionActivityRuntime         = (*functionHost)(nil)
	_ functions.ServerSignalRuntime            = (*functionHost)(nil)
	_ functions.SessionSignalRuntime           = (*functionHost)(nil)
	_ functions.TriggerDepthRuntime            = (*functionHost)(nil)
	_ functions.EventTriggerDroppedRuntime     = (*functionHost)(nil)
	_ functions.EventTriggerDDLCommandsRuntime = (*functionHost)(nil)
	_ functions.EventTriggerRewriteRuntime     = (*functionHost)(nil)
	_ functions.SettingRuntime                 = (*functionHost)(nil)
	_ functions.NotificationRuntime            = (*functionHost)(nil)
	_ functions.AdvisoryRuntime                = (*functionHost)(nil)
	_ functions.LargeObjectRuntime             = (*functionHost)(nil)
	_ functions.GinMaintenanceRuntime          = (*functionHost)(nil)
	_ functions.InputValidityRuntime           = (*functionHost)(nil)
	_ functions.XMLMappingRuntime              = (*functionHost)(nil)
	_ functions.ACLRuntime                     = (*functionHost)(nil)
	_ functions.FTSConversionRuntime           = (*functionHost)(nil)
	_ functions.FTSHeadlineRuntime             = (*functionHost)(nil)
	_ functions.FTSQueryRuntime                = (*functionHost)(nil)
	_ functions.DictionaryRuntime              = (*functionHost)(nil)
	_ functions.FTSInspectionRuntime           = (*functionHost)(nil)
	_ functions.FTSParserRuntime               = (*functionHost)(nil)
	_ functions.CatalogInquiryRuntime          = (*functionHost)(nil)
	_ functions.BlockingRuntime                = (*functionHost)(nil)
	_ functions.TransactionInquiryRuntime      = (*functionHost)(nil)
	_ functions.SessionInquiryRuntime          = (*functionHost)(nil)
	_ functions.BackendCurrentRuntime          = (*functionHost)(nil)
	_ functions.BackendIdentityRuntime         = (*functionHost)(nil)
	_ functions.BackendStateRuntime            = (*functionHost)(nil)
	_ functions.GenericFileListRuntime         = (*functionHost)(nil)
	_ functions.GenericFileReadRuntime         = (*functionHost)(nil)
	_ functions.GenericFileTmpdirRuntime       = (*functionHost)(nil)
	_ functions.PgrowlocksRuntime              = (*functionHost)(nil)
	_ functions.ConnectbyRuntime               = (*functionHost)(nil)
	_ functions.TablefuncCrosstabRuntime       = (*functionHost)(nil)
	_ functions.VerifyHeapamRuntime            = (*functionHost)(nil)
	_ functions.XML2XPathTableRuntime          = (*functionHost)(nil)
	_ functions.IsnRuntime                     = (*functionHost)(nil)
	_ functions.PgTrgmRuntime                  = (*functionHost)(nil)
)

// host is the statement host behind a group, for the shared host methods
// (environments, notices) a group body calls.
func (h *contribHost) host() *statementHost { return (*statementHost)(h) }

// QueueNotification and LargeObject are shared with nativetrig.Host.
func (h *functionHost) QueueNotification(channel, payload string) error {
	return h.scope().queueNotification(channel, payload)
}

func (h *functionHost) LargeObject(r functions.LargeObjectRequest) (functions.LargeObjectResult, error) {
	return h.host().LargeObject(r)
}

// The installed wrappers of package plan validate against the function host.
var _ interface {
	ValidatePgrowlocks(plan.InstalledPgrowlocksExpr) error
	ValidatePgpArmorHeaders(plan.InstalledPgpArmorHeadersExpr) error
	ValidateTablefuncNormal(plan.InstalledTablefuncNormalExpr) error
	ValidateConnectby(plan.InstalledConnectbyExpr) error
	ValidateTablefuncCrosstab(plan.InstalledTablefuncCrosstabExpr) error
	ValidateVerifyHeapam(plan.InstalledVerifyHeapamExpr) error
	ValidateXML2XPathTable(plan.InstalledXML2XPathTableExpr) error
} = (*functionHost)(nil)
