package functions

// FunctionHost is everything core's function host implements: the Runtimes
// and capability accessors that function nodes assert on
// expr.Context.FunctionHost(). A Runtime the host implements is embedded here;
// core checks the whole set at compile time.
type FunctionHost interface {
	ACLRuntime
	AdvisoryRuntime
	BackendRuntime
	BlockingRuntime
	BrinMaintenanceRuntime
	FTSInspectionRuntime
	GinMaintenanceRuntime
	InputValidityRuntime
	IsnRuntime
	LargeObjectRuntime
	NotificationRuntime
	PgTrgmRuntime
	ReplicationRuntime
	SettingRuntime
	SnapshotExportRuntime
	StatisticsRuntime
	TriggerRuntime
	XML2XPathTableRuntime
	XMLMappingRuntime

	CatalogInquiryHost
	ContribHost
	SessionInquiryHost
	TextSearchHost
	TransactionInquiryHost
}
