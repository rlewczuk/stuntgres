package spq

// ConnStatus has libpq's ConnStatusType values. Only ConnectionOK and ConnectionBad
// are ever reported.
type ConnStatus int

const (
	ConnectionOK ConnStatus = iota
	ConnectionBad
	ConnectionStarted
	ConnectionMade
	ConnectionAwaitingResponse
	ConnectionAuthOK
	ConnectionSetEnv
	ConnectionSSLStartup
	ConnectionNeeded
	ConnectionCheckWritable
	ConnectionConsume
	ConnectionGSSStartup
	ConnectionCheckTarget
	ConnectionCheckStandby
	ConnectionAllocated
	ConnectionAuthenticating
)

// PollingStatus has libpq's PostgresPollingStatusType values.
type PollingStatus int

const (
	PollingFailed PollingStatus = iota
	PollingReading
	PollingWriting
	PollingOK
	PollingActive
)

// ExecStatus has libpq's ExecStatusType values.
type ExecStatus int

const (
	EmptyQuery ExecStatus = iota
	CommandOK
	TuplesOK
	CopyOut
	CopyIn
	BadResponse
	NonfatalError
	FatalError
	CopyBoth
	SingleTuple
	PipelineSync
	PipelineAborted
	TuplesChunk
)

// TransactionStatus has libpq's PGTransactionStatusType values.
type TransactionStatus int

const (
	TransIdle TransactionStatus = iota
	TransActive
	TransInTrans
	TransInError
	TransUnknown
)

// Verbosity has libpq's PGVerbosity values.
type Verbosity int

const (
	ErrorsTerse Verbosity = iota
	ErrorsDefault
	ErrorsVerbose
	ErrorsSQLState
)

// ContextVisibility has libpq's PGContextVisibility values.
type ContextVisibility int

const (
	ShowContextNever ContextVisibility = iota
	ShowContextErrors
	ShowContextAlways
)

// PingStatus has libpq's PGPing values.
type PingStatus int

const (
	PingOK PingStatus = iota
	PingReject
	PingNoResponse
	PingNoAttempt
)

// Error and notice field codes (libpq's PG_DIAG_* values).
const (
	DiagSeverity             byte = 'S'
	DiagSeverityNonlocalized byte = 'V'
	DiagSQLState             byte = 'C'
	DiagMessagePrimary       byte = 'M'
	DiagMessageDetail        byte = 'D'
	DiagMessageHint          byte = 'H'
	DiagStatementPosition    byte = 'P'
	DiagInternalPosition     byte = 'p'
	DiagInternalQuery        byte = 'q'
	DiagContext              byte = 'W'
	DiagSchemaName           byte = 's'
	DiagTableName            byte = 't'
	DiagColumnName           byte = 'c'
	DiagDatatypeName         byte = 'd'
	DiagConstraintName       byte = 'n'
	DiagSourceFile           byte = 'F'
	DiagSourceLine           byte = 'L'
	DiagSourceFunction       byte = 'R'
)

// MaxParams is the largest number of parameters of one command.
const MaxParams = 65535

// FieldDesc describes one result column (libpq's PGresAttDesc).
type FieldDesc struct {
	Name     string
	TableOID uint32 // 0 when the column is not a table column
	ColumnID int    // attribute number, 0 when unknown
	Format   int    // 0 text, 1 binary
	TypeOID  uint32
	TypeSize int // pg_type.typlen; negative for variable width
	TypeMod  int
}

// ErrorField is one field of an ErrorResponse or NoticeResponse, in arrival order.
type ErrorField struct {
	Code  byte
	Value string
}

// Notification is one NotificationResponse (libpq's PGnotify).
type Notification struct {
	Channel    string // PGnotify.relname
	BackendPID int    // PGnotify.be_pid
	Payload    string // PGnotify.extra
}

// Param is one parameter of a parameterized command.
type Param struct {
	Value  []byte // ignored when Null
	Null   bool
	Binary bool // format code 1
	// LengthMissing reports that the caller passed a non-NULL binary value without a
	// length (paramLengths was NULL). The send then fails as libpq does.
	LengthMissing bool
}
