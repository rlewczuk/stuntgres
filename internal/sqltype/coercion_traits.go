package sqltype

type functionExpressionClass uint8

const (
	functionExpressionUnset functionExpressionClass = iota
	functionExpressionDefault
	functionExpressionNever
	functionExpressionIdentityTypmod
	functionExpressionArrayElement
	functionExpressionIsnEan13
	functionExpressionBitTypmod
	functionExpressionNetwork
	functionExpressionOID
	functionExpressionString
)

type functionShortcutClass uint8

const (
	functionShortcutUnset functionShortcutClass = iota
	functionShortcutNever
	functionShortcutAlways
	functionShortcutViaIO
	functionShortcutOID
	functionShortcutNetwork
	functionShortcutString
)

type sessionDependentClass uint8

const (
	sessionDependentUnset sessionDependentClass = iota
	sessionDependentNever
	sessionDependentMoney
	sessionDependentDateTime
	sessionDependentViaIO
)

type exactSnapshotClass uint8

const (
	exactSnapshotUnset exactSnapshotClass = iota
	exactSnapshotDeny
	exactSnapshotAlways
	exactSnapshotOID
	exactSnapshotNumeric
	exactSnapshotViaIO
)

type heapRewriteClass uint8

const (
	heapRewriteUnset heapRewriteClass = iota
	heapRewriteDefault
	heapRewriteAlways
	heapRewriteDateTime
	heapRewriteIdentity
	heapRewriteString
)

type coercionTraits struct {
	PairInvariant        bool
	FunctionExpression   functionExpressionClass
	FunctionCastShortcut functionShortcutClass
	SessionDependent     sessionDependentClass
	ExactSnapshot        exactSnapshotClass
	HeapRewrite          heapRewriteClass
}

const coercionMethodCount = int(isnConversion) + 1

var coercionTraitTable = [coercionMethodCount]coercionTraits{
	identity:                  {PairInvariant: true, FunctionExpression: functionExpressionIdentityTypmod, FunctionCastShortcut: functionShortcutAlways, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotAlways, HeapRewrite: heapRewriteIdentity},
	moneyConversion:           {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentMoney, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	integerConversion:         {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotAlways, HeapRewrite: heapRewriteDefault},
	viaIO:                     {PairInvariant: false, FunctionExpression: functionExpressionNever, FunctionCastShortcut: functionShortcutViaIO, SessionDependent: sessionDependentViaIO, ExactSnapshot: exactSnapshotViaIO, HeapRewrite: heapRewriteAlways},
	booleanText:               {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	floatConversion:           {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	numericConversion:         {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotNumeric, HeapRewrite: heapRewriteDefault},
	integerBoolean:            {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	booleanInteger:            {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	floatIntegerConversion:    {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	stringConversion:          {PairInvariant: true, FunctionExpression: functionExpressionString, FunctionCastShortcut: functionShortcutString, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotAlways, HeapRewrite: heapRewriteString},
	nameConversion:            {PairInvariant: true, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	dateTimestampConversion:   {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	oidConversion:             {PairInvariant: true, FunctionExpression: functionExpressionOID, FunctionCastShortcut: functionShortcutOID, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotOID, HeapRewrite: heapRewriteDefault},
	datetimeConversion:        {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentDateTime, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDateTime},
	charTextConversion:        {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	bitStringConversion:       {PairInvariant: true, FunctionExpression: functionExpressionBitTypmod, FunctionCastShortcut: functionShortcutAlways, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	arrayConversion:           {PairInvariant: false, FunctionExpression: functionExpressionArrayElement, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteAlways},
	networkConversion:         {PairInvariant: false, FunctionExpression: functionExpressionNetwork, FunctionCastShortcut: functionShortcutNetwork, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	networkTextConversion:     {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	xid8Conversion:            {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	jsonFormattedInput:        {PairInvariant: false, FunctionExpression: functionExpressionNever, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteAlways},
	jsonReturningOutput:       {PairInvariant: false, FunctionExpression: functionExpressionNever, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteAlways},
	timeIntervalConversion:    {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	integerByteaConversion:    {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	integerBitConversion:      {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	internalCharConversion:    {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	macConversion:             {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	jsonbScalarConversion:     {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	intervalTimeConversion:    {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	geometryCastConversion:    {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	rangeMultirangeConversion: {PairInvariant: false, FunctionExpression: functionExpressionDefault, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotDeny, HeapRewrite: heapRewriteDefault},
	isnConversion:             {PairInvariant: false, FunctionExpression: functionExpressionIsnEan13, FunctionCastShortcut: functionShortcutNever, SessionDependent: sessionDependentNever, ExactSnapshot: exactSnapshotAlways, HeapRewrite: heapRewriteDefault},
}

func coercionTraitsOf(m coercionMethod) coercionTraits {
	return coercionTraitTable[m]
}
