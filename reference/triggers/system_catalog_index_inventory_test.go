package reference_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexInventory checks the REL_18_6 declared
// indexes of the represented system catalogs: their pg_class, pg_index,
// pg_attribute, pg_opclass and pg_constraint rows. pg_statistic (2619) is not
// represented, so its index 2696 is outside the expected inventory.
func TestReferenceSystemCatalogIndexInventory(t *testing.T) {
	parents, shared, unique, primary := map[int64][]sysIndexDeclaration{}, map[int64]bool{}, 0, 0
	for _, d := range sysIndexDeclarations {
		parents[d.relation] = append(parents[d.relation], d)
		if d.shared {
			shared[d.relation] = true
		}
		if d.unique {
			unique++
		}
		if d.primary {
			primary++
		}
	}
	if len(sysIndexDeclarations) != 123 || len(parents) != 63 || len(shared) != 11 || unique != 109 || primary != 61 {
		t.Fatal("manifest must cover 123 keys, 63 tables, 11 shared, 109 constraints, 61 primary")
	}
	relations := make([]int64, 0, len(parents))
	for parent := range parents {
		relations = append(relations, parent)
	}
	sort.Slice(relations, func(i, j int) bool { return relations[i] < relations[j] })
	// One bounded scenario per parent keeps every scenario within its budget.
	for _, parent := range relations {
		definitions := parents[parent]
		sort.Slice(definitions, func(i, j int) bool { return definitions[i].oid < definitions[j].oid })
		t.Run(definitions[0].parent, func(t *testing.T) {
			sysIndexCases(t, fixture.NewScenario(t), func(c *sysIndexCase) {
				var rows [][]any
				for _, d := range definitions {
					rows = append(rows, []any{d.oid, d.relation})
				}
				c.both(fixture.Select("SELECT indexrelid,indrelid FROM pg_index WHERE indrelid=$1::oid ORDER BY indexrelid",
					[]string{"indexrelid", "indrelid"}, []string{"OID", "OID"}, rows, parent))
				for _, d := range definitions {
					sysIndexInventory(c, d)
				}
			})
		})
	}
	t.Run("pinned_constraints", func(t *testing.T) {
		// initdb's constraint identities are fixed by the release and, like
		// every pinned object, take part in no dependency. The weighted sum
		// pairs every constraint with its index.
		sysIndexCases(t, fixture.NewScenario(t), func(c *sysIndexCase) {
			c.both(fixture.Select("SELECT count(*) AS n,min(oid::int8) AS low,max(oid::int8) AS high,sum(conindid::int8*oid::int8)::int8 AS pairs FROM pg_constraint WHERE conindid BETWEEN 1::oid AND 11999::oid AND conindid<>2696::oid",
				[]string{"n", "low", "high", "pairs"}, []string{"INT8", "INT8", "INT8", "INT8"}, [][]any{{int64(109), int64(10116), int64(10306), int64(3573188645)}}))
			c.count("SELECT count(*) AS n FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid BETWEEN 1::oid AND 11999::oid AND EXISTS(SELECT 1 FROM pg_index i WHERE i.indexrelid=d.objid)", 0)
			c.count("SELECT count(*) AS n FROM pg_depend d WHERE d.refclassid='pg_class'::regclass AND d.refobjid BETWEEN 1::oid AND 11999::oid AND EXISTS(SELECT 1 FROM pg_index i WHERE i.indexrelid=d.refobjid)", 0)
			c.count("SELECT count(*) AS n FROM pg_depend WHERE classid='pg_constraint'::regclass AND objid BETWEEN 1::oid AND 11999::oid", 0)
		})
	})
	t.Run("views_and_functions", func(t *testing.T) {
		sysIndexCases(t, fixture.NewScenario(t), func(c *sysIndexCase) {
			c.count("SELECT count(*) AS n FROM pg_indexes WHERE schemaname='pg_catalog' AND indexname<>'pg_statistic_relid_att_inh_index'", 123)
			c.both(fixture.Select("SELECT indexrelid::int8 AS oid,pg_get_indexdef(indexrelid) AS def FROM pg_index WHERE indexrelid IN (1233::oid,2662::oid,2663::oid,2691::oid,3597::oid) ORDER BY 1",
				[]string{"oid", "def"}, []string{"INT8", "TEXT"}, [][]any{
					{int64(1233), "CREATE INDEX pg_shdepend_reference_index ON pg_catalog.pg_shdepend USING btree (refclassid, refobjid)"},
					{int64(2662), "CREATE UNIQUE INDEX pg_class_oid_index ON pg_catalog.pg_class USING btree (oid)"},
					{int64(2663), "CREATE UNIQUE INDEX pg_class_relname_nsp_index ON pg_catalog.pg_class USING btree (relname, relnamespace)"},
					{int64(2691), "CREATE UNIQUE INDEX pg_proc_proname_args_nsp_index ON pg_catalog.pg_proc USING btree (proname, proargtypes, pronamespace)"},
					{int64(3597), "CREATE UNIQUE INDEX pg_seclabel_object_index ON pg_catalog.pg_seclabel USING btree (objoid, classoid, objsubid, provider)"},
				}))
			c.both(fixture.Select("SELECT tablename,indexname,tablespace FROM pg_indexes WHERE schemaname='pg_catalog' AND indexname IN ('pg_class_oid_index','pg_authid_oid_index') ORDER BY 2",
				[]string{"tablename", "indexname", "tablespace"}, []string{"NAME", "NAME", "NAME"}, [][]any{
					{"pg_authid", "pg_authid_oid_index", "pg_global"},
					{"pg_class", "pg_class_oid_index", nil},
				}))
			c.both(fixture.Select("SELECT 'pg_class_oid_index'::regclass::oid::int8 AS oid,'pg_catalog.pg_auth_members_grantor_index'::regclass::oid::int8 AS shared_oid,pg_index_column_has_property('pg_class_oid_index'::regclass,1,'asc') AS asc",
				[]string{"oid", "shared_oid", "asc"}, []string{"INT8", "INT8", "BOOL"}, [][]any{{int64(2662), int64(6302), true}}))
			c.count("SELECT count(*) AS n FROM pg_class p WHERE p.oid IN (SELECT indrelid FROM pg_index WHERE indexrelid BETWEEN 1::oid AND 11999::oid AND indrelid<>2619::oid) AND p.relhasindex AND p.relkind='r' AND p.relnamespace='pg_catalog'::regnamespace", 63)
		})
	})
	t.Run("empty_label_sources", func(t *testing.T) {
		sysIndexCases(t, fixture.NewScenario(t), func(c *sysIndexCase) {
			c.both(fixture.Select("SELECT objoid,classoid,objsubid,provider,label FROM pg_seclabel", []string{"objoid", "classoid", "objsubid", "provider", "label"}, []string{"OID", "OID", "INT4", "TEXT", "TEXT"}, nil))
			c.both(fixture.Select("SELECT objoid,classoid,provider,label FROM pg_shseclabel", []string{"objoid", "classoid", "provider", "label"}, []string{"OID", "OID", "TEXT", "TEXT"}, nil))
		})
	})
}

var sysIndexClassNames = map[int64]string{1981: "oid_ops", 10028: "name_ops", 1979: "int2_ops", 1978: "int4_ops", 10012: "float4_ops", 10007: "char_ops", 10003: "bool_ops", 3126: "text_ops", 10032: "oidvector_ops"}
var sysIndexClassFamilies = map[int64]int64{1981: 1989, 10028: 1994, 1979: 1976, 1978: 1976, 10012: 1970, 10007: 429, 10003: 424, 3126: 1994, 10032: 1991}

func sysIndexInventory(c *sysIndexCase, d sysIndexDeclaration) {
	c.t.Helper()
	n := int64(len(d.keys))
	tablespace := int64(0)
	if d.shared {
		tablespace = 1664
	}
	c.both(fixture.Select(`SELECT c.oid,c.relname,c.relnamespace,c.relkind,c.relam,c.relisshared,c.reltablespace,c.relnatts,p.oid AS parent_oid,p.relname AS parent_name,p.relkind AS parent_kind,p.relhasindex,p.relisshared AS parent_shared,i.indisunique,i.indisprimary,i.indimmediate,i.indisvalid,i.indisready,i.indislive,i.indisexclusion,i.indnullsnotdistinct,i.indisclustered,i.indcheckxmin,i.indisreplident,i.indnatts,i.indnkeyatts,i.indexprs,i.indpred FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid JOIN pg_class p ON p.oid=i.indrelid WHERE c.oid=$1::oid`,
		[]string{"oid", "relname", "relnamespace", "relkind", "relam", "relisshared", "reltablespace", "relnatts", "parent_oid", "parent_name", "parent_kind", "relhasindex", "parent_shared", "indisunique", "indisprimary", "indimmediate", "indisvalid", "indisready", "indislive", "indisexclusion", "indnullsnotdistinct", "indisclustered", "indcheckxmin", "indisreplident", "indnatts", "indnkeyatts", "indexprs", "indpred"},
		[]string{"OID", "NAME", "OID", "CHAR", "OID", "BOOL", "OID", "INT2", "OID", "NAME", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "INT2", "INT2", "PG_NODE_TREE", "PG_NODE_TREE"},
		[][]any{{d.oid, d.name, int64(11), "i", int64(403), d.shared, tablespace, n, d.relation, d.parent, "r", true, d.shared, d.unique, d.primary, true, true, true, true, false, false, false, false, false, n, n, nil, nil}}, d.oid))
	vectors := make([][]string, 4)
	for _, k := range d.keys {
		vectors[0] = append(vectors[0], fmt.Sprint(k.number))
		vectors[1] = append(vectors[1], fmt.Sprint(k.class))
		vectors[2] = append(vectors[2], fmt.Sprint(k.collation))
		vectors[3] = append(vectors[3], "0")
	}
	c.both(fixture.Select("SELECT indkey,indclass,indcollation,indoption FROM pg_index WHERE indexrelid=$1::oid", []string{"indkey", "indclass", "indcollation", "indoption"}, []string{"INT2VECTOR", "OIDVECTOR", "OIDVECTOR", "INT2VECTOR"},
		[][]any{{strings.Join(vectors[0], " "), strings.Join(vectors[1], " "), strings.Join(vectors[2], " "), strings.Join(vectors[3], " ")}}, d.oid))
	for j, k := range d.keys {
		// Subscripts assert the typed vector contents, not only their output.
		q := fmt.Sprintf(`SELECT i.indkey[%d] AS key_number,i.indclass[%d] AS class_oid,i.indcollation[%d] AS key_collation,a.attname,a.atttypid,x.attnum AS index_attnum,x.attname AS index_attname,x.atttypid AS storage_type,x.attcollation AS index_collation,o.opcname,o.opcmethod,o.opcnamespace,o.opcfamily,o.opcdefault FROM pg_index i JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=i.indkey[%d] JOIN pg_attribute x ON x.attrelid=i.indexrelid AND x.attnum=%d JOIN pg_opclass o ON o.oid=i.indclass[%d] WHERE i.indexrelid=$1::oid`, j, j, j, j, j+1, j)
		c.both(fixture.Select(q, []string{"key_number", "class_oid", "key_collation", "attname", "atttypid", "index_attnum", "index_attname", "storage_type", "index_collation", "opcname", "opcmethod", "opcnamespace", "opcfamily", "opcdefault"},
			[]string{"INT2", "OID", "OID", "NAME", "OID", "INT2", "NAME", "OID", "OID", "NAME", "OID", "OID", "OID", "BOOL"},
			[][]any{{k.number, k.class, k.collation, k.name, k.typ, int64(j + 1), k.name, k.storage, k.collation, sysIndexClassNames[k.class], int64(403), int64(11), sysIndexClassFamilies[k.class], true}}, d.oid))
	}
	if !d.unique {
		c.count("SELECT count(*) AS n FROM pg_constraint WHERE conindid=$1::oid", 0, d.oid)
		return
	}
	constraint := c.number("SELECT oid::int8 FROM pg_constraint WHERE conindid=$1::oid AND conrelid=$2::oid", d.oid, d.relation)
	if constraint < 10116 || constraint > 10306 {
		c.t.Fatal("constraint identity outside the release range", constraint)
	}
	kind := "u"
	if d.primary {
		kind = "p"
	}
	c.both(fixture.Select("SELECT oid,conname,connamespace,contype,conrelid,conindid,conkey,condeferrable,condeferred,convalidated FROM pg_constraint WHERE conindid=$1::oid",
		[]string{"oid", "conname", "connamespace", "contype", "conrelid", "conindid", "conkey", "condeferrable", "condeferred", "convalidated"},
		[]string{"OID", "NAME", "OID", "CHAR", "OID", "OID", "_INT2", "BOOL", "BOOL", "BOOL"},
		[][]any{{constraint, d.name, int64(11), kind, d.relation, d.oid, "{" + strings.Join(vectors[0], ",") + "}", false, false, true}}, d.oid))
}

// REL_18_6 DECLARE_INDEX inventory, independent of the native definitions:
// stable attribute numbers, attribute types, operator classes, collations and
// index storage types follow the catalog headers.
type sysIndexKey struct {
	number                         int64
	name                           string
	typ, class, collation, storage int64
}

type sysIndexDeclaration struct {
	oid                     int64
	name, parent            string
	relation                int64
	shared, unique, primary bool
	keys                    []sysIndexKey
}

var sysIndexDeclarations = []sysIndexDeclaration{
	{2650, "pg_aggregate_fnoid_index", "pg_aggregate", 2600, false, true, true, []sysIndexKey{{1, "aggfnoid", 24, 1981, 0, 24}}},
	{2651, "pg_am_name_index", "pg_am", 2601, false, true, false, []sysIndexKey{{2, "amname", 19, 10028, 950, 2275}}},
	{2652, "pg_am_oid_index", "pg_am", 2601, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2653, "pg_amop_fam_strat_index", "pg_amop", 2602, false, true, false, []sysIndexKey{{2, "amopfamily", 26, 1981, 0, 26}, {3, "amoplefttype", 26, 1981, 0, 26}, {4, "amoprighttype", 26, 1981, 0, 26}, {5, "amopstrategy", 21, 1979, 0, 21}}},
	{2654, "pg_amop_opr_fam_index", "pg_amop", 2602, false, true, false, []sysIndexKey{{7, "amopopr", 26, 1981, 0, 26}, {6, "amoppurpose", 18, 10007, 0, 18}, {2, "amopfamily", 26, 1981, 0, 26}}},
	{2756, "pg_amop_oid_index", "pg_amop", 2602, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2655, "pg_amproc_fam_proc_index", "pg_amproc", 2603, false, true, false, []sysIndexKey{{2, "amprocfamily", 26, 1981, 0, 26}, {3, "amproclefttype", 26, 1981, 0, 26}, {4, "amprocrighttype", 26, 1981, 0, 26}, {5, "amprocnum", 21, 1979, 0, 21}}},
	{2757, "pg_amproc_oid_index", "pg_amproc", 2603, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2656, "pg_attrdef_adrelid_adnum_index", "pg_attrdef", 2604, false, true, false, []sysIndexKey{{2, "adrelid", 26, 1981, 0, 26}, {3, "adnum", 21, 1979, 0, 21}}},
	{2657, "pg_attrdef_oid_index", "pg_attrdef", 2604, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2658, "pg_attribute_relid_attnam_index", "pg_attribute", 1249, false, true, false, []sysIndexKey{{1, "attrelid", 26, 1981, 0, 26}, {2, "attname", 19, 10028, 950, 2275}}},
	{2659, "pg_attribute_relid_attnum_index", "pg_attribute", 1249, false, true, true, []sysIndexKey{{1, "attrelid", 26, 1981, 0, 26}, {5, "attnum", 21, 1979, 0, 21}}},
	{6303, "pg_auth_members_oid_index", "pg_auth_members", 1261, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2694, "pg_auth_members_role_member_index", "pg_auth_members", 1261, true, true, false, []sysIndexKey{{2, "roleid", 26, 1981, 0, 26}, {3, "member", 26, 1981, 0, 26}, {4, "grantor", 26, 1981, 0, 26}}},
	{2695, "pg_auth_members_member_role_index", "pg_auth_members", 1261, true, true, false, []sysIndexKey{{3, "member", 26, 1981, 0, 26}, {2, "roleid", 26, 1981, 0, 26}, {4, "grantor", 26, 1981, 0, 26}}},
	{6302, "pg_auth_members_grantor_index", "pg_auth_members", 1261, true, false, false, []sysIndexKey{{4, "grantor", 26, 1981, 0, 26}}},
	{2676, "pg_authid_rolname_index", "pg_authid", 1260, true, true, false, []sysIndexKey{{2, "rolname", 19, 10028, 950, 2275}}},
	{2677, "pg_authid_oid_index", "pg_authid", 1260, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2660, "pg_cast_oid_index", "pg_cast", 2605, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2661, "pg_cast_source_target_index", "pg_cast", 2605, false, true, false, []sysIndexKey{{2, "castsource", 26, 1981, 0, 26}, {3, "casttarget", 26, 1981, 0, 26}}},
	{2662, "pg_class_oid_index", "pg_class", 1259, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2663, "pg_class_relname_nsp_index", "pg_class", 1259, false, true, false, []sysIndexKey{{2, "relname", 19, 10028, 950, 2275}, {3, "relnamespace", 26, 1981, 0, 26}}},
	{3455, "pg_class_tblspc_relfilenode_index", "pg_class", 1259, false, false, false, []sysIndexKey{{9, "reltablespace", 26, 1981, 0, 26}, {8, "relfilenode", 26, 1981, 0, 26}}},
	{3164, "pg_collation_name_enc_nsp_index", "pg_collation", 3456, false, true, false, []sysIndexKey{{2, "collname", 19, 10028, 950, 2275}, {7, "collencoding", 23, 1978, 0, 23}, {3, "collnamespace", 26, 1981, 0, 26}}},
	{3085, "pg_collation_oid_index", "pg_collation", 3456, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2664, "pg_constraint_conname_nsp_index", "pg_constraint", 2606, false, false, false, []sysIndexKey{{2, "conname", 19, 10028, 950, 2275}, {3, "connamespace", 26, 1981, 0, 26}}},
	{2665, "pg_constraint_conrelid_contypid_conname_index", "pg_constraint", 2606, false, true, false, []sysIndexKey{{9, "conrelid", 26, 1981, 0, 26}, {10, "contypid", 26, 1981, 0, 26}, {2, "conname", 19, 10028, 950, 2275}}},
	{2666, "pg_constraint_contypid_index", "pg_constraint", 2606, false, false, false, []sysIndexKey{{10, "contypid", 26, 1981, 0, 26}}},
	{2667, "pg_constraint_oid_index", "pg_constraint", 2606, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2579, "pg_constraint_conparentid_index", "pg_constraint", 2606, false, false, false, []sysIndexKey{{12, "conparentid", 26, 1981, 0, 26}}},
	{2668, "pg_conversion_default_index", "pg_conversion", 2607, false, true, false, []sysIndexKey{{3, "connamespace", 26, 1981, 0, 26}, {5, "conforencoding", 23, 1978, 0, 23}, {6, "contoencoding", 23, 1978, 0, 23}, {1, "oid", 26, 1981, 0, 26}}},
	{2669, "pg_conversion_name_nsp_index", "pg_conversion", 2607, false, true, false, []sysIndexKey{{2, "conname", 19, 10028, 950, 2275}, {3, "connamespace", 26, 1981, 0, 26}}},
	{2670, "pg_conversion_oid_index", "pg_conversion", 2607, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2671, "pg_database_datname_index", "pg_database", 1262, true, true, false, []sysIndexKey{{2, "datname", 19, 10028, 950, 2275}}},
	{2672, "pg_database_oid_index", "pg_database", 1262, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2965, "pg_db_role_setting_databaseid_rol_index", "pg_db_role_setting", 2964, true, true, true, []sysIndexKey{{1, "setdatabase", 26, 1981, 0, 26}, {2, "setrole", 26, 1981, 0, 26}}},
	{827, "pg_default_acl_role_nsp_obj_index", "pg_default_acl", 826, false, true, false, []sysIndexKey{{2, "defaclrole", 26, 1981, 0, 26}, {3, "defaclnamespace", 26, 1981, 0, 26}, {4, "defaclobjtype", 18, 10007, 0, 18}}},
	{828, "pg_default_acl_oid_index", "pg_default_acl", 826, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2673, "pg_depend_depender_index", "pg_depend", 2608, false, false, false, []sysIndexKey{{1, "classid", 26, 1981, 0, 26}, {2, "objid", 26, 1981, 0, 26}, {3, "objsubid", 23, 1978, 0, 23}}},
	{2674, "pg_depend_reference_index", "pg_depend", 2608, false, false, false, []sysIndexKey{{4, "refclassid", 26, 1981, 0, 26}, {5, "refobjid", 26, 1981, 0, 26}, {6, "refobjsubid", 23, 1978, 0, 23}}},
	{2675, "pg_description_o_c_o_index", "pg_description", 2609, false, true, true, []sysIndexKey{{1, "objoid", 26, 1981, 0, 26}, {2, "classoid", 26, 1981, 0, 26}, {3, "objsubid", 23, 1978, 0, 23}}},
	{3502, "pg_enum_oid_index", "pg_enum", 3501, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3503, "pg_enum_typid_label_index", "pg_enum", 3501, false, true, false, []sysIndexKey{{2, "enumtypid", 26, 1981, 0, 26}, {4, "enumlabel", 19, 10028, 950, 2275}}},
	{3534, "pg_enum_typid_sortorder_index", "pg_enum", 3501, false, true, false, []sysIndexKey{{2, "enumtypid", 26, 1981, 0, 26}, {3, "enumsortorder", 700, 10012, 0, 700}}},
	{3467, "pg_event_trigger_evtname_index", "pg_event_trigger", 3466, false, true, false, []sysIndexKey{{2, "evtname", 19, 10028, 950, 2275}}},
	{3468, "pg_event_trigger_oid_index", "pg_event_trigger", 3466, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3080, "pg_extension_oid_index", "pg_extension", 3079, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3081, "pg_extension_name_index", "pg_extension", 3079, false, true, false, []sysIndexKey{{2, "extname", 19, 10028, 950, 2275}}},
	{112, "pg_foreign_data_wrapper_oid_index", "pg_foreign_data_wrapper", 2328, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{548, "pg_foreign_data_wrapper_name_index", "pg_foreign_data_wrapper", 2328, false, true, false, []sysIndexKey{{2, "fdwname", 19, 10028, 950, 2275}}},
	{113, "pg_foreign_server_oid_index", "pg_foreign_server", 1417, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{549, "pg_foreign_server_name_index", "pg_foreign_server", 1417, false, true, false, []sysIndexKey{{2, "srvname", 19, 10028, 950, 2275}}},
	{3119, "pg_foreign_table_relid_index", "pg_foreign_table", 3118, false, true, true, []sysIndexKey{{1, "ftrelid", 26, 1981, 0, 26}}},
	{2678, "pg_index_indrelid_index", "pg_index", 2610, false, false, false, []sysIndexKey{{2, "indrelid", 26, 1981, 0, 26}}},
	{2679, "pg_index_indexrelid_index", "pg_index", 2610, false, true, true, []sysIndexKey{{1, "indexrelid", 26, 1981, 0, 26}}},
	{2680, "pg_inherits_relid_seqno_index", "pg_inherits", 2611, false, true, true, []sysIndexKey{{1, "inhrelid", 26, 1981, 0, 26}, {3, "inhseqno", 23, 1978, 0, 23}}},
	{2187, "pg_inherits_parent_index", "pg_inherits", 2611, false, false, false, []sysIndexKey{{2, "inhparent", 26, 1981, 0, 26}}},
	{3395, "pg_init_privs_o_c_o_index", "pg_init_privs", 3394, false, true, true, []sysIndexKey{{1, "objoid", 26, 1981, 0, 26}, {2, "classoid", 26, 1981, 0, 26}, {3, "objsubid", 23, 1978, 0, 23}}},
	{2681, "pg_language_name_index", "pg_language", 2612, false, true, false, []sysIndexKey{{2, "lanname", 19, 10028, 950, 2275}}},
	{2682, "pg_language_oid_index", "pg_language", 2612, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2683, "pg_largeobject_loid_pn_index", "pg_largeobject", 2613, false, true, true, []sysIndexKey{{1, "loid", 26, 1981, 0, 26}, {2, "pageno", 23, 1978, 0, 23}}},
	{2996, "pg_largeobject_metadata_oid_index", "pg_largeobject_metadata", 2995, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2684, "pg_namespace_nspname_index", "pg_namespace", 2615, false, true, false, []sysIndexKey{{2, "nspname", 19, 10028, 950, 2275}}},
	{2685, "pg_namespace_oid_index", "pg_namespace", 2615, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2686, "pg_opclass_am_name_nsp_index", "pg_opclass", 2616, false, true, false, []sysIndexKey{{2, "opcmethod", 26, 1981, 0, 26}, {3, "opcname", 19, 10028, 950, 2275}, {4, "opcnamespace", 26, 1981, 0, 26}}},
	{2687, "pg_opclass_oid_index", "pg_opclass", 2616, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2688, "pg_operator_oid_index", "pg_operator", 2617, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2689, "pg_operator_oprname_l_r_n_index", "pg_operator", 2617, false, true, false, []sysIndexKey{{2, "oprname", 19, 10028, 950, 2275}, {8, "oprleft", 26, 1981, 0, 26}, {9, "oprright", 26, 1981, 0, 26}, {3, "oprnamespace", 26, 1981, 0, 26}}},
	{2754, "pg_opfamily_am_name_nsp_index", "pg_opfamily", 2753, false, true, false, []sysIndexKey{{2, "opfmethod", 26, 1981, 0, 26}, {3, "opfname", 19, 10028, 950, 2275}, {4, "opfnamespace", 26, 1981, 0, 26}}},
	{2755, "pg_opfamily_oid_index", "pg_opfamily", 2753, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{6246, "pg_parameter_acl_parname_index", "pg_parameter_acl", 6243, true, true, false, []sysIndexKey{{2, "parname", 25, 3126, 950, 25}}},
	{6247, "pg_parameter_acl_oid_index", "pg_parameter_acl", 6243, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3351, "pg_partitioned_table_partrelid_index", "pg_partitioned_table", 3350, false, true, true, []sysIndexKey{{1, "partrelid", 26, 1981, 0, 26}}},
	{3257, "pg_policy_oid_index", "pg_policy", 3256, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3258, "pg_policy_polrelid_polname_index", "pg_policy", 3256, false, true, false, []sysIndexKey{{3, "polrelid", 26, 1981, 0, 26}, {2, "polname", 19, 10028, 950, 2275}}},
	{2690, "pg_proc_oid_index", "pg_proc", 1255, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2691, "pg_proc_proname_args_nsp_index", "pg_proc", 1255, false, true, false, []sysIndexKey{{2, "proname", 19, 10028, 950, 2275}, {20, "proargtypes", 30, 10032, 0, 30}, {3, "pronamespace", 26, 1981, 0, 26}}},
	{6110, "pg_publication_oid_index", "pg_publication", 6104, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{6111, "pg_publication_pubname_index", "pg_publication", 6104, false, true, false, []sysIndexKey{{2, "pubname", 19, 10028, 950, 2275}}},
	{6238, "pg_publication_namespace_oid_index", "pg_publication_namespace", 6237, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{6239, "pg_publication_namespace_pnnspid_pnpubid_index", "pg_publication_namespace", 6237, false, true, false, []sysIndexKey{{3, "pnnspid", 26, 1981, 0, 26}, {2, "pnpubid", 26, 1981, 0, 26}}},
	{6112, "pg_publication_rel_oid_index", "pg_publication_rel", 6106, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{6113, "pg_publication_rel_prrelid_prpubid_index", "pg_publication_rel", 6106, false, true, false, []sysIndexKey{{3, "prrelid", 26, 1981, 0, 26}, {2, "prpubid", 26, 1981, 0, 26}}},
	{6116, "pg_publication_rel_prpubid_index", "pg_publication_rel", 6106, false, false, false, []sysIndexKey{{2, "prpubid", 26, 1981, 0, 26}}},
	{3542, "pg_range_rngtypid_index", "pg_range", 3541, false, true, true, []sysIndexKey{{1, "rngtypid", 26, 1981, 0, 26}}},
	{2228, "pg_range_rngmultitypid_index", "pg_range", 3541, false, true, false, []sysIndexKey{{3, "rngmultitypid", 26, 1981, 0, 26}}},
	{6001, "pg_replication_origin_roiident_index", "pg_replication_origin", 6000, true, true, true, []sysIndexKey{{1, "roident", 26, 1981, 0, 26}}},
	{6002, "pg_replication_origin_roname_index", "pg_replication_origin", 6000, true, true, false, []sysIndexKey{{2, "roname", 25, 3126, 950, 25}}},
	{2692, "pg_rewrite_oid_index", "pg_rewrite", 2618, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2693, "pg_rewrite_rel_rulename_index", "pg_rewrite", 2618, false, true, false, []sysIndexKey{{3, "ev_class", 26, 1981, 0, 26}, {2, "rulename", 19, 10028, 950, 2275}}},
	{3597, "pg_seclabel_object_index", "pg_seclabel", 3596, false, true, true, []sysIndexKey{{1, "objoid", 26, 1981, 0, 26}, {2, "classoid", 26, 1981, 0, 26}, {3, "objsubid", 23, 1978, 0, 23}, {4, "provider", 25, 3126, 950, 25}}},
	{5002, "pg_sequence_seqrelid_index", "pg_sequence", 2224, false, true, true, []sysIndexKey{{1, "seqrelid", 26, 1981, 0, 26}}},
	{1232, "pg_shdepend_depender_index", "pg_shdepend", 1214, true, false, false, []sysIndexKey{{1, "dbid", 26, 1981, 0, 26}, {2, "classid", 26, 1981, 0, 26}, {3, "objid", 26, 1981, 0, 26}, {4, "objsubid", 23, 1978, 0, 23}}},
	{1233, "pg_shdepend_reference_index", "pg_shdepend", 1214, true, false, false, []sysIndexKey{{5, "refclassid", 26, 1981, 0, 26}, {6, "refobjid", 26, 1981, 0, 26}}},
	{2397, "pg_shdescription_o_c_index", "pg_shdescription", 2396, true, true, true, []sysIndexKey{{1, "objoid", 26, 1981, 0, 26}, {2, "classoid", 26, 1981, 0, 26}}},
	{3593, "pg_shseclabel_object_index", "pg_shseclabel", 3592, true, true, true, []sysIndexKey{{1, "objoid", 26, 1981, 0, 26}, {2, "classoid", 26, 1981, 0, 26}, {3, "provider", 25, 3126, 950, 25}}},
	{3380, "pg_statistic_ext_oid_index", "pg_statistic_ext", 3381, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3997, "pg_statistic_ext_name_index", "pg_statistic_ext", 3381, false, true, false, []sysIndexKey{{3, "stxname", 19, 10028, 950, 2275}, {4, "stxnamespace", 26, 1981, 0, 26}}},
	{3379, "pg_statistic_ext_relid_index", "pg_statistic_ext", 3381, false, false, false, []sysIndexKey{{2, "stxrelid", 26, 1981, 0, 26}}},
	{3433, "pg_statistic_ext_data_stxoid_inh_index", "pg_statistic_ext_data", 3429, false, true, true, []sysIndexKey{{1, "stxoid", 26, 1981, 0, 26}, {2, "stxdinherit", 16, 10003, 0, 16}}},
	{6114, "pg_subscription_oid_index", "pg_subscription", 6100, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{6115, "pg_subscription_subname_index", "pg_subscription", 6100, true, true, false, []sysIndexKey{{2, "subdbid", 26, 1981, 0, 26}, {4, "subname", 19, 10028, 950, 2275}}},
	{6117, "pg_subscription_rel_srrelid_srsubid_index", "pg_subscription_rel", 6102, false, true, true, []sysIndexKey{{2, "srrelid", 26, 1981, 0, 26}, {1, "srsubid", 26, 1981, 0, 26}}},
	{2697, "pg_tablespace_oid_index", "pg_tablespace", 1213, true, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2698, "pg_tablespace_spcname_index", "pg_tablespace", 1213, true, true, false, []sysIndexKey{{2, "spcname", 19, 10028, 950, 2275}}},
	{3574, "pg_transform_oid_index", "pg_transform", 3576, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3575, "pg_transform_type_lang_index", "pg_transform", 3576, false, true, false, []sysIndexKey{{2, "trftype", 26, 1981, 0, 26}, {3, "trflang", 26, 1981, 0, 26}}},
	{2699, "pg_trigger_tgconstraint_index", "pg_trigger", 2620, false, false, false, []sysIndexKey{{11, "tgconstraint", 26, 1981, 0, 26}}},
	{2701, "pg_trigger_tgrelid_tgname_index", "pg_trigger", 2620, false, true, false, []sysIndexKey{{2, "tgrelid", 26, 1981, 0, 26}, {4, "tgname", 19, 10028, 950, 2275}}},
	{2702, "pg_trigger_oid_index", "pg_trigger", 2620, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3608, "pg_ts_config_cfgname_index", "pg_ts_config", 3602, false, true, false, []sysIndexKey{{2, "cfgname", 19, 10028, 950, 2275}, {3, "cfgnamespace", 26, 1981, 0, 26}}},
	{3712, "pg_ts_config_oid_index", "pg_ts_config", 3602, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3609, "pg_ts_config_map_index", "pg_ts_config_map", 3603, false, true, true, []sysIndexKey{{1, "mapcfg", 26, 1981, 0, 26}, {2, "maptokentype", 23, 1978, 0, 23}, {3, "mapseqno", 23, 1978, 0, 23}}},
	{3604, "pg_ts_dict_dictname_index", "pg_ts_dict", 3600, false, true, false, []sysIndexKey{{2, "dictname", 19, 10028, 950, 2275}, {3, "dictnamespace", 26, 1981, 0, 26}}},
	{3605, "pg_ts_dict_oid_index", "pg_ts_dict", 3600, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3606, "pg_ts_parser_prsname_index", "pg_ts_parser", 3601, false, true, false, []sysIndexKey{{2, "prsname", 19, 10028, 950, 2275}, {3, "prsnamespace", 26, 1981, 0, 26}}},
	{3607, "pg_ts_parser_oid_index", "pg_ts_parser", 3601, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{3766, "pg_ts_template_tmplname_index", "pg_ts_template", 3764, false, true, false, []sysIndexKey{{2, "tmplname", 19, 10028, 950, 2275}, {3, "tmplnamespace", 26, 1981, 0, 26}}},
	{3767, "pg_ts_template_oid_index", "pg_ts_template", 3764, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2703, "pg_type_oid_index", "pg_type", 1247, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{2704, "pg_type_typname_nsp_index", "pg_type", 1247, false, true, false, []sysIndexKey{{2, "typname", 19, 10028, 950, 2275}, {3, "typnamespace", 26, 1981, 0, 26}}},
	{174, "pg_user_mapping_oid_index", "pg_user_mapping", 1418, false, true, true, []sysIndexKey{{1, "oid", 26, 1981, 0, 26}}},
	{175, "pg_user_mapping_user_server_index", "pg_user_mapping", 1418, false, true, false, []sysIndexKey{{2, "umuser", 26, 1981, 0, 26}, {3, "umserver", 26, 1981, 0, 26}}},
}
