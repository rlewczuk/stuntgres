package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

// capturedSchema is one ordinary namespace Dump creates.
type capturedSchema struct {
	Name, Owner string
	Configured  bool
}

// ownedStatement is one owned definition statement: a view, extension or
// index.
type ownedStatement struct {
	Owner, SQL string
}

// schemaComment is a schema comment that differs from its baseline.
type schemaComment struct{ Name, Text string }

// `Capture` is everything Dump reads from the engine. The root fills it under
// Engine.mu and hands it over: after the unlock Dump reads only the capture,
// sorting and completing it in place, and the root never reads it again.
type Capture struct {
	captureReads
	captureObjects
	captureSnapshots
	capturePositions
	captureOrder
}

// captureReads is copied from Source once in collection, read-only afterwards.
type captureReads struct {
	scope         DumpScope
	bootstrapName string // Captured name for cluster-owned bootstrap directives.
	// catalog binds private key names until the terminal renames;
	// originalCatalog keeps the captured names for later definitions and
	// values.
	catalog, originalCatalog   catalog.Read
	originalRoles, domainRoles authorization.Read
	constraintReplay           *partition.ConstraintReplay
	aclOutput                  regobj.ACLItemOutput
	externalRequirements       []fdw.ExternalRequirement
	originProgress             map[ids.OID]uint64
}

// captureObjects is what the collectors found, rendered into sections.
type captureObjects struct {
	// preamble reconstructs bootstrap identity changes before ordinary
	// namespaces are created.
	preamble              []string
	tablespaces           []*catalog.Tablespace // Renamed fixed-OID builtins only.
	schemas               []capturedSchema
	schemaComments        []schemaComment
	sequenceDumps         []sequence.Dump
	domains               []*catalog.Type
	collations            []*catalog.Collation
	conversions           []*catalog.Conversion
	operators             []*catalog.Operator
	accessMethods         []*catalog.AccessMethod
	operatorFamilies      []catalog.Descriptor
	operatorFamilyDrops   []index.OperatorFamilyMemberDrop
	ownedRoutines         []*catalog.Procedure
	transforms            []*catalog.Transform
	eventTriggers         []*catalog.EventTrigger
	subscriptions         []*catalog.Subscription
	replicationOrigins    []*catalog.ReplicationOrigin
	publications          []*catalog.Publication
	publicationRelations  []*catalog.PublicationRelation
	publicationNamespaces []*catalog.PublicationNamespace
	dictionaries          []*catalog.TSDictionary
	templates             []*catalog.TSTemplate
	configurations        []*catalog.TSConfiguration
	parsers               []*catalog.TSParser
	statistics            []*catalog.Statistics
	ginIndexes            []index.GinDumpIndex
	providerReplays       []providerReplay
	tables                []table.DumpRelation
	largeObjects          []*catalog.LargeObject // Separate class-local order, outside graph's numeric keys.
	materialized          []table.DumpRelation
	views                 []ownedStatement
	viewRoutineNames      map[ids.OID]viewRoutineReplay
	indexes               []ownedStatement
	brinMaintenance       []brinDumpState
	composites            map[ids.OID]*catalog.Relation
	foreignDeclarations   map[ids.OID]dump.Statement
	// foreignTables retains declaration metadata only; never heap rows/frontiers.
	foreignTables map[ids.OID]table.DumpRelation
}

// captureSnapshots is taken by CaptureDump after collection.
type captureSnapshots struct {
	extendedStatistics  []storage.ExtendedStatisticsSnapshot
	attributeStatistics []storage.AttributeStatisticsSnapshot
	relationStatistics  []storage.RelationStatisticsSnapshot
	auxiliaryForks      []storage.AuxiliaryForkSnapshot
	initialPrivileges   *InitialPrivilegesMetadata
}

// capturePositions maps OID to position in tables, views and indexes.
type capturePositions struct {
	viewIndices  map[ids.OID]int
	tableIndices map[ids.OID]int
	indexIndices map[ids.OID]int
}

// captureOrder is the dependency graph and deferral sets that collection
// starts and Dump completes.
type captureOrder struct {
	graph dump.Graph
	// foreignDefaults replay after every provider/name phase, independently
	// of ordinary table deferral and without physical rows or storage.
	foreignDefaults map[ids.OID]map[int32]bool
	// Deferral removes only eligible definitions' edges. Inline consumers keep
	// their prerequisites, including providers shared with deferred defaults.
	inlinePredecessors map[ids.OID][]ids.OID
	deferDefaults      bool
}

// Dump orders a captured catalog and writes it to dst as a SQL script. It
// takes over capture: it sorts and completes it in place. Dump reads no engine
// state; it renders against the capture's catalog and role reads only.
func Dump(ctx context.Context, capture *Capture, dst io.Writer) error {
	// Enable exact literal rendering, but bootstrap only if an emitted value
	// actually needs raw replay. Declared REAL columns alone require no helper.
	ctx = regobj.Float4DumpContext(regobj.ACLItemOutputContext(ctx, capture.aclOutput))
	script, err := buildDumpScript(ctx, capture)
	if err != nil {
		return err
	}
	w := &dumpWriter{ctx: ctx, dst: dst, bootstrapName: capture.bootstrapName}
	if len(script.storedGroups.foreignKeyModes) != 0 {
		w.seal, w.sealBuffer = sha256.New(), make([]byte, 4096)
	}
	if policy := capture.catalog.CatalogOwner().Sepgsql; policy != nil {
		requirement, err := captureSepgsqlRequirement(ctx, capture.originalCatalog)
		if err != nil {
			return err
		}
		comment, err := requirement.Comment()
		if err != nil {
			return err
		}
		if err := w.emit(comment); err != nil {
			return err
		}
	}
	for _, runtime := range capture.catalog.CatalogOwner().HostRuntimes {
		if err := w.emit(runtime.ReplayComment()); err != nil {
			return err
		}
	}
	for _, required := range capture.externalRequirements {
		if err := w.emit(required.Comment()); err != nil {
			return err
		}
	}
	if script.casts.rawFloat4 {
		final, exists := capture.catalog.Cast(sqltype.Xid, sqltype.Float4)
		if !exists || final.Method != "b" || script.casts.rawFinalDeferred {
			if err := w.forceOwner(w.bootstrapOwner()); err != nil {
				return err
			}
			if err := w.emit("CREATE CAST (pg_catalog.xid AS pg_catalog.float4) WITHOUT FUNCTION;\n"); err != nil {
				return err
			}
			script.casts.rawHelper = true
		}
	}
	for _, section := range dumpSections {
		if err := section.emit(ctx, script, w); err != nil {
			return err
		}
	}
	if w.comparisonContext {
		if err := w.emit("-- " + comparisonContextEnd + "\nRESET search_path;\n"); err != nil {
			return err
		}
	}
	if err := emitDumpPendingDetaches(ctx, script, w); err != nil {
		return err
	}
	if w.seal != nil {
		seal := hex.EncodeToString(w.seal.Sum(nil))
		w.seal = nil // The terminal native footer is excluded from the SQL seal.
		for _, record := range script.storedGroups.foreignKeyModes {
			record.Seal = seal
			comment, err := record.Comment()
			if err != nil {
				return err
			}
			if err := w.emit(comment); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
