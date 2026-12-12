package catalogindexes_test

import (
	"context"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
)

// TestCatalogIndexOwnerFamilies runs representative admitted mutations across
// every catalog owner family plus a second database and shared role/database
// mutations on one cluster, rebuilds and installs all 63 catalog cells on both
// databases' frontiers, asserts every declared root matches independent SQL
// authority projections, and proves continued maintenance after rebuild.
func TestCatalogIndexOwnerFamilies(t *testing.T) {
	e := engine.New()
	ctx := context.Background()

	// Core local definitions, extension, foreign objects, partitions/inheritance,
	// rules/triggers/policies, publication, shared definitions, text search,
	// extended statistics, large objects, comments, default ACLs, casts,
	// conversions, collations, operators, operator families/classes and roles.
	for _, stmt := range []string{
		"CREATE SCHEMA sir_of_ns",
		"CREATE TABLE sir_of_ns.sir_of_base(id int PRIMARY KEY, v text DEFAULT 'init', n int CONSTRAINT sir_of_ck CHECK(n>=0))",
		"CREATE INDEX sir_of_base_v ON sir_of_ns.sir_of_base(v)",
		"CREATE VIEW sir_of_ns.sir_of_view AS SELECT id, v FROM sir_of_ns.sir_of_base",
		"CREATE SEQUENCE sir_of_ns.sir_of_seq",
		"CREATE TYPE sir_of_ns.sir_of_comp AS (a int, b text)",
		"CREATE TYPE sir_of_ns.sir_of_enum AS ENUM ('low', 'high')",
		"ALTER TYPE sir_of_ns.sir_of_enum ADD VALUE 'mid' BEFORE 'high'",
		"CREATE DOMAIN sir_of_ns.sir_of_dom AS int CONSTRAINT sir_of_dom_ck CHECK(VALUE>0)",
		"CREATE FUNCTION sir_of_ns.sir_of_fn(int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT $1'",
		"CREATE FUNCTION sir_of_ns.sir_of_fn(text) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT length($1)'",
		"CREATE EXTENSION hstore",
		"CREATE FOREIGN DATA WRAPPER sir_of_fdw",
		"CREATE SERVER sir_of_srv FOREIGN DATA WRAPPER sir_of_fdw",
		"CREATE USER MAPPING FOR PUBLIC SERVER sir_of_srv OPTIONS(user 'u1')",
		"CREATE FOREIGN TABLE sir_of_ft(a int) SERVER sir_of_srv OPTIONS(remote 'r1')",
		"CREATE TABLE sir_of_part(a int) PARTITION BY RANGE(a)",
		"CREATE TABLE sir_of_part_c1 PARTITION OF sir_of_part FOR VALUES FROM (0) TO (10)",
		"CREATE TABLE sir_of_inh_parent(a int)",
		"CREATE TABLE sir_of_inh_child(b text) INHERITS (sir_of_inh_parent)",
		"CREATE TABLE sir_of_log(a int)",
		"CREATE RULE sir_of_rule AS ON INSERT TO sir_of_inh_parent DO ALSO INSERT INTO sir_of_log VALUES (NEW.a)",
		"CREATE FUNCTION sir_of_trig_fn() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END;'",
		"CREATE TRIGGER sir_of_trig BEFORE INSERT ON sir_of_inh_parent FOR EACH ROW EXECUTE FUNCTION sir_of_trig_fn()",
		"CREATE CONSTRAINT TRIGGER sir_of_ct AFTER INSERT ON sir_of_inh_parent DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION sir_of_trig_fn()",
		"CREATE POLICY sir_of_pol ON sir_of_inh_parent USING (a > 0)",
		"CREATE PUBLICATION sir_of_pub FOR TABLE sir_of_ns.sir_of_base",
		"ALTER PUBLICATION sir_of_pub ADD TABLES IN SCHEMA sir_of_ns",
		"CREATE SUBSCRIPTION sir_of_sub CONNECTION 'application_name=sir_of' PUBLICATION sir_of_remote WITH (connect=false, slot_name=NONE)",
		"SELECT pg_replication_origin_create('sir_of_origin')",
		"CREATE TEXT SEARCH DICTIONARY sir_of_dict (TEMPLATE = pg_catalog.simple)",
		"CREATE TEXT SEARCH CONFIGURATION sir_of_cfg (PARSER = pg_catalog.default)",
		"ALTER TEXT SEARCH CONFIGURATION sir_of_cfg ADD MAPPING FOR asciiword WITH sir_of_dict, pg_catalog.simple",
		"INSERT INTO sir_of_ns.sir_of_base VALUES (1, 'a', 10), (2, 'b', 20)",
		"CREATE STATISTICS sir_of_stat (ndistinct) ON id, n FROM sir_of_ns.sir_of_base",
		"ANALYZE sir_of_ns.sir_of_base",
		"SELECT lo_from_bytea(941101::oid, decode('6162', 'hex'))",
		"SELECT lo_put(941101::oid, 2048::bigint, decode('63', 'hex'))",
		"CREATE TYPE sir_of_cast_src AS (a int)",
		"CREATE TYPE sir_of_cast_dst AS (a int)",
		"CREATE CAST (sir_of_cast_src AS sir_of_cast_dst) WITH INOUT",
		"CREATE CONVERSION sir_of_conv FOR 'UTF8' TO 'LATIN1' FROM pg_catalog.utf8_to_iso8859_1",
		`CREATE COLLATION sir_of_coll FROM pg_catalog."C"`,
		"CREATE OPERATOR public.#~# (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4pl)",
		"CREATE OPERATOR FAMILY sir_of_fam USING btree",
		"CREATE OPERATOR CLASS sir_of_cls FOR TYPE integer USING btree FAMILY sir_of_fam AS OPERATOR 1 < (integer,integer), OPERATOR 2 <= (integer,integer), OPERATOR 3 = (integer,integer), OPERATOR 4 >= (integer,integer), OPERATOR 5 > (integer,integer), FUNCTION 1 btint4cmp(integer,integer)",
		"CREATE ROLE sir_of_owner",
		"CREATE ROLE sir_of_grantor",
		"CREATE ROLE sir_of_member",
		"GRANT sir_of_owner TO sir_of_grantor WITH ADMIN OPTION",
		"GRANT sir_of_owner TO sir_of_member",
		"GRANT sir_of_owner TO sir_of_member GRANTED BY sir_of_grantor",
		"GRANT SET ON PARAMETER work_mem TO sir_of_member",
		"ALTER ROLE sir_of_owner SET work_mem = '64kB'",
		"COMMENT ON TABLE sir_of_ns.sir_of_base IS 'base table comment'",
		"COMMENT ON COLUMN sir_of_ns.sir_of_base.v IS 'column comment'",
		"COMMENT ON ROLE sir_of_owner IS 'role comment'",
		"ALTER DEFAULT PRIVILEGES FOR ROLE sir_of_owner IN SCHEMA sir_of_ns GRANT SELECT ON TABLES TO sir_of_member",
		"CREATE TABLE sir_of_owned_local(id int)",
		"ALTER TABLE sir_of_owned_local OWNER TO sir_of_owner",
		"CREATE DATABASE sir_of_peer",
		"ALTER DATABASE sir_of_peer OWNER TO sir_of_owner",
		"GRANT CONNECT ON DATABASE sir_of_peer TO sir_of_member",
		"ALTER ROLE sir_of_owner IN DATABASE sir_of_peer SET work_mem = '128kB'",
		"CREATE FUNCTION sir_of_evt_fn() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN END;'",
		"CREATE EVENT TRIGGER sir_of_evt ON ddl_command_end EXECUTE FUNCTION sir_of_evt_fn()",
	} {
		enginetest.Run(t, e, stmt)
	}

	e.Mu.Lock()
	peer := e.Cluster.Targets["sir_of_peer"]
	e.Mu.Unlock()
	if peer == nil {
		t.Fatal("missing peer database engine")
	}
	for _, stmt := range []string{
		"CREATE TABLE sir_of_peer_t(id int PRIMARY KEY)",
		"ALTER TABLE sir_of_peer_t OWNER TO sir_of_owner",
		"COMMENT ON TABLE sir_of_peer_t IS 'peer comment'",
	} {
		enginetest.Run(t, peer, stmt)
	}

	parentSet := make(map[ids.OID]bool)
	var parentOIDs []ids.OID
	for d := range pgcatalog.CatalogIndexDefinitions() {
		if !parentSet[d.ParentOID] {
			parentSet[d.ParentOID] = true
			parentOIDs = append(parentOIDs, d.ParentOID)
		}
	}
	slices.Sort(parentOIDs)
	if len(parentOIDs) != 64 {
		t.Fatalf("expected 64 catalog parents, got %d", len(parentOIDs))
	}

	// Representative catalogs that must be non-empty on the primary database.
	mustPopulate := map[ids.OID]bool{
		826: true, 1214: true, 1247: true, 1249: true, 1255: true, 1259: true,
		1260: true, 1261: true, 1262: true, 1417: true, 1418: true, 2224: true,
		2328: true, 2396: true, 2602: true, 2603: true, 2604: true, 2605: true,
		2606: true, 2607: true, 2608: true, 2609: true, 2610: true, 2611: true,
		2613: true, 2615: true, 2616: true, 2617: true, 2618: true, 2619: true, 2620: true,
		2753: true, 2964: true, 2995: true, 3079: true, 3118: true, 3256: true,
		3350: true, 3381: true, 3429: true, 3456: true, 3466: true, 3501: true,
		3600: true, 3602: true, 3603: true, 6000: true, 6100: true, 6104: true,
		6106: true, 6237: true, 6243: true,
	}

	var rebuiltClassCell, rebuiltNSCell *index.CatalogCell
	for _, target := range []struct {
		name     string
		engine   *core.Engine
		checkPop bool
	}{
		{"primary", e, true},
		{"peer", peer, false},
	} {
		checked := 0
		for _, parentOID := range parentOIDs {
			rb, err := target.engine.PrepareCatalogIndexRebuild(ctx, parentOID)
			if err != nil {
				t.Fatalf("%s prepare(%d): %v", target.name, parentOID, err)
			}
			if err := rb.Validate(ctx); err != nil {
				t.Fatalf("%s validate(%d): %v", target.name, parentOID, err)
			}
			if err := rb.Install(); err != nil {
				t.Fatalf("%s install(%d): %v", target.name, parentOID, err)
			}
			cell := rb.Cell()
			if target.checkPop && mustPopulate[parentOID] && len(cell.Rows) == 0 {
				t.Fatalf("%s catalog %d (%s) unexpectedly empty", target.name, parentOID, cell.Source.Name())
			}
			for _, def := range pgcatalog.CatalogIndexesOf(parentOID) {
				root, err := cell.Root(ctx, def.IndexOID)
				if err != nil {
					t.Fatalf("%s root(%s): %v", target.name, def.Name, err)
				}
				assertRootMatchesAuthority(t, target.engine, cell, def, root)
				checked++
			}
			if target.name == "primary" {
				switch parentOID {
				case pgcatalog.ClassOID:
					rebuiltClassCell = cell
				case 2615:
					rebuiltNSCell = cell
				}
			}
		}
		if checked != 124 {
			t.Fatalf("%s checked %d roots, want 124", target.name, checked)
		}
	}

	// Continued maintenance after rebuild: a new DDL advances the frontier and
	// key probes see the new relation through a newer cell generation.
	enginetest.Run(t, e, "CREATE TABLE sir_of_after_rebuild(id int PRIMARY KEY)")
	rows := enginetest.Tuples(enginetest.Run(t, e, "SELECT relname FROM pg_class WHERE relname = 'sir_of_after_rebuild'"))
	if len(rows) != 1 || rows[0][0] != "sir_of_after_rebuild" {
		t.Fatalf("post-rebuild pg_class probe = %v, want sir_of_after_rebuild", rows)
	}
	afterNS, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	if afterNS == nil || afterNS == rebuiltNSCell || afterNS.Generation <= rebuiltNSCell.Generation {
		t.Fatalf("post-rebuild pg_namespace frontier did not advance: %p/%d vs %p/%d", afterNS, afterNS.Generation, rebuiltNSCell, rebuiltNSCell.Generation)
	}
	e.Mu.Lock()
	afterClass := e.CatalogIndexes.CellLocked(pgcatalog.ClassOID, nil, nil)
	e.Mu.Unlock()
	if afterClass == nil || afterClass == rebuiltClassCell || afterClass.Generation <= rebuiltClassCell.Generation {
		t.Fatalf("post-rebuild pg_class frontier cell did not advance: %p vs %p", afterClass, rebuiltClassCell)
	}
	for _, def := range pgcatalog.CatalogIndexesOf(pgcatalog.ClassOID) {
		root, err := afterClass.Root(ctx, def.IndexOID)
		if err != nil {
			t.Fatal(err)
		}
		assertRootMatchesAuthority(t, e, afterClass, def, root)
	}
}
