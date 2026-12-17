package plan

import "stuntgres/internal/engine/expr"

// InstalledKind identifies one installed expression wrapper type.
type InstalledKind uint8

const (
	InstalledKindNone InstalledKind = iota
	InstalledKindAmcheck
	InstalledKindAutoinc
	InstalledKindAutoprewarm
	InstalledKindBtreeGiST
	InstalledKindConnectby
	InstalledKindCrypto
	InstalledKindCube
	InstalledKindCubeSpatial
	InstalledKindDblinkAsync
	InstalledKindDblinkBuildSQLDelete
	InstalledKindDblinkBuildSQLInsert
	InstalledKindDblinkBuildSQLUpdate
	InstalledKindDblinkConnection
	InstalledKindDblinkCursor
	InstalledKindDblinkFetch
	InstalledKindDblinkGetPkey
	InstalledKindDblinkGetResult
	InstalledKindDblinkNotify
	InstalledKindDblinkQuery
	InstalledKindEarth
	InstalledKindEarthPoint
	InstalledKindLevenshtein
	InstalledKindMetaphone
	InstalledKindPageinspect
	InstalledKindPgBuffercache
	InstalledKindPgBuffercacheAggregate
	InstalledKindPgBuffercacheEviction
	InstalledKindPgFreespace
	InstalledKindPgPrewarm
	InstalledKindPgStatStatements
	InstalledKindPgStatStatementsReset
	InstalledKindPgpArmorHeaders
	InstalledKindPgrowlocks
	InstalledKindPgstattuple
	InstalledKindPgstattupleStats
	InstalledKindPgsurgery
	InstalledKindPgvisibility
	InstalledKindPostgresFDWConnection
	InstalledKindRangeConstructor
	InstalledKindSQLRoutine
	InstalledKindSSLInfo
	InstalledKindSegInterval
	InstalledKindSoundex
	InstalledKindTablefuncCrosstab
	InstalledKindTablefuncNormal
	InstalledKindText
	InstalledKindUUIDOssp
	InstalledKindVerifyHeapam
	InstalledKindXML2
	InstalledKindXML2XPathTable
)

// InstalledKindOf returns the installed-wrapper kind of node. Non-installed
// nodes return (InstalledKindNone, false).
func InstalledKindOf(node expr.Expr) (InstalledKind, bool) {
	w, ok := node.(interface{ InstalledKind() InstalledKind })
	if !ok {
		return InstalledKindNone, false
	}
	return w.InstalledKind(), true
}
