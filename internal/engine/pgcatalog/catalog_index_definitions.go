package pgcatalog

import (
	"iter"
	"strings"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// CatalogIndexDefinition is a value copy of one immutable REL_18_6 system
// catalog index declaration. Stable attribute numbers and operator classes are
// resolved once against the registered source schema (Specs).
type CatalogIndexDefinition struct {
	ParentOID, IndexOID     ids.OID
	Name                    string
	Unique, Primary, Shared bool
	attributes              [4]int32
	classes                 [4]sqltype.IndexClass
	names                   [4]string
	count                   int
}

// KeyCount is the number of key columns.
func (d CatalogIndexDefinition) KeyCount() int { return d.count }

// Key returns the parent attribute number and operator class of key i.
func (d CatalogIndexDefinition) Key(i int) (int32, sqltype.IndexClass) {
	return d.attributes[i], d.classes[i]
}

// Identity returns the provenance attached to the index descriptor.
func (d CatalogIndexDefinition) Identity() *catalog.CatalogIndexIdentity {
	var classes [4]uint32
	for i := range d.count {
		classes[i] = d.classes[i].OID()
	}
	return catalog.NewCatalogIndexIdentity(d.ParentOID, d.IndexOID, d.Name, d.Shared, d.Unique, d.Primary, d.attributes, classes, d.count)
}

// CatalogIndexCount is the size of the fixed inventory, without resolving it.
func CatalogIndexCount() int { return len(catalogIndexDeclarations) }

// HasCatalogIndexes reports whether a catalog has declared indexes.
func HasCatalogIndexes(parent ids.OID) bool { return len(catalogIndexParents()[parent]) != 0 }

// CatalogIndexesOf returns a catalog's declared indexes, read-only.
func CatalogIndexesOf(parent ids.OID) []CatalogIndexDefinition { return catalogIndexParents()[parent] }

// CatalogIndexConstraintOID is the PostgreSQL 18.6 initdb pg_constraint OID of
// a unique declared index, or zero for a nonunique or unknown index.
func CatalogIndexConstraintOID(index ids.OID) ids.OID { return catalogIndexConstraints[index] }

var catalogIndexParents = sync.OnceValue(func() map[ids.OID][]CatalogIndexDefinition {
	parents := make(map[ids.OID][]CatalogIndexDefinition)
	for _, d := range catalogIndexDefinitions() {
		parents[d.ParentOID] = append(parents[d.ParentOID], d)
	}
	return parents
})

// CatalogIndexDefinitions iterates the declarations in inventory order.
func CatalogIndexDefinitions() iter.Seq[CatalogIndexDefinition] {
	return func(yield func(CatalogIndexDefinition) bool) {
		for _, d := range catalogIndexDefinitions() {
			if !yield(d) {
				return
			}
		}
	}
}

// CatalogIndexDefinitionFor returns the declaration of a fixed index OID.
func CatalogIndexDefinitionFor(index ids.OID) (CatalogIndexDefinition, bool) {
	for _, d := range catalogIndexDefinitions() {
		if d.IndexOID == index {
			return d, true
		}
	}
	return CatalogIndexDefinition{}, false
}

// catalogIndexConstraints maps a unique index to its PostgreSQL 18.6 initdb
// constraint OID. Like every pinned object it records no dependencies.
var catalogIndexConstraints = map[ids.OID]ids.OID{
	2650: 10167, 2651: 10148, 2652: 10150, 2653: 10151, 2654: 10152, 2756: 10154, 2655: 10155, 2757: 10157,
	2656: 10128, 2657: 10130, 2658: 10121, 2659: 10124, 6303: 10218, 2694: 10219, 2695: 10220, 2676: 10214,
	2677: 10216, 2660: 10192, 2661: 10193, 2662: 10126, 2663: 10127, 3164: 10276, 3085: 10278, 2665: 10131,
	2667: 10133, 2668: 10201, 2669: 10202, 2670: 10204, 2671: 10205, 2672: 10207, 2965: 10210, 827: 10260,
	828: 10262, 2675: 10190, 3502: 10195, 3503: 10196, 3534: 10197, 3467: 10184, 3468: 10186, 3080: 10241,
	3081: 10242, 112: 10244, 548: 10245, 113: 10247, 549: 10248, 3119: 10253, 2679: 10138, 2680: 10136,
	3395: 10266, 2681: 10158, 2682: 10160, 2683: 10165, 2996: 10162, 2684: 10198, 2685: 10200, 2686: 10145,
	2687: 10147, 2688: 10140, 2689: 10141, 2754: 10142, 2755: 10144, 6246: 10279, 6247: 10281, 3351: 10283,
	3257: 10255, 3258: 10256, 2690: 10116, 2691: 10117, 6110: 10293, 6111: 10294, 6238: 10296, 6239: 10297,
	6112: 10299, 6113: 10300, 3542: 10285, 2228: 10286, 6001: 10258, 6002: 10259, 2692: 10179, 2693: 10180,
	3597: 10271, 5002: 10291, 2397: 10223, 3593: 10275, 2696: 10171, 3380: 10173, 3997: 10174, 3433: 10177, 6114: 10302,
	6115: 10303, 6117: 10306, 2697: 10212, 2698: 10213, 3574: 10288, 3575: 10289, 2701: 10181, 2702: 10183,
	3608: 10224, 3712: 10226, 3609: 10230, 3604: 10231, 3605: 10233, 3606: 10234, 3607: 10236, 3766: 10237,
	3767: 10239, 2703: 10119, 2704: 10120, 174: 10250, 175: 10251,
}

var catalogIndexDeclarations = [...]struct {
	parent, index           ids.OID
	name                    string
	unique, primary, shared bool
	keys                    string
}{
	{2600, 2650, "pg_aggregate_fnoid_index", true, true, false, "aggfnoid oid_ops"},
	{2601, 2651, "pg_am_name_index", true, false, false, "amname name_ops"},
	{2601, 2652, "pg_am_oid_index", true, true, false, "oid oid_ops"},
	{2602, 2653, "pg_amop_fam_strat_index", true, false, false, "amopfamily oid_ops,amoplefttype oid_ops,amoprighttype oid_ops,amopstrategy int2_ops"},
	{2602, 2654, "pg_amop_opr_fam_index", true, false, false, "amopopr oid_ops,amoppurpose char_ops,amopfamily oid_ops"},
	{2602, 2756, "pg_amop_oid_index", true, true, false, "oid oid_ops"},
	{2603, 2655, "pg_amproc_fam_proc_index", true, false, false, "amprocfamily oid_ops,amproclefttype oid_ops,amprocrighttype oid_ops,amprocnum int2_ops"},
	{2603, 2757, "pg_amproc_oid_index", true, true, false, "oid oid_ops"},
	{2604, 2656, "pg_attrdef_adrelid_adnum_index", true, false, false, "adrelid oid_ops,adnum int2_ops"},
	{2604, 2657, "pg_attrdef_oid_index", true, true, false, "oid oid_ops"},
	{1249, 2658, "pg_attribute_relid_attnam_index", true, false, false, "attrelid oid_ops,attname name_ops"},
	{1249, 2659, "pg_attribute_relid_attnum_index", true, true, false, "attrelid oid_ops,attnum int2_ops"},
	{1261, 6303, "pg_auth_members_oid_index", true, true, true, "oid oid_ops"},
	{1261, 2694, "pg_auth_members_role_member_index", true, false, true, "roleid oid_ops,member oid_ops,grantor oid_ops"},
	{1261, 2695, "pg_auth_members_member_role_index", true, false, true, "member oid_ops,roleid oid_ops,grantor oid_ops"},
	{1261, 6302, "pg_auth_members_grantor_index", false, false, true, "grantor oid_ops"},
	{1260, 2676, "pg_authid_rolname_index", true, false, true, "rolname name_ops"},
	{1260, 2677, "pg_authid_oid_index", true, true, true, "oid oid_ops"},
	{2605, 2660, "pg_cast_oid_index", true, true, false, "oid oid_ops"},
	{2605, 2661, "pg_cast_source_target_index", true, false, false, "castsource oid_ops,casttarget oid_ops"},
	{1259, 2662, "pg_class_oid_index", true, true, false, "oid oid_ops"},
	{1259, 2663, "pg_class_relname_nsp_index", true, false, false, "relname name_ops,relnamespace oid_ops"},
	{1259, 3455, "pg_class_tblspc_relfilenode_index", false, false, false, "reltablespace oid_ops,relfilenode oid_ops"},
	{3456, 3164, "pg_collation_name_enc_nsp_index", true, false, false, "collname name_ops,collencoding int4_ops,collnamespace oid_ops"},
	{3456, 3085, "pg_collation_oid_index", true, true, false, "oid oid_ops"},
	{2606, 2664, "pg_constraint_conname_nsp_index", false, false, false, "conname name_ops,connamespace oid_ops"},
	{2606, 2665, "pg_constraint_conrelid_contypid_conname_index", true, false, false, "conrelid oid_ops,contypid oid_ops,conname name_ops"},
	{2606, 2666, "pg_constraint_contypid_index", false, false, false, "contypid oid_ops"},
	{2606, 2667, "pg_constraint_oid_index", true, true, false, "oid oid_ops"},
	{2606, 2579, "pg_constraint_conparentid_index", false, false, false, "conparentid oid_ops"},
	{2607, 2668, "pg_conversion_default_index", true, false, false, "connamespace oid_ops,conforencoding int4_ops,contoencoding int4_ops,oid oid_ops"},
	{2607, 2669, "pg_conversion_name_nsp_index", true, false, false, "conname name_ops,connamespace oid_ops"},
	{2607, 2670, "pg_conversion_oid_index", true, true, false, "oid oid_ops"},
	{1262, 2671, "pg_database_datname_index", true, false, true, "datname name_ops"},
	{1262, 2672, "pg_database_oid_index", true, true, true, "oid oid_ops"},
	{2964, 2965, "pg_db_role_setting_databaseid_rol_index", true, true, true, "setdatabase oid_ops,setrole oid_ops"},
	{826, 827, "pg_default_acl_role_nsp_obj_index", true, false, false, "defaclrole oid_ops,defaclnamespace oid_ops,defaclobjtype char_ops"},
	{826, 828, "pg_default_acl_oid_index", true, true, false, "oid oid_ops"},
	{2608, 2673, "pg_depend_depender_index", false, false, false, "classid oid_ops,objid oid_ops,objsubid int4_ops"},
	{2608, 2674, "pg_depend_reference_index", false, false, false, "refclassid oid_ops,refobjid oid_ops,refobjsubid int4_ops"},
	{2609, 2675, "pg_description_o_c_o_index", true, true, false, "objoid oid_ops,classoid oid_ops,objsubid int4_ops"},
	{3501, 3502, "pg_enum_oid_index", true, true, false, "oid oid_ops"},
	{3501, 3503, "pg_enum_typid_label_index", true, false, false, "enumtypid oid_ops,enumlabel name_ops"},
	{3501, 3534, "pg_enum_typid_sortorder_index", true, false, false, "enumtypid oid_ops,enumsortorder float4_ops"},
	{3466, 3467, "pg_event_trigger_evtname_index", true, false, false, "evtname name_ops"},
	{3466, 3468, "pg_event_trigger_oid_index", true, true, false, "oid oid_ops"},
	{3079, 3080, "pg_extension_oid_index", true, true, false, "oid oid_ops"},
	{3079, 3081, "pg_extension_name_index", true, false, false, "extname name_ops"},
	{2328, 112, "pg_foreign_data_wrapper_oid_index", true, true, false, "oid oid_ops"},
	{2328, 548, "pg_foreign_data_wrapper_name_index", true, false, false, "fdwname name_ops"},
	{1417, 113, "pg_foreign_server_oid_index", true, true, false, "oid oid_ops"},
	{1417, 549, "pg_foreign_server_name_index", true, false, false, "srvname name_ops"},
	{3118, 3119, "pg_foreign_table_relid_index", true, true, false, "ftrelid oid_ops"},
	{2610, 2678, "pg_index_indrelid_index", false, false, false, "indrelid oid_ops"},
	{2610, 2679, "pg_index_indexrelid_index", true, true, false, "indexrelid oid_ops"},
	{2611, 2680, "pg_inherits_relid_seqno_index", true, true, false, "inhrelid oid_ops,inhseqno int4_ops"},
	{2611, 2187, "pg_inherits_parent_index", false, false, false, "inhparent oid_ops"},
	{3394, 3395, "pg_init_privs_o_c_o_index", true, true, false, "objoid oid_ops,classoid oid_ops,objsubid int4_ops"},
	{2612, 2681, "pg_language_name_index", true, false, false, "lanname name_ops"},
	{2612, 2682, "pg_language_oid_index", true, true, false, "oid oid_ops"},
	{2613, 2683, "pg_largeobject_loid_pn_index", true, true, false, "loid oid_ops,pageno int4_ops"},
	{2995, 2996, "pg_largeobject_metadata_oid_index", true, true, false, "oid oid_ops"},
	{2615, 2684, "pg_namespace_nspname_index", true, false, false, "nspname name_ops"},
	{2615, 2685, "pg_namespace_oid_index", true, true, false, "oid oid_ops"},
	{2616, 2686, "pg_opclass_am_name_nsp_index", true, false, false, "opcmethod oid_ops,opcname name_ops,opcnamespace oid_ops"},
	{2616, 2687, "pg_opclass_oid_index", true, true, false, "oid oid_ops"},
	{2617, 2688, "pg_operator_oid_index", true, true, false, "oid oid_ops"},
	{2617, 2689, "pg_operator_oprname_l_r_n_index", true, false, false, "oprname name_ops,oprleft oid_ops,oprright oid_ops,oprnamespace oid_ops"},
	{2753, 2754, "pg_opfamily_am_name_nsp_index", true, false, false, "opfmethod oid_ops,opfname name_ops,opfnamespace oid_ops"},
	{2753, 2755, "pg_opfamily_oid_index", true, true, false, "oid oid_ops"},
	{6243, 6246, "pg_parameter_acl_parname_index", true, false, true, "parname text_ops"},
	{6243, 6247, "pg_parameter_acl_oid_index", true, true, true, "oid oid_ops"},
	{3350, 3351, "pg_partitioned_table_partrelid_index", true, true, false, "partrelid oid_ops"},
	{3256, 3257, "pg_policy_oid_index", true, true, false, "oid oid_ops"},
	{3256, 3258, "pg_policy_polrelid_polname_index", true, false, false, "polrelid oid_ops,polname name_ops"},
	{1255, 2690, "pg_proc_oid_index", true, true, false, "oid oid_ops"},
	{1255, 2691, "pg_proc_proname_args_nsp_index", true, false, false, "proname name_ops,proargtypes oidvector_ops,pronamespace oid_ops"},
	{6104, 6110, "pg_publication_oid_index", true, true, false, "oid oid_ops"},
	{6104, 6111, "pg_publication_pubname_index", true, false, false, "pubname name_ops"},
	{6237, 6238, "pg_publication_namespace_oid_index", true, true, false, "oid oid_ops"},
	{6237, 6239, "pg_publication_namespace_pnnspid_pnpubid_index", true, false, false, "pnnspid oid_ops,pnpubid oid_ops"},
	{6106, 6112, "pg_publication_rel_oid_index", true, true, false, "oid oid_ops"},
	{6106, 6113, "pg_publication_rel_prrelid_prpubid_index", true, false, false, "prrelid oid_ops,prpubid oid_ops"},
	{6106, 6116, "pg_publication_rel_prpubid_index", false, false, false, "prpubid oid_ops"},
	{3541, 3542, "pg_range_rngtypid_index", true, true, false, "rngtypid oid_ops"},
	{3541, 2228, "pg_range_rngmultitypid_index", true, false, false, "rngmultitypid oid_ops"},
	{6000, 6001, "pg_replication_origin_roiident_index", true, true, true, "roident oid_ops"},
	{6000, 6002, "pg_replication_origin_roname_index", true, false, true, "roname text_ops"},
	{2618, 2692, "pg_rewrite_oid_index", true, true, false, "oid oid_ops"},
	{2618, 2693, "pg_rewrite_rel_rulename_index", true, false, false, "ev_class oid_ops,rulename name_ops"},
	{3596, 3597, "pg_seclabel_object_index", true, true, false, "objoid oid_ops,classoid oid_ops,objsubid int4_ops,provider text_ops"},
	{2224, 5002, "pg_sequence_seqrelid_index", true, true, false, "seqrelid oid_ops"},
	{1214, 1232, "pg_shdepend_depender_index", false, false, true, "dbid oid_ops,classid oid_ops,objid oid_ops,objsubid int4_ops"},
	{1214, 1233, "pg_shdepend_reference_index", false, false, true, "refclassid oid_ops,refobjid oid_ops"},
	{2396, 2397, "pg_shdescription_o_c_index", true, true, true, "objoid oid_ops,classoid oid_ops"},
	{3592, 3593, "pg_shseclabel_object_index", true, true, true, "objoid oid_ops,classoid oid_ops,provider text_ops"},
	{2619, 2696, "pg_statistic_relid_att_inh_index", true, true, false, "starelid oid_ops,staattnum int2_ops,stainherit bool_ops"},
	{3381, 3380, "pg_statistic_ext_oid_index", true, true, false, "oid oid_ops"},
	{3381, 3997, "pg_statistic_ext_name_index", true, false, false, "stxname name_ops,stxnamespace oid_ops"},
	{3381, 3379, "pg_statistic_ext_relid_index", false, false, false, "stxrelid oid_ops"},
	{3429, 3433, "pg_statistic_ext_data_stxoid_inh_index", true, true, false, "stxoid oid_ops,stxdinherit bool_ops"},
	{6100, 6114, "pg_subscription_oid_index", true, true, true, "oid oid_ops"},
	{6100, 6115, "pg_subscription_subname_index", true, false, true, "subdbid oid_ops,subname name_ops"},
	{6102, 6117, "pg_subscription_rel_srrelid_srsubid_index", true, true, false, "srrelid oid_ops,srsubid oid_ops"},
	{1213, 2697, "pg_tablespace_oid_index", true, true, true, "oid oid_ops"},
	{1213, 2698, "pg_tablespace_spcname_index", true, false, true, "spcname name_ops"},
	{3576, 3574, "pg_transform_oid_index", true, true, false, "oid oid_ops"},
	{3576, 3575, "pg_transform_type_lang_index", true, false, false, "trftype oid_ops,trflang oid_ops"},
	{2620, 2699, "pg_trigger_tgconstraint_index", false, false, false, "tgconstraint oid_ops"},
	{2620, 2701, "pg_trigger_tgrelid_tgname_index", true, false, false, "tgrelid oid_ops,tgname name_ops"},
	{2620, 2702, "pg_trigger_oid_index", true, true, false, "oid oid_ops"},
	{3602, 3608, "pg_ts_config_cfgname_index", true, false, false, "cfgname name_ops,cfgnamespace oid_ops"},
	{3602, 3712, "pg_ts_config_oid_index", true, true, false, "oid oid_ops"},
	{3603, 3609, "pg_ts_config_map_index", true, true, false, "mapcfg oid_ops,maptokentype int4_ops,mapseqno int4_ops"},
	{3600, 3604, "pg_ts_dict_dictname_index", true, false, false, "dictname name_ops,dictnamespace oid_ops"},
	{3600, 3605, "pg_ts_dict_oid_index", true, true, false, "oid oid_ops"},
	{3601, 3606, "pg_ts_parser_prsname_index", true, false, false, "prsname name_ops,prsnamespace oid_ops"},
	{3601, 3607, "pg_ts_parser_oid_index", true, true, false, "oid oid_ops"},
	{3764, 3766, "pg_ts_template_tmplname_index", true, false, false, "tmplname name_ops,tmplnamespace oid_ops"},
	{3764, 3767, "pg_ts_template_oid_index", true, true, false, "oid oid_ops"},
	{1247, 2703, "pg_type_oid_index", true, true, false, "oid oid_ops"},
	{1247, 2704, "pg_type_typname_nsp_index", true, false, false, "typname name_ops,typnamespace oid_ops"},
	{1418, 174, "pg_user_mapping_oid_index", true, true, false, "oid oid_ops"},
	{1418, 175, "pg_user_mapping_user_server_index", true, false, false, "umuser oid_ops,umserver oid_ops"},
}

var catalogIndexDefinitions = sync.OnceValue(func() []CatalogIndexDefinition {
	definitions := make([]CatalogIndexDefinition, 0, len(catalogIndexDeclarations))
	for _, raw := range catalogIndexDeclarations {
		var spec *Spec
		for i := range Specs {
			if Specs[i].OID == raw.parent {
				spec = &Specs[i]
				break
			}
		}
		if spec == nil || spec.Virtual {
			panic("stuntgres: catalog index source is not registered")
		}
		d := CatalogIndexDefinition{ParentOID: raw.parent, IndexOID: raw.index, Name: raw.name, Unique: raw.unique, Primary: raw.primary, Shared: raw.shared}
		for i, key := range strings.Split(raw.keys, ",") {
			fields := strings.Fields(key)
			found := false
			for j, column := range spec.Columns {
				if column.Name == fields[0] {
					d.attributes[i] = AttributeNumber(raw.parent, column.Name, int32(j+1))
					found = true
					break
				}
			}
			class, ok := sqltype.LookupIndexClass(fields[1])
			if !found || !ok || class.OID() == 0 {
				panic("stuntgres: invalid catalog index declaration")
			}
			d.classes[i], d.names[i] = class, fields[0]
			d.count++
		}
		definitions = append(definitions, d)
	}
	return definitions
})
