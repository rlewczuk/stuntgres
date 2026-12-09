package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexOwnerMutations exercises one representative
// admitted mutation per catalog owner family with key probes before and after
// each publication, through direct and same held-prepared statements.
func TestReferenceSystemCatalogIndexOwnerMutations(t *testing.T) {
	for _, tc := range []struct {
		name string
		body func(*sysIndexCase)
	}{
		{"extension", sysIndexOwnerExtension},
		{"foreign", sysIndexOwnerForeign},
		{"partition_inheritance", sysIndexOwnerPartition},
		{"rewrite_trigger_policy", sysIndexOwnerRewriteTriggerPolicy},
		{"publication", sysIndexOwnerPublication},
		{"shared_definitions", sysIndexOwnerSharedDefinitions},
		{"text_search", sysIndexOwnerTextSearch},
		{"statistics", sysIndexOwnerStatistics},
		{"large_object", sysIndexOwnerLargeObject},
		{"comment_default_acl", sysIndexOwnerCommentDefaultACL},
		{"type_operator_definitions", sysIndexOwnerTypeOperator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sysIndexRoutes(t, func(t *testing.T, prepared bool) {
				fixture.SchemaReferenceCleanup(t, "sir_owner_schema")
				fixture.RoleReferenceCleanup(t, []string{"sir_parameter_role", "sir_comment_role", "sir_defacl_creator", "sir_defacl_reader"})
				sysIndexReferenceCleanup(t,
					"DROP PUBLICATION IF EXISTS sir_pub",
					"DROP SUBSCRIPTION IF EXISTS sir_sub",
					"DROP SUBSCRIPTION IF EXISTS sir_sub_renamed",
					"DROP SERVER IF EXISTS sir_server CASCADE",
					"DROP FOREIGN DATA WRAPPER IF EXISTS sir_fdw CASCADE",
					"SELECT lo_unlink(oid) FROM pg_largeobject_metadata WHERE oid IN (928341::oid, 928342::oid)",
					"SELECT pg_replication_origin_drop(roname) FROM pg_replication_origin WHERE roname='sir_origin'",
				)
				p := fixture.NewScenario(t)
				sysIndexCases(t, p, func(c *sysIndexCase) {
					c.prepared = prepared
					tc.body(c)
				})
			})
		})
	}
}

func sysIndexOwnerExtension(c *sysIndexCase) {
	q := "SELECT oid,extname FROM pg_extension WHERE extname='hstore'"
	c.both(fixture.Select(q, []string{"oid", "extname"}, []string{"OID", "NAME"}, nil))
	c.exec("CREATE EXTENSION hstore")
	oid := c.oid("SELECT oid FROM pg_extension WHERE extname='hstore'")
	c.both(fixture.Select(q, []string{"oid", "extname"}, []string{"OID", "NAME"}, [][]any{{oid, "hstore"}}))
	c.count("SELECT count(*) AS n FROM pg_depend d JOIN pg_type t ON d.classid=1247 AND d.objid=t.oid WHERE d.refclassid=3079 AND d.refobjid=$1::oid AND d.deptype='e' AND t.typname='hstore'", 1, oid)
	c.exec("CREATE SCHEMA sir_owner_schema", "ALTER EXTENSION hstore SET SCHEMA sir_owner_schema")
	c.both(fixture.Select("SELECT e.oid,n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace WHERE e.extname='hstore'",
		[]string{"oid", "nspname"}, []string{"OID", "NAME"}, [][]any{{oid, "sir_owner_schema"}}))
	c.exec("DROP EXTENSION hstore")
	c.both(fixture.Select(q, []string{"oid", "extname"}, []string{"OID", "NAME"}, nil))
	c.count("SELECT count(*) AS n FROM pg_depend WHERE refclassid=3079 AND refobjid=$1::oid", 0, oid)
	c.exec("DROP SCHEMA sir_owner_schema")
}

func sysIndexOwnerForeign(c *sysIndexCase) {
	c.exec(
		"CREATE FOREIGN DATA WRAPPER sir_fdw",
		"CREATE SERVER sir_server FOREIGN DATA WRAPPER sir_fdw",
		"CREATE USER MAPPING FOR PUBLIC SERVER sir_server OPTIONS(user 'first')",
		"CREATE FOREIGN TABLE sir_foreign(a int) SERVER sir_server OPTIONS(remote 'first')",
	)
	wrapper := c.oid("SELECT oid FROM pg_foreign_data_wrapper WHERE fdwname='sir_fdw'")
	server := c.oid("SELECT oid FROM pg_foreign_server WHERE srvname='sir_server'")
	mapping := c.oid("SELECT oid FROM pg_user_mapping WHERE umserver=$1::oid AND umuser=0", server)
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_foreign'")
	wrapperQ := "SELECT oid,fdwname FROM pg_foreign_data_wrapper WHERE oid=$1::oid"
	c.both(fixture.Select(wrapperQ, []string{"oid", "fdwname"}, []string{"OID", "NAME"}, [][]any{{wrapper, "sir_fdw"}}, wrapper))
	c.both(fixture.Select("SELECT oid,srvname,srvfdw FROM pg_foreign_server WHERE oid=$1::oid",
		[]string{"oid", "srvname", "srvfdw"}, []string{"OID", "NAME", "OID"}, [][]any{{server, "sir_server", wrapper}}, server))
	mapQ := "SELECT oid,umuser,umserver,umoptions FROM pg_user_mapping WHERE umserver=$1::oid"
	c.both(fixture.Select(mapQ, []string{"oid", "umuser", "umserver", "umoptions"}, []string{"OID", "OID", "OID", "_TEXT"}, [][]any{{mapping, int64(0), server, "{user=first}"}}, server))
	ftQ := "SELECT f.ftrelid,f.ftserver,f.ftoptions FROM pg_foreign_table f WHERE f.ftrelid=$1::oid"
	c.both(fixture.Select(ftQ, []string{"ftrelid", "ftserver", "ftoptions"}, []string{"OID", "OID", "_TEXT"}, [][]any{{table, server, "{remote=first}"}}, table))
	c.exec("ALTER FOREIGN TABLE sir_foreign OPTIONS(SET remote 'second')", "ALTER USER MAPPING FOR PUBLIC SERVER sir_server OPTIONS(SET user 'second')")
	c.both(fixture.Select(ftQ, []string{"ftrelid", "ftserver", "ftoptions"}, []string{"OID", "OID", "_TEXT"}, [][]any{{table, server, "{remote=second}"}}, table))
	c.both(fixture.Select(mapQ, []string{"oid", "umuser", "umserver", "umoptions"}, []string{"OID", "OID", "OID", "_TEXT"}, [][]any{{mapping, int64(0), server, "{user=second}"}}, server))
	c.exec("ALTER FOREIGN TABLE sir_foreign RENAME TO sir_foreign_renamed")
	c.both(fixture.Select(ftQ, []string{"ftrelid", "ftserver", "ftoptions"}, []string{"OID", "OID", "_TEXT"}, [][]any{{table, server, "{remote=second}"}}, table))
	c.exec("DROP FOREIGN TABLE sir_foreign_renamed")
	c.both(fixture.Select(ftQ, []string{"ftrelid", "ftserver", "ftoptions"}, []string{"OID", "OID", "_TEXT"}, nil, table))
	c.exec("DROP USER MAPPING FOR PUBLIC SERVER sir_server")
	c.both(fixture.Select(mapQ, []string{"oid", "umuser", "umserver", "umoptions"}, []string{"OID", "OID", "OID", "_TEXT"}, nil, server))
	c.exec("DROP SERVER sir_server", "DROP FOREIGN DATA WRAPPER sir_fdw")
	c.both(fixture.Select(wrapperQ, []string{"oid", "fdwname"}, []string{"OID", "NAME"}, nil, wrapper))
	c.count("SELECT count(*) AS n FROM pg_foreign_server WHERE oid=$1::oid", 0, server)
}

func sysIndexOwnerPartition(c *sysIndexCase) {
	c.exec("CREATE TABLE sir_parent(a int) PARTITION BY RANGE(a)", "CREATE TABLE sir_child(a int)")
	parent := c.oid("SELECT oid FROM pg_class WHERE relname='sir_parent'")
	child := c.oid("SELECT oid FROM pg_class WHERE relname='sir_child'")
	inhQ := "SELECT inhrelid,inhparent,inhseqno FROM pg_inherits WHERE inhrelid=$1::oid"
	c.both(fixture.Select(inhQ, []string{"inhrelid", "inhparent", "inhseqno"}, []string{"OID", "OID", "INT4"}, nil, child))
	c.both(fixture.Select("SELECT partrelid,partstrat,partattrs FROM pg_partitioned_table WHERE partrelid=$1::oid",
		[]string{"partrelid", "partstrat", "partattrs"}, []string{"OID", "CHAR", "INT2VECTOR"}, [][]any{{parent, "r", "1"}}, parent))
	c.exec("ALTER TABLE sir_parent ATTACH PARTITION sir_child FOR VALUES FROM(0) TO(10)")
	c.both(fixture.Select(inhQ, []string{"inhrelid", "inhparent", "inhseqno"}, []string{"OID", "OID", "INT4"}, [][]any{{child, parent, int64(1)}}, child))
	c.exec("ALTER TABLE sir_parent DETACH PARTITION sir_child")
	c.both(fixture.Select(inhQ, []string{"inhrelid", "inhparent", "inhseqno"}, []string{"OID", "OID", "INT4"}, nil, child))
	c.exec("DROP TABLE sir_parent,sir_child", "CREATE TABLE sir_inherit_parent(a int)", "CREATE TABLE sir_inherit_child(b text) INHERITS(sir_inherit_parent)")
	c.both(fixture.Select("SELECT a.relname AS child,b.relname AS parent,i.inhseqno FROM pg_inherits i JOIN pg_class a ON a.oid=i.inhrelid JOIN pg_class b ON b.oid=i.inhparent WHERE a.relname='sir_inherit_child'",
		[]string{"child", "parent", "inhseqno"}, []string{"NAME", "NAME", "INT4"}, [][]any{{"sir_inherit_child", "sir_inherit_parent", int64(1)}}))
	c.exec("ALTER TABLE sir_inherit_child NO INHERIT sir_inherit_parent")
	c.count("SELECT count(*) AS n FROM pg_inherits WHERE inhrelid=(SELECT oid FROM pg_class WHERE relname='sir_inherit_child')", 0)
	c.exec("DROP TABLE sir_inherit_child,sir_inherit_parent")
}

func sysIndexOwnerRewriteTriggerPolicy(c *sysIndexCase) {
	c.exec(
		"CREATE TABLE sir_rule(a int)",
		"CREATE TABLE sir_log(a int)",
		"CREATE RULE sir_rule_insert AS ON INSERT TO sir_rule DO ALSO INSERT INTO sir_log VALUES(NEW.a)",
		"CREATE FUNCTION sir_trigger_fn() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END;'",
		"CREATE TRIGGER sir_trigger BEFORE INSERT ON sir_rule FOR EACH ROW EXECUTE FUNCTION sir_trigger_fn()",
		"CREATE POLICY sir_policy ON sir_rule USING(a>0)",
	)
	ruleQ := "SELECT r.rulename,c.relname FROM pg_rewrite r JOIN pg_class c ON c.oid=r.ev_class WHERE c.relname='sir_rule'"
	c.both(fixture.Select(ruleQ, []string{"rulename", "relname"}, []string{"NAME", "NAME"}, [][]any{{"sir_rule_insert", "sir_rule"}}))
	trigger := c.oid("SELECT oid FROM pg_trigger WHERE tgname='sir_trigger'")
	policy := c.oid("SELECT oid FROM pg_policy WHERE polname='sir_policy'")
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_rule'")
	tq := "SELECT oid,tgrelid,tgname,tgconstraint FROM pg_trigger WHERE oid=$1::oid"
	pq := "SELECT oid,polrelid,polname FROM pg_policy WHERE oid=$1::oid"
	c.both(fixture.Select(tq, []string{"oid", "tgrelid", "tgname", "tgconstraint"}, []string{"OID", "OID", "NAME", "OID"}, [][]any{{trigger, table, "sir_trigger", int64(0)}}, trigger))
	c.both(fixture.Select(pq, []string{"oid", "polrelid", "polname"}, []string{"OID", "OID", "NAME"}, [][]any{{policy, table, "sir_policy"}}, policy))
	c.exec(
		"ALTER RULE sir_rule_insert ON sir_rule RENAME TO sir_rule_renamed",
		"ALTER TRIGGER sir_trigger ON sir_rule RENAME TO sir_trigger_renamed",
		"ALTER POLICY sir_policy ON sir_rule RENAME TO sir_policy_renamed",
	)
	c.both(fixture.Select(ruleQ, []string{"rulename", "relname"}, []string{"NAME", "NAME"}, [][]any{{"sir_rule_renamed", "sir_rule"}}))
	c.both(fixture.Select(tq, []string{"oid", "tgrelid", "tgname", "tgconstraint"}, []string{"OID", "OID", "NAME", "OID"}, [][]any{{trigger, table, "sir_trigger_renamed", int64(0)}}, trigger))
	c.both(fixture.Select(pq, []string{"oid", "polrelid", "polname"}, []string{"OID", "OID", "NAME"}, [][]any{{policy, table, "sir_policy_renamed"}}, policy))
	c.exec("DROP RULE sir_rule_renamed ON sir_rule", "DROP TRIGGER sir_trigger_renamed ON sir_rule", "DROP POLICY sir_policy_renamed ON sir_rule")
	c.both(fixture.Select(ruleQ, []string{"rulename", "relname"}, []string{"NAME", "NAME"}, nil))
	c.both(fixture.Select(tq, []string{"oid", "tgrelid", "tgname", "tgconstraint"}, []string{"OID", "OID", "NAME", "OID"}, nil, trigger))
	c.both(fixture.Select(pq, []string{"oid", "polrelid", "polname"}, []string{"OID", "OID", "NAME"}, nil, policy))

	// Constraint trigger links pg_trigger.tgconstraint to pg_constraint.oid.
	c.exec("CREATE CONSTRAINT TRIGGER sir_ct AFTER INSERT ON sir_rule DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION sir_trigger_fn()")
	ctOID := c.oid("SELECT oid FROM pg_trigger WHERE tgrelid=$1::oid AND tgname='sir_ct'", table)
	conOID := c.oid("SELECT oid FROM pg_constraint WHERE conrelid=$1::oid AND conname='sir_ct'", table)
	c.both(fixture.Select(tq, []string{"oid", "tgrelid", "tgname", "tgconstraint"}, []string{"OID", "OID", "NAME", "OID"}, [][]any{{ctOID, table, "sir_ct", conOID}}, ctOID))
	c.exec("ALTER TRIGGER sir_ct ON sir_rule RENAME TO sir_ct_renamed")
	c.both(fixture.Select(tq, []string{"oid", "tgrelid", "tgname", "tgconstraint"}, []string{"OID", "OID", "NAME", "OID"}, [][]any{{ctOID, table, "sir_ct_renamed", conOID}}, ctOID))
	c.exec("DROP TRIGGER sir_ct_renamed ON sir_rule")
	c.count("SELECT count(*) AS n FROM pg_trigger WHERE oid=$1::oid", 0, ctOID)
	c.count("SELECT count(*) AS n FROM pg_constraint WHERE oid=$1::oid", 0, conOID)
	c.exec("DROP TABLE sir_rule,sir_log", "DROP FUNCTION sir_trigger_fn()")
}

func sysIndexOwnerPublication(c *sysIndexCase) {
	c.exec("CREATE SCHEMA sir_owner_schema", "CREATE TABLE sir_pub_a(a int)", "CREATE TABLE sir_pub_b(a int)", "CREATE PUBLICATION sir_pub")
	pub := c.oid("SELECT oid FROM pg_publication WHERE pubname='sir_pub'")
	pubQ := "SELECT oid,pubname FROM pg_publication WHERE oid=$1::oid"
	c.both(fixture.Select(pubQ, []string{"oid", "pubname"}, []string{"OID", "NAME"}, [][]any{{pub, "sir_pub"}}, pub))
	relQ := "SELECT c.relname,r.prpubid FROM pg_publication_rel r JOIN pg_class c ON c.oid=r.prrelid WHERE r.prpubid=$1::oid ORDER BY c.relname"
	checkRels := func(names ...string) {
		rows := [][]any{}
		for _, n := range names {
			rows = append(rows, []any{n, pub})
		}
		c.both(fixture.Select(relQ, []string{"relname", "prpubid"}, []string{"NAME", "OID"}, rows, pub))
	}
	checkRels()
	c.exec("ALTER PUBLICATION sir_pub ADD TABLE sir_pub_a,sir_pub_b")
	checkRels("sir_pub_a", "sir_pub_b")
	c.count("SELECT count(*) AS n FROM pg_publication_rel WHERE prpubid=$1::oid", 2, pub)
	c.exec("ALTER PUBLICATION sir_pub SET TABLE sir_pub_b")
	checkRels("sir_pub_b")
	c.exec("ALTER PUBLICATION sir_pub DROP TABLE sir_pub_b")
	checkRels()
	c.exec("ALTER PUBLICATION sir_pub ADD TABLES IN SCHEMA sir_owner_schema")
	nsQ := "SELECT n.nspname,m.pnpubid FROM pg_publication_namespace m JOIN pg_namespace n ON n.oid=m.pnnspid WHERE m.pnpubid=$1::oid"
	c.both(fixture.Select(nsQ, []string{"nspname", "pnpubid"}, []string{"NAME", "OID"}, [][]any{{"sir_owner_schema", pub}}, pub))
	c.exec("ALTER PUBLICATION sir_pub DROP TABLES IN SCHEMA sir_owner_schema")
	c.both(fixture.Select(nsQ, []string{"nspname", "pnpubid"}, []string{"NAME", "OID"}, nil, pub))
	c.exec("DROP PUBLICATION sir_pub")
	c.both(fixture.Select(pubQ, []string{"oid", "pubname"}, []string{"OID", "NAME"}, nil, pub))
	c.exec("DROP TABLE sir_pub_a,sir_pub_b", "DROP SCHEMA sir_owner_schema")
}

func sysIndexOwnerSharedDefinitions(c *sysIndexCase) {
	c.exec("CREATE SUBSCRIPTION sir_sub CONNECTION 'application_name=sir' PUBLICATION sir_remote WITH(connect=false,slot_name=NONE)")
	sub := c.oid("SELECT oid FROM pg_subscription WHERE subname='sir_sub'")
	subQ := "SELECT oid,subname,subdbid=(SELECT oid FROM pg_database WHERE datname=current_database()) AS database_link,subenabled FROM pg_subscription WHERE oid=$1::oid"
	c.both(fixture.Select(subQ, []string{"oid", "subname", "database_link", "subenabled"}, []string{"OID", "NAME", "BOOL", "BOOL"}, [][]any{{sub, "sir_sub", true, false}}, sub))
	c.exec("ALTER SUBSCRIPTION sir_sub RENAME TO sir_sub_renamed")
	c.both(fixture.Select(subQ, []string{"oid", "subname", "database_link", "subenabled"}, []string{"OID", "NAME", "BOOL", "BOOL"}, [][]any{{sub, "sir_sub_renamed", true, false}}, sub))
	c.exec("DROP SUBSCRIPTION sir_sub_renamed")
	c.both(fixture.Select(subQ, []string{"oid", "subname", "database_link", "subenabled"}, []string{"OID", "NAME", "BOOL", "BOOL"}, nil, sub))

	origin := c.mutateNumber("SELECT pg_replication_origin_create('sir_origin') AS origin", "origin", "OID")
	if origin <= 0 || origin > 65535 {
		c.t.Fatal("invalid origin identity", origin)
	}
	originQ := "SELECT roident,roname FROM pg_replication_origin WHERE roname='sir_origin'"
	c.both(fixture.Select(originQ, []string{"roident", "roname"}, []string{"OID", "TEXT"}, [][]any{{origin, "sir_origin"}}))
	c.mutate(fixture.Select("SELECT pg_replication_origin_drop('sir_origin') AS dropped", []string{"dropped"}, []string{"VOID"}, [][]any{{""}}))
	c.both(fixture.Select(originQ, []string{"roident", "roname"}, []string{"OID", "TEXT"}, nil))

	c.exec("CREATE ROLE sir_parameter_role", "GRANT SET ON PARAMETER work_mem TO sir_parameter_role")
	param := c.oid("SELECT oid FROM pg_parameter_acl WHERE parname='work_mem'")
	paramQ := "SELECT oid,parname FROM pg_parameter_acl WHERE parname='work_mem'"
	c.both(fixture.Select(paramQ, []string{"oid", "parname"}, []string{"OID", "TEXT"}, [][]any{{param, "work_mem"}}))
	c.exec("REVOKE SET ON PARAMETER work_mem FROM sir_parameter_role")
	c.both(fixture.Select(paramQ, []string{"oid", "parname"}, []string{"OID", "TEXT"}, nil))
	c.exec("DROP ROLE sir_parameter_role")
}

func sysIndexOwnerTextSearch(c *sysIndexCase) {
	c.exec("CREATE TEXT SEARCH DICTIONARY sir_dict(TEMPLATE=pg_catalog.simple)", "CREATE TEXT SEARCH CONFIGURATION sir_cfg(PARSER=pg_catalog.default)")
	cfg := c.oid("SELECT oid FROM pg_ts_config WHERE cfgname='sir_cfg'")
	dict := c.oid("SELECT oid FROM pg_ts_dict WHERE dictname='sir_dict'")
	mapQ := "SELECT mapcfg,maptokentype,mapseqno,mapdict FROM pg_ts_config_map WHERE mapcfg=$1::oid ORDER BY mapseqno"
	c.both(fixture.Select(mapQ, []string{"mapcfg", "maptokentype", "mapseqno", "mapdict"}, []string{"OID", "INT4", "INT4", "OID"}, nil, cfg))
	c.exec("ALTER TEXT SEARCH CONFIGURATION sir_cfg ADD MAPPING FOR asciiword WITH sir_dict,pg_catalog.simple")
	c.both(fixture.Select(mapQ, []string{"mapcfg", "maptokentype", "mapseqno", "mapdict"}, []string{"OID", "INT4", "INT4", "OID"},
		[][]any{{cfg, int64(1), int64(1), dict}, {cfg, int64(1), int64(2), int64(3765)}}, cfg))
	c.exec("ALTER TEXT SEARCH CONFIGURATION sir_cfg ALTER MAPPING FOR asciiword WITH sir_dict")
	c.both(fixture.Select(mapQ, []string{"mapcfg", "maptokentype", "mapseqno", "mapdict"}, []string{"OID", "INT4", "INT4", "OID"},
		[][]any{{cfg, int64(1), int64(1), dict}}, cfg))
	c.exec("ALTER TEXT SEARCH DICTIONARY sir_dict RENAME TO sir_dict_renamed", "ALTER TEXT SEARCH CONFIGURATION sir_cfg RENAME TO sir_cfg_renamed")
	c.both(fixture.Select("SELECT oid,cfgname FROM pg_ts_config WHERE oid=$1::oid", []string{"oid", "cfgname"}, []string{"OID", "NAME"}, [][]any{{cfg, "sir_cfg_renamed"}}, cfg))
	c.both(fixture.Select("SELECT oid,dictname FROM pg_ts_dict WHERE oid=$1::oid", []string{"oid", "dictname"}, []string{"OID", "NAME"}, [][]any{{dict, "sir_dict_renamed"}}, dict))
	c.exec("ALTER TEXT SEARCH CONFIGURATION sir_cfg_renamed DROP MAPPING FOR asciiword")
	c.both(fixture.Select(mapQ, []string{"mapcfg", "maptokentype", "mapseqno", "mapdict"}, []string{"OID", "INT4", "INT4", "OID"}, nil, cfg))
	c.exec("DROP TEXT SEARCH CONFIGURATION sir_cfg_renamed", "DROP TEXT SEARCH DICTIONARY sir_dict_renamed")
	c.count("SELECT count(*) AS n FROM pg_ts_config WHERE oid=$1::oid", 0, cfg)
	c.count("SELECT count(*) AS n FROM pg_ts_dict WHERE oid=$1::oid", 0, dict)
}

func sysIndexOwnerStatistics(c *sysIndexCase) {
	c.exec("CREATE TABLE sir_stats(a int,b int)")
	c.run(c.conn, fixture.Exec("INSERT INTO sir_stats VALUES(1,1),(2,2),(3,3)", 3))
	c.exec("CREATE STATISTICS sir_stats_ext(ndistinct) ON a,b FROM sir_stats")
	stats := c.oid("SELECT oid FROM pg_statistic_ext WHERE stxname='sir_stats_ext'")
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_stats'")
	q := "SELECT oid,stxname,stxrelid,stxkeys FROM pg_statistic_ext WHERE oid=$1::oid"
	c.both(fixture.Select(q, []string{"oid", "stxname", "stxrelid", "stxkeys"}, []string{"OID", "NAME", "OID", "INT2VECTOR"}, [][]any{{stats, "sir_stats_ext", table, "1 2"}}, stats))
	dq := "SELECT stxoid,stxdinherit FROM pg_statistic_ext_data WHERE stxoid=$1::oid"
	c.both(fixture.Select(dq, []string{"stxoid", "stxdinherit"}, []string{"OID", "BOOL"}, nil, stats))
	c.exec("ANALYZE sir_stats")
	c.both(fixture.Select(dq, []string{"stxoid", "stxdinherit"}, []string{"OID", "BOOL"}, [][]any{{stats, false}}, stats))
	c.exec("ALTER STATISTICS sir_stats_ext RENAME TO sir_stats_renamed")
	c.both(fixture.Select(q, []string{"oid", "stxname", "stxrelid", "stxkeys"}, []string{"OID", "NAME", "OID", "INT2VECTOR"}, [][]any{{stats, "sir_stats_renamed", table, "1 2"}}, stats))
	c.exec("DROP STATISTICS sir_stats_renamed")
	c.both(fixture.Select(q, []string{"oid", "stxname", "stxrelid", "stxkeys"}, []string{"OID", "NAME", "OID", "INT2VECTOR"}, nil, stats))
	c.both(fixture.Select(dq, []string{"stxoid", "stxdinherit"}, []string{"OID", "BOOL"}, nil, stats))
	c.exec("DROP TABLE sir_stats")
}

func sysIndexOwnerLargeObject(c *sysIndexCase) {
	const createdID int64 = 928342
	const dataID int64 = 928341
	metaQ := "SELECT oid FROM pg_largeobject_metadata WHERE oid=$1::oid"
	chunkQ := "SELECT loid,pageno,data FROM pg_largeobject WHERE loid=$1::oid ORDER BY pageno"

	c.both(fixture.Select(metaQ, []string{"oid"}, []string{"OID"}, nil, createdID))
	c.mutate(fixture.Select("SELECT lo_create(928342::oid) AS oid", []string{"oid"}, []string{"OID"}, [][]any{{createdID}}))
	c.both(fixture.Select(metaQ, []string{"oid"}, []string{"OID"}, [][]any{{createdID}}, createdID))
	c.mutate(fixture.Select("SELECT lo_unlink(928342::oid) AS result", []string{"result"}, []string{"INT4"}, [][]any{{int64(1)}}))
	c.both(fixture.Select(metaQ, []string{"oid"}, []string{"OID"}, nil, createdID))

	c.both(fixture.Select(chunkQ, []string{"loid", "pageno", "data"}, []string{"OID", "INT4", "BYTEA"}, nil, dataID))
	c.mutate(fixture.Select("SELECT lo_from_bytea(928341::oid,decode('6162','hex')) AS oid", []string{"oid"}, []string{"OID"}, [][]any{{dataID}}))
	c.both(fixture.Select(metaQ, []string{"oid"}, []string{"OID"}, [][]any{{dataID}}, dataID))
	c.both(fixture.Select(chunkQ, []string{"loid", "pageno", "data"}, []string{"OID", "INT4", "BYTEA"}, [][]any{{dataID, int64(0), "ab"}}, dataID))
	c.mutate(fixture.Select("SELECT lo_put(928341::oid,2048::bigint,decode('63','hex')) AS result", []string{"result"}, []string{"VOID"}, [][]any{{""}}))
	c.both(fixture.Select(chunkQ, []string{"loid", "pageno", "data"}, []string{"OID", "INT4", "BYTEA"}, [][]any{{dataID, int64(0), "ab"}, {dataID, int64(1), "c"}}, dataID))
	c.exec("BEGIN")
	defer c.conn.ExecContext(c.p.Ctx, "ROLLBACK")
	c.mutate(fixture.Select("SELECT lo_truncate(lo_open(928341::oid,131072),1) AS result", []string{"result"}, []string{"INT4"}, [][]any{{int64(0)}}))
	c.exec("COMMIT")
	c.both(fixture.Select(chunkQ, []string{"loid", "pageno", "data"}, []string{"OID", "INT4", "BYTEA"}, [][]any{{dataID, int64(0), "a"}}, dataID))
	c.mutate(fixture.Select("SELECT lo_unlink(928341::oid) AS result", []string{"result"}, []string{"INT4"}, [][]any{{int64(1)}}))
	c.both(fixture.Select(chunkQ, []string{"loid", "pageno", "data"}, []string{"OID", "INT4", "BYTEA"}, nil, dataID))
	c.both(fixture.Select(metaQ, []string{"oid"}, []string{"OID"}, nil, dataID))
}

func sysIndexOwnerCommentDefaultACL(c *sysIndexCase) {
	c.exec("CREATE TABLE sir_comment_t(a int)", "CREATE ROLE sir_comment_role", "CREATE ROLE sir_defacl_creator", "CREATE ROLE sir_defacl_reader")
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_comment_t'")
	role := c.oid("SELECT oid FROM pg_authid WHERE rolname='sir_comment_role'")
	creator := c.oid("SELECT oid FROM pg_authid WHERE rolname='sir_defacl_creator'")
	pubNS := c.oid("SELECT oid FROM pg_namespace WHERE nspname='public'")

	descQ := "SELECT objoid,classoid,objsubid,description FROM pg_description WHERE objoid=$1::oid AND classoid=1259 ORDER BY objsubid"
	shdescQ := "SELECT objoid,classoid,description FROM pg_shdescription WHERE objoid=$1::oid AND classoid=1260"
	c.both(fixture.Select(descQ, []string{"objoid", "classoid", "objsubid", "description"}, []string{"OID", "OID", "INT4", "TEXT"}, nil, table))
	c.both(fixture.Select(shdescQ, []string{"objoid", "classoid", "description"}, []string{"OID", "OID", "TEXT"}, nil, role))

	c.exec("COMMENT ON TABLE sir_comment_t IS 'table note'", "COMMENT ON COLUMN sir_comment_t.a IS 'column note'", "COMMENT ON ROLE sir_comment_role IS 'role note'")
	c.both(fixture.Select(descQ, []string{"objoid", "classoid", "objsubid", "description"}, []string{"OID", "OID", "INT4", "TEXT"},
		[][]any{{table, int64(1259), int64(0), "table note"}, {table, int64(1259), int64(1), "column note"}}, table))
	c.both(fixture.Select(shdescQ, []string{"objoid", "classoid", "description"}, []string{"OID", "OID", "TEXT"},
		[][]any{{role, int64(1260), "role note"}}, role))

	c.exec("COMMENT ON TABLE sir_comment_t IS NULL", "COMMENT ON COLUMN sir_comment_t.a IS NULL", "COMMENT ON ROLE sir_comment_role IS NULL")
	c.both(fixture.Select(descQ, []string{"objoid", "classoid", "objsubid", "description"}, []string{"OID", "OID", "INT4", "TEXT"}, nil, table))
	c.both(fixture.Select(shdescQ, []string{"objoid", "classoid", "description"}, []string{"OID", "OID", "TEXT"}, nil, role))

	aclQ := "SELECT oid,defaclrole,defaclnamespace,defaclobjtype FROM pg_default_acl WHERE defaclrole=$1::oid AND defaclnamespace=$2::oid AND defaclobjtype='r'"
	c.both(fixture.Select(aclQ, []string{"oid", "defaclrole", "defaclnamespace", "defaclobjtype"}, []string{"OID", "OID", "OID", "CHAR"}, nil, creator, pubNS))
	c.exec("ALTER DEFAULT PRIVILEGES FOR ROLE sir_defacl_creator IN SCHEMA public GRANT SELECT ON TABLES TO sir_defacl_reader")
	aclOID := c.oid("SELECT oid FROM pg_default_acl WHERE defaclrole=$1::oid AND defaclnamespace=$2::oid AND defaclobjtype='r'", creator, pubNS)
	c.both(fixture.Select(aclQ, []string{"oid", "defaclrole", "defaclnamespace", "defaclobjtype"}, []string{"OID", "OID", "OID", "CHAR"},
		[][]any{{aclOID, creator, pubNS, "r"}}, creator, pubNS))
	c.exec("ALTER DEFAULT PRIVILEGES FOR ROLE sir_defacl_creator IN SCHEMA public REVOKE ALL ON TABLES FROM sir_defacl_reader")
	c.both(fixture.Select(aclQ, []string{"oid", "defaclrole", "defaclnamespace", "defaclobjtype"}, []string{"OID", "OID", "OID", "CHAR"}, nil, creator, pubNS))

	c.exec("DROP TABLE sir_comment_t", "DROP ROLE sir_comment_role,sir_defacl_creator,sir_defacl_reader")
}

func sysIndexOwnerTypeOperator(c *sysIndexCase) {
	pubNS := c.oid("SELECT oid FROM pg_namespace WHERE nspname='public'")
	c.exec(
		"CREATE TYPE sir_cast_src AS (a int)",
		"CREATE TYPE sir_cast_dst AS (a int)",
		"CREATE CAST (sir_cast_src AS sir_cast_dst) WITH INOUT",
		"CREATE CONVERSION sir_conv FOR 'UTF8' TO 'LATIN1' FROM pg_catalog.utf8_to_iso8859_1",
		`CREATE COLLATION sir_coll FROM pg_catalog."C"`,
		"CREATE OPERATOR public.#~# (LEFTARG=integer,RIGHTARG=integer,FUNCTION=pg_catalog.int4pl)",
		"CREATE OPERATOR FAMILY sir_opfam USING btree",
		"CREATE OPERATOR CLASS sir_opcls FOR TYPE integer USING btree FAMILY sir_opfam AS OPERATOR 1 < (integer,integer),OPERATOR 2 <= (integer,integer),OPERATOR 3 = (integer,integer),OPERATOR 4 >= (integer,integer),OPERATOR 5 > (integer,integer),FUNCTION 1 btint4cmp(integer,integer)",
	)
	srcType := c.oid("SELECT oid FROM pg_type WHERE typname='sir_cast_src' AND typnamespace=$1::oid", pubNS)
	dstType := c.oid("SELECT oid FROM pg_type WHERE typname='sir_cast_dst' AND typnamespace=$1::oid", pubNS)
	castOID := c.oid("SELECT oid FROM pg_cast WHERE castsource=$1::oid AND casttarget=$2::oid", srcType, dstType)
	convOID := c.oid("SELECT oid FROM pg_conversion WHERE conname='sir_conv' AND connamespace=$1::oid", pubNS)
	collOID := c.oid("SELECT oid FROM pg_collation WHERE collname='sir_coll' AND collnamespace=$1::oid", pubNS)
	oprOID := c.oid("SELECT oid FROM pg_operator WHERE oprname='#~#' AND oprleft=23 AND oprright=23 AND oprnamespace=$1::oid", pubNS)
	famOID := c.oid("SELECT oid FROM pg_opfamily WHERE opfmethod=403 AND opfname='sir_opfam' AND opfnamespace=$1::oid", pubNS)
	clsOID := c.oid("SELECT oid FROM pg_opclass WHERE opcmethod=403 AND opcname='sir_opcls' AND opcnamespace=$1::oid", pubNS)

	castQ := "SELECT oid,castsource,casttarget FROM pg_cast WHERE castsource=$1::oid AND casttarget=$2::oid"
	convQ := "SELECT oid,conname,connamespace,conforencoding,contoencoding FROM pg_conversion WHERE oid=$1::oid"
	collQ := "SELECT oid,collname,collencoding,collnamespace FROM pg_collation WHERE oid=$1::oid"
	oprQ := "SELECT oid,oprname,oprleft,oprright,oprnamespace FROM pg_operator WHERE oid=$1::oid"
	famQ := "SELECT oid,opfmethod,opfname,opfnamespace FROM pg_opfamily WHERE oid=$1::oid"
	clsQ := "SELECT oid,opcmethod,opcname,opcnamespace FROM pg_opclass WHERE oid=$1::oid"

	c.both(fixture.Select(castQ, []string{"oid", "castsource", "casttarget"}, []string{"OID", "OID", "OID"}, [][]any{{castOID, srcType, dstType}}, srcType, dstType))
	c.both(fixture.Select(convQ, []string{"oid", "conname", "connamespace", "conforencoding", "contoencoding"}, []string{"OID", "NAME", "OID", "INT4", "INT4"},
		[][]any{{convOID, "sir_conv", pubNS, int64(6), int64(8)}}, convOID))
	c.both(fixture.Select(collQ, []string{"oid", "collname", "collencoding", "collnamespace"}, []string{"OID", "NAME", "INT4", "OID"},
		[][]any{{collOID, "sir_coll", int64(-1), pubNS}}, collOID))
	c.both(fixture.Select(oprQ, []string{"oid", "oprname", "oprleft", "oprright", "oprnamespace"}, []string{"OID", "NAME", "OID", "OID", "OID"},
		[][]any{{oprOID, "#~#", int64(23), int64(23), pubNS}}, oprOID))
	c.both(fixture.Select(famQ, []string{"oid", "opfmethod", "opfname", "opfnamespace"}, []string{"OID", "OID", "NAME", "OID"},
		[][]any{{famOID, int64(403), "sir_opfam", pubNS}}, famOID))
	c.both(fixture.Select(clsQ, []string{"oid", "opcmethod", "opcname", "opcnamespace"}, []string{"OID", "OID", "NAME", "OID"},
		[][]any{{clsOID, int64(403), "sir_opcls", pubNS}}, clsOID))
	c.count("SELECT count(*) AS n FROM pg_amop WHERE amopfamily=$1::oid", 5, famOID)
	c.count("SELECT count(*) AS n FROM pg_amproc WHERE amprocfamily=$1::oid", 1, famOID)

	c.exec(
		"ALTER CONVERSION sir_conv RENAME TO sir_conv_renamed",
		"ALTER COLLATION sir_coll RENAME TO sir_coll_renamed",
		"ALTER OPERATOR CLASS sir_opcls USING btree RENAME TO sir_opcls_renamed",
		"ALTER OPERATOR FAMILY sir_opfam USING btree RENAME TO sir_opfam_renamed",
	)
	c.both(fixture.Select(convQ, []string{"oid", "conname", "connamespace", "conforencoding", "contoencoding"}, []string{"OID", "NAME", "OID", "INT4", "INT4"},
		[][]any{{convOID, "sir_conv_renamed", pubNS, int64(6), int64(8)}}, convOID))
	c.both(fixture.Select(collQ, []string{"oid", "collname", "collencoding", "collnamespace"}, []string{"OID", "NAME", "INT4", "OID"},
		[][]any{{collOID, "sir_coll_renamed", int64(-1), pubNS}}, collOID))
	c.both(fixture.Select(famQ, []string{"oid", "opfmethod", "opfname", "opfnamespace"}, []string{"OID", "OID", "NAME", "OID"},
		[][]any{{famOID, int64(403), "sir_opfam_renamed", pubNS}}, famOID))
	c.both(fixture.Select(clsQ, []string{"oid", "opcmethod", "opcname", "opcnamespace"}, []string{"OID", "OID", "NAME", "OID"},
		[][]any{{clsOID, int64(403), "sir_opcls_renamed", pubNS}}, clsOID))

	c.exec(
		"DROP OPERATOR CLASS sir_opcls_renamed USING btree",
		"DROP OPERATOR FAMILY sir_opfam_renamed USING btree",
		"DROP OPERATOR public.#~# (integer,integer)",
		"DROP COLLATION sir_coll_renamed",
		"DROP CONVERSION sir_conv_renamed",
		"DROP CAST (sir_cast_src AS sir_cast_dst)",
		"DROP TYPE sir_cast_src,sir_cast_dst",
	)
	c.both(fixture.Select(castQ, []string{"oid", "castsource", "casttarget"}, []string{"OID", "OID", "OID"}, nil, srcType, dstType))
	c.both(fixture.Select(convQ, []string{"oid", "conname", "connamespace", "conforencoding", "contoencoding"}, []string{"OID", "NAME", "OID", "INT4", "INT4"}, nil, convOID))
	c.both(fixture.Select(collQ, []string{"oid", "collname", "collencoding", "collnamespace"}, []string{"OID", "NAME", "INT4", "OID"}, nil, collOID))
	c.both(fixture.Select(oprQ, []string{"oid", "oprname", "oprleft", "oprright", "oprnamespace"}, []string{"OID", "NAME", "OID", "OID", "OID"}, nil, oprOID))
	c.both(fixture.Select(famQ, []string{"oid", "opfmethod", "opfname", "opfnamespace"}, []string{"OID", "OID", "NAME", "OID"}, nil, famOID))
	c.both(fixture.Select(clsQ, []string{"oid", "opcmethod", "opcname", "opcnamespace"}, []string{"OID", "OID", "NAME", "OID"}, nil, clsOID))
}
