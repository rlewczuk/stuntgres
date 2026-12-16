package control

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// dumpSection is one fixed part of the Dump script.
type dumpSection struct {
	name string // for tests and error context only
	emit func(context.Context, *dumpScript, *dumpWriter) error
}

// dumpSections is the whole emission sequence, in script order. The ordered
// events sit between the pre-data and post-data sections.
var dumpSections = [...]dumpSection{
	{"routine directive", emitDumpRoutineDirective},
	{"preamble", emitDumpPreamble},
	{"tablespace names", emitDumpTablespaceNames},
	{"schemas", emitDumpSchemas},
	{"conversion schemas", emitDumpConversionSchemas},
	{"initial object authority", emitDumpInitialACLs},
	{"provider alterations", emitDumpProviderReplay},
	{"collation seeds", emitDumpCollationSeeds},
	{"conversion seeds", emitDumpConversionSeeds},
	{"operator family seeds", emitDumpOperatorFamilySeeds},
	{"schema comments", emitDumpSchemaComments},
	{"sequence creation", emitDumpSequenceCreation},
	{"collations and conversions", emitDumpTypeStatements},
	{"events", emitDumpEvents},
	{"optional support drops", emitDumpOptionalSupportDrops},
	{"index options", emitDumpIndexOptions},
	{"GIN split metadata", emitDumpGin},
	{"clustering preferences", emitDumpClusteringPreferences},
	{"replica identity", emitDumpReplicaIdentity},
	{"sequence completion", emitDumpSequenceCompletion},
	{"large objects", emitDumpLargeObjects},
	{"materialized snapshots", emitDumpMaterializedSnapshots},
	{"BRIN maintenance", emitDumpBrinMaintenance},
	{"policies", emitDumpPolicies},
	{"row security", emitDumpRowSecurity},
	{"rules", emitDumpRules},
	{"triggers", emitDumpTriggers},
	{"constraint comments", emitDumpConstraintComments},
	{"foreign defaults", emitDumpForeignDefaults},
	{"attribute ranks", emitDumpAttributeRanks},
	{"inherited column storage", emitDumpDeferredColumnStorage},
	{"index storage", emitDumpIndexStorage},
	{"object ACLs", emitDumpObjectACLs},
	{"raw codec completion", emitDumpRawCodecCompletion},
	{"publications", emitDumpPublications},
	{"subscriptions", emitDumpSubscriptions},
	{"replication origin state", emitDumpReplicationOrigins},
	{"event triggers", emitDumpEventTriggers},
	{"extended statistics snapshots", emitDumpExtendedStatistics},
	{"attribute statistics snapshots", emitDumpAttributeStatistics},
	{"relation statistics snapshots", emitDumpRelationStatistics},
	{"auxiliary fork provenance", emitDumpAuxiliaryForks},
	{"initial privileges inventory", emitDumpInitialPrivileges},
	{"security labels", emitDumpSepgsql},
}

func emitDumpInitialPrivileges(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if s.initialPrivileges == nil {
		return nil
	}
	comment, err := s.initialPrivileges.Comment()
	if err != nil {
		return err
	}
	return w.emit(comment)
}

func emitDumpRoutineDirective(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if len(s.ownedRoutines) == 0 {
		return nil
	}
	return w.emit(routine.RestoreDirective + "\n")
}

func emitDumpPreamble(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.preamble)
}

func emitDumpTablespaceNames(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	return emitObjectACLStatements(ctx, w, s.tablespaceStatements)
}

func emitDumpSchemas(_ context.Context, s *dumpScript, w *dumpWriter) error {
	sort.Slice(s.schemas, func(i, j int) bool { return s.schemas[i].Name < s.schemas[j].Name })
	for _, schema := range s.schemas {
		prefix := "CREATE SCHEMA "
		if schema.Configured {
			prefix += "IF NOT EXISTS "
		}
		if err := w.emit(prefix + catalog.QuoteIdentifier(schema.Name) + " AUTHORIZATION " + catalog.QuoteIdentifier(schema.Owner) + ";\n"); err != nil {
			return err
		}
		if schema.Configured && schema.Owner != w.bootstrapOwner() {
			if err := w.emit("ALTER SCHEMA " + catalog.QuoteIdentifier(schema.Name) + " OWNER TO " + catalog.QuoteIdentifier(schema.Owner) + ";\n"); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitDumpConversionSchemas(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.seeds.conversionSchemas)
}

func emitDumpCollationSeeds(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.seeds.statements)
}

func emitDumpConversionSeeds(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.seeds.conversionSeeds)
}

func emitDumpOperatorFamilySeeds(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if len(s.seeds.familySeeds) == 0 {
		return nil
	}
	if err := w.setOwner(w.bootstrapOwner()); err != nil {
		return err
	}
	return emitDumpLines(w, s.seeds.familySeeds)
}

func emitDumpSchemaComments(_ context.Context, s *dumpScript, w *dumpWriter) error {
	sort.Slice(s.schemaComments, func(i, j int) bool { return s.schemaComments[i].Name < s.schemaComments[j].Name })
	for _, c := range s.schemaComments {
		literal := "NULL"
		if c.Text != "" {
			literal = dump.CommentLiteral(c.Text)
		}
		if err := w.emit("COMMENT ON SCHEMA " + catalog.QuoteIdentifier(c.Name) + " IS " + literal + ";\n"); err != nil {
			return err
		}
	}
	return nil
}

func emitDumpSequenceCreation(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.sequences.creation)
}

func emitDumpTypeStatements(_ context.Context, s *dumpScript, w *dumpWriter) error {
	for _, statements := range [2][]dump.Statement{s.seeds.collationStatements, s.seeds.conversionStatements} {
		for _, declaration := range statements {
			if err := w.setOwner(declaration.Owner); err != nil {
				return err
			}
			if err := w.emit(declaration.SQL); err != nil {
				return err
			}
		}
	}
	return nil
}

// emitDumpOptionalSupportDrops replays lawful removals of loose extension
// support members after indexes have been created, so an existing index with
// captured class options (such as GiST siglen) replays before slot 10 is dropped.
func emitDumpOptionalSupportDrops(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if len(s.installation.optionalDrops) == 0 {
		return nil
	}
	if err := w.forceOwner(w.bootstrapOwner()); err != nil {
		return err
	}
	return emitDumpLines(w, s.installation.optionalDrops)
}

// All final names and implicit backing indexes exist after the event stream.
// Replay options separately so canonical CREATE stays within its own capability.
func emitDumpIndexOptions(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	var indexes []*catalog.Relation
	for _, r := range s.originalCatalog.Relations() {
		if r.SQLIndex == nil || len(r.StorageOptions.Base) == 0 {
			continue
		}
		ns, ok := s.originalCatalog.Namespace(r.Namespace())
		if !ok || ns.Temporary != (ids.SessionToken{}) {
			continue
		}
		indexes = append(indexes, r)
	}
	slices.SortFunc(indexes, func(a, b *catalog.Relation) int {
		if order := strings.Compare(s.originalCatalog.Get(a.Namespace()).Name(), s.originalCatalog.Get(b.Namespace()).Name()); order != 0 {
			return order
		}
		return strings.Compare(a.Name(), b.Name())
	})
	for _, r := range indexes {
		if err := ctx.Err(); err != nil {
			return err
		}
		owner, err := s.domainRoles.Descriptor(r.Owner)
		if err != nil {
			return err
		}
		// Reloptions complete the same captured index reconstruction as CREATE.
		// Its table-derived owner may have no schema lookup or creation rights.
		if err := w.emit("SET SESSION AUTHORIZATION DEFAULT;\n"); err != nil {
			return err
		}
		w.currentOwner = ""
		qualified := catalog.QuoteIdentifier(s.originalCatalog.Get(r.Namespace()).Name()) + "." + catalog.QuoteIdentifier(r.Name())
		if err := w.emit("ALTER INDEX " + qualified + " SET (" + index.OptionsSQL(r.StorageOptions.Base) + ");\n"); err != nil {
			return err
		}
		if err := w.setOwner(owner.Name); err != nil {
			return err
		}
	}
	return nil
}

func emitDumpSequenceCompletion(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpLines(w, s.sequences.completion)
}

func emitDumpMaterializedSnapshots(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	slices.SortFunc(s.materialized, func(a, b table.DumpRelation) int {
		if order := strings.Compare(a.Schema, b.Schema); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	for i := range s.materialized {
		if err := view.EmitMaterializedSnapshot(ctx, &s.materialized[i], s.originalCatalog, w.emit); err != nil {
			return err
		}
	}
	return nil
}

func emitDumpPolicies(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpGroups(s.catalog, w, s.storedGroups.policies)
}

func emitDumpRowSecurity(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpGroups(s.catalog, w, s.storedGroups.security)
}

// emitDumpRules writes user rules post-data: importing ordinary INSERT rows
// must not rewrite fixture data before every relation and original stored
// row exists.
func emitDumpRules(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpGroups(s.catalog, w, s.storedGroups.rules)
}

// Trigger definitions follow saved data so Restore never transforms rows twice.
func emitDumpTriggers(_ context.Context, s *dumpScript, w *dumpWriter) error {
	return emitDumpGroups(s.catalog, w, s.storedGroups.triggers)
}

func emitDumpForeignDefaults(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if len(s.foreignDefaultStatements) == 0 {
		return nil
	}
	if err := w.forceOwner(w.bootstrapOwner()); err != nil {
		return err
	}
	for _, statement := range s.foreignDefaultStatements {
		if err := s.emitCastConsumer(w, statement.Site, w.bootstrapOwner(), func(emit func(string) error) error { return emit(statement.SQL) }); err != nil {
			return err
		}
	}
	// The authentic final rows remain ordinary CREATE CAST declarations,
	// ordered by their original dependency graph, exactly once after the
	// last historical foreign DEFAULT window.
	for _, event := range s.events.order {
		if event.Phase == dump.Declaration && s.casts.lateForeign[event.OID] {
			if err := emitDumpDeclaration(w.ctx, s, w, event); err != nil {
				return err
			}
		}
	}
	if err := w.emit("SET SESSION AUTHORIZATION DEFAULT;\n"); err != nil {
		return err
	}
	// DEFAULT is the interpreter's login identity, not necessarily postgres.
	w.currentOwner = ""
	return nil
}

// emitDumpAttributeRanks repairs array ranks. INHERITS reconstructs every
// inherited/merged declaration with rank zero. Repair only the lost metadata
// after all owner SQL, as genuine PostgreSQL catalog SQL under the
// authenticated administrator, not as replay comments.
func emitDumpAttributeRanks(_ context.Context, s *dumpScript, w *dumpWriter) error {
	rankAuthority := false
	for _, event := range s.events.order {
		index, exists := s.tableIndices[event.OID]
		if event.Phase != dump.Declaration || !exists {
			continue
		}
		table := s.tables[index]
		inheritance := table.Descriptor.Inheritance
		if inheritance == nil {
			continue
		}
		for i, column := range table.Columns {
			if column.DeclaredDimensions == 0 || len(inheritance.Columns[table.Attributes[i]].Origins) == 0 {
				continue
			}
			if !rankAuthority {
				if err := w.emit("SET SESSION AUTHORIZATION DEFAULT;\n"); err != nil {
					return err
				}
				rankAuthority = true
			}
			qualified := catalog.QuoteIdentifier(s.catalog.Get(table.Descriptor.Namespace()).Name()) + "." + catalog.QuoteIdentifier(table.Name)
			if err := w.emit(
				fmt.Sprintf(
					"UPDATE pg_catalog.pg_attribute SET attndims=%d WHERE attrelid=%s::regclass AND attname=%s;\n",
					column.DeclaredDimensions,
					dump.CommentLiteral(qualified),
					dump.CommentLiteral(column.Name),
				),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitDumpLines(w *dumpWriter, lines []string) error {
	for _, line := range lines {
		if err := w.emit(line); err != nil {
			return err
		}
	}
	return nil
}

// emitDumpGroups writes table statement groups, each under its owner.
func emitDumpGroups(view catalog.Read, w *dumpWriter, groups []dump.Group) error {
	for _, group := range groups {
		if err := w.setOwner(group.Owner); err != nil {
			return err
		}
		if err := w.emitDefinition(view, dump.Statement{SQL: group.SQL, Binding: group.Binding}); err != nil {
			return err
		}
	}
	return nil
}

func emitDumpRawCodecCompletion(_ context.Context, s *dumpScript, w *dumpWriter) error {
	if !s.casts.rawFloat4 || !s.casts.rawHelper {
		return nil
	}
	final, exists := s.catalog.Cast(sqltype.Xid, sqltype.Float4)
	if err := w.forceOwner(w.bootstrapOwner()); err != nil {
		return err
	}
	if err := w.emit("DROP CAST (pg_catalog.xid AS pg_catalog.float4);\n"); err != nil {
		return err
	}
	if exists && final.Method != "b" {
		return w.emit(s.events.declarations[final.OID].SQL)
	}
	return nil
}
