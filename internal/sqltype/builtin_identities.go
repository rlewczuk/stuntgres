package sqltype

import "strings"

// PostgreSQL 18.0 identities: fixed IDs come from REL_18_0 catalog sources;
// allocated IDs come from the pinned pristine initdb observation documented in
// docs/design/regtype-pg18-inventory.tsv. This is catalog initialization data,
// not value-codec admission or a runtime name registry.
type builtinIdentity struct {
	id                   ID
	name, namespace      string
	array, element, base ID
	typmod               int32
}

var builtinIdentities = [...]builtinIdentity{
	{13529, "__pg_foreign_data_wrappers", "information_schema", 0, 13530, 0, -1},
	{13541, "__pg_foreign_servers", "information_schema", 0, 13542, 0, -1},
	{13520, "__pg_foreign_table_columns", "information_schema", 0, 13521, 0, -1},
	{13553, "__pg_foreign_tables", "information_schema", 0, 13554, 0, -1},
	{13566, "__pg_user_mappings", "information_schema", 0, 13567, 0, -1},
	{13264, "_administrable_role_authorizations", "information_schema", 0, 13265, 0, -1},
	{13259, "_applicable_roles", "information_schema", 0, 13260, 0, -1},
	{13268, "_attributes", "information_schema", 0, 13269, 0, -1},
	{13242, "_cardinal_number", "information_schema", 0, 13243, 0, -1},
	{13245, "_character_data", "information_schema", 0, 13246, 0, -1},
	{13273, "_character_sets", "information_schema", 0, 13274, 0, -1},
	{13278, "_check_constraint_routine_usage", "information_schema", 0, 13279, 0, -1},
	{13283, "_check_constraints", "information_schema", 0, 13284, 0, -1},
	{13293, "_collation_character_set_applicability", "information_schema", 0, 13294, 0, -1},
	{13288, "_collations", "information_schema", 0, 13289, 0, -1},
	{13298, "_column_column_usage", "information_schema", 0, 13299, 0, -1},
	{13303, "_column_domain_usage", "information_schema", 0, 13304, 0, -1},
	{13525, "_column_options", "information_schema", 0, 13526, 0, -1},
	{13308, "_column_privileges", "information_schema", 0, 13309, 0, -1},
	{13313, "_column_udt_usage", "information_schema", 0, 13314, 0, -1},
	{13318, "_columns", "information_schema", 0, 13319, 0, -1},
	{13323, "_constraint_column_usage", "information_schema", 0, 13324, 0, -1},
	{13328, "_constraint_table_usage", "information_schema", 0, 13329, 0, -1},
	{13510, "_data_type_privileges", "information_schema", 0, 13511, 0, -1},
	{13333, "_domain_constraints", "information_schema", 0, 13334, 0, -1},
	{13338, "_domain_udt_usage", "information_schema", 0, 13339, 0, -1},
	{13342, "_domains", "information_schema", 0, 13343, 0, -1},
	{13515, "_element_types", "information_schema", 0, 13516, 0, -1},
	{13347, "_enabled_roles", "information_schema", 0, 13348, 0, -1},
	{13533, "_foreign_data_wrapper_options", "information_schema", 0, 13534, 0, -1},
	{13537, "_foreign_data_wrappers", "information_schema", 0, 13538, 0, -1},
	{13545, "_foreign_server_options", "information_schema", 0, 13546, 0, -1},
	{13549, "_foreign_servers", "information_schema", 0, 13550, 0, -1},
	{13558, "_foreign_table_options", "information_schema", 0, 13559, 0, -1},
	{13562, "_foreign_tables", "information_schema", 0, 13563, 0, -1},
	{13250, "_information_schema_catalog_name", "information_schema", 0, 13251, 0, -1},
	{13351, "_key_column_usage", "information_schema", 0, 13352, 0, -1},
	{13356, "_parameters", "information_schema", 0, 13357, 0, -1},
	{13530, "_pg_foreign_data_wrappers", "information_schema", 13529, 0, 0, -1},
	{13542, "_pg_foreign_servers", "information_schema", 13541, 0, 0, -1},
	{13521, "_pg_foreign_table_columns", "information_schema", 13520, 0, 0, -1},
	{13554, "_pg_foreign_tables", "information_schema", 13553, 0, 0, -1},
	{13567, "_pg_user_mappings", "information_schema", 13566, 0, 0, -1},
	{13361, "_referential_constraints", "information_schema", 0, 13362, 0, -1},
	{13366, "_role_column_grants", "information_schema", 0, 13367, 0, -1},
	{13380, "_role_routine_grants", "information_schema", 0, 13381, 0, -1},
	{13443, "_role_table_grants", "information_schema", 0, 13444, 0, -1},
	{13472, "_role_udt_grants", "information_schema", 0, 13473, 0, -1},
	{13481, "_role_usage_grants", "information_schema", 0, 13482, 0, -1},
	{13370, "_routine_column_usage", "information_schema", 0, 13371, 0, -1},
	{13375, "_routine_privileges", "information_schema", 0, 13376, 0, -1},
	{13384, "_routine_routine_usage", "information_schema", 0, 13385, 0, -1},
	{13389, "_routine_sequence_usage", "information_schema", 0, 13390, 0, -1},
	{13394, "_routine_table_usage", "information_schema", 0, 13395, 0, -1},
	{13399, "_routines", "information_schema", 0, 13400, 0, -1},
	{13404, "_schemata", "information_schema", 0, 13405, 0, -1},
	{13408, "_sequences", "information_schema", 0, 13409, 0, -1},
	{13413, "_sql_features", "information_schema", 0, 13414, 0, -1},
	{13247, "_sql_identifier", "information_schema", 0, 13248, 0, -1},
	{13418, "_sql_implementation_info", "information_schema", 0, 13419, 0, -1},
	{13423, "_sql_parts", "information_schema", 0, 13424, 0, -1},
	{13428, "_sql_sizing", "information_schema", 0, 13429, 0, -1},
	{13433, "_table_constraints", "information_schema", 0, 13434, 0, -1},
	{13438, "_table_privileges", "information_schema", 0, 13439, 0, -1},
	{13447, "_tables", "information_schema", 0, 13448, 0, -1},
	{13253, "_time_stamp", "information_schema", 0, 13254, 0, -1},
	{13452, "_transforms", "information_schema", 0, 13453, 0, -1},
	{13457, "_triggered_update_columns", "information_schema", 0, 13458, 0, -1},
	{13462, "_triggers", "information_schema", 0, 13463, 0, -1},
	{13467, "_udt_privileges", "information_schema", 0, 13468, 0, -1},
	{13476, "_usage_privileges", "information_schema", 0, 13477, 0, -1},
	{13485, "_user_defined_types", "information_schema", 0, 13486, 0, -1},
	{13571, "_user_mapping_options", "information_schema", 0, 13572, 0, -1},
	{13576, "_user_mappings", "information_schema", 0, 13577, 0, -1},
	{13490, "_view_column_usage", "information_schema", 0, 13491, 0, -1},
	{13495, "_view_routine_usage", "information_schema", 0, 13496, 0, -1},
	{13500, "_view_table_usage", "information_schema", 0, 13501, 0, -1},
	{13505, "_views", "information_schema", 0, 13506, 0, -1},
	{13255, "_yes_or_no", "information_schema", 0, 13256, 0, -1},
	{13265, "administrable_role_authorizations", "information_schema", 13264, 0, 0, -1},
	{13260, "applicable_roles", "information_schema", 13259, 0, 0, -1},
	{13269, "attributes", "information_schema", 13268, 0, 0, -1},
	{13243, "cardinal_number", "information_schema", 13242, 0, 23, -1},
	{13246, "character_data", "information_schema", 13245, 0, 1043, -1},
	{13274, "character_sets", "information_schema", 13273, 0, 0, -1},
	{13279, "check_constraint_routine_usage", "information_schema", 13278, 0, 0, -1},
	{13284, "check_constraints", "information_schema", 13283, 0, 0, -1},
	{13294, "collation_character_set_applicability", "information_schema", 13293, 0, 0, -1},
	{13289, "collations", "information_schema", 13288, 0, 0, -1},
	{13299, "column_column_usage", "information_schema", 13298, 0, 0, -1},
	{13304, "column_domain_usage", "information_schema", 13303, 0, 0, -1},
	{13526, "column_options", "information_schema", 13525, 0, 0, -1},
	{13309, "column_privileges", "information_schema", 13308, 0, 0, -1},
	{13314, "column_udt_usage", "information_schema", 13313, 0, 0, -1},
	{13319, "columns", "information_schema", 13318, 0, 0, -1},
	{13324, "constraint_column_usage", "information_schema", 13323, 0, 0, -1},
	{13329, "constraint_table_usage", "information_schema", 13328, 0, 0, -1},
	{13511, "data_type_privileges", "information_schema", 13510, 0, 0, -1},
	{13334, "domain_constraints", "information_schema", 13333, 0, 0, -1},
	{13339, "domain_udt_usage", "information_schema", 13338, 0, 0, -1},
	{13343, "domains", "information_schema", 13342, 0, 0, -1},
	{13516, "element_types", "information_schema", 13515, 0, 0, -1},
	{13348, "enabled_roles", "information_schema", 13347, 0, 0, -1},
	{13534, "foreign_data_wrapper_options", "information_schema", 13533, 0, 0, -1},
	{13538, "foreign_data_wrappers", "information_schema", 13537, 0, 0, -1},
	{13546, "foreign_server_options", "information_schema", 13545, 0, 0, -1},
	{13550, "foreign_servers", "information_schema", 13549, 0, 0, -1},
	{13559, "foreign_table_options", "information_schema", 13558, 0, 0, -1},
	{13563, "foreign_tables", "information_schema", 13562, 0, 0, -1},
	{13251, "information_schema_catalog_name", "information_schema", 13250, 0, 0, -1},
	{13352, "key_column_usage", "information_schema", 13351, 0, 0, -1},
	{13357, "parameters", "information_schema", 13356, 0, 0, -1},
	{13362, "referential_constraints", "information_schema", 13361, 0, 0, -1},
	{13367, "role_column_grants", "information_schema", 13366, 0, 0, -1},
	{13381, "role_routine_grants", "information_schema", 13380, 0, 0, -1},
	{13444, "role_table_grants", "information_schema", 13443, 0, 0, -1},
	{13473, "role_udt_grants", "information_schema", 13472, 0, 0, -1},
	{13482, "role_usage_grants", "information_schema", 13481, 0, 0, -1},
	{13371, "routine_column_usage", "information_schema", 13370, 0, 0, -1},
	{13376, "routine_privileges", "information_schema", 13375, 0, 0, -1},
	{13385, "routine_routine_usage", "information_schema", 13384, 0, 0, -1},
	{13390, "routine_sequence_usage", "information_schema", 13389, 0, 0, -1},
	{13395, "routine_table_usage", "information_schema", 13394, 0, 0, -1},
	{13400, "routines", "information_schema", 13399, 0, 0, -1},
	{13405, "schemata", "information_schema", 13404, 0, 0, -1},
	{13409, "sequences", "information_schema", 13408, 0, 0, -1},
	{13414, "sql_features", "information_schema", 13413, 0, 0, -1},
	{13248, "sql_identifier", "information_schema", 13247, 0, 19, -1},
	{13419, "sql_implementation_info", "information_schema", 13418, 0, 0, -1},
	{13424, "sql_parts", "information_schema", 13423, 0, 0, -1},
	{13429, "sql_sizing", "information_schema", 13428, 0, 0, -1},
	{13434, "table_constraints", "information_schema", 13433, 0, 0, -1},
	{13439, "table_privileges", "information_schema", 13438, 0, 0, -1},
	{13448, "tables", "information_schema", 13447, 0, 0, -1},
	{13254, "time_stamp", "information_schema", 13253, 0, 1184, 2},
	{13453, "transforms", "information_schema", 13452, 0, 0, -1},
	{13458, "triggered_update_columns", "information_schema", 13457, 0, 0, -1},
	{13463, "triggers", "information_schema", 13462, 0, 0, -1},
	{13468, "udt_privileges", "information_schema", 13467, 0, 0, -1},
	{13477, "usage_privileges", "information_schema", 13476, 0, 0, -1},
	{13486, "user_defined_types", "information_schema", 13485, 0, 0, -1},
	{13572, "user_mapping_options", "information_schema", 13571, 0, 0, -1},
	{13577, "user_mappings", "information_schema", 13576, 0, 0, -1},
	{13491, "view_column_usage", "information_schema", 13490, 0, 0, -1},
	{13496, "view_routine_usage", "information_schema", 13495, 0, 0, -1},
	{13501, "view_table_usage", "information_schema", 13500, 0, 0, -1},
	{13506, "views", "information_schema", 13505, 0, 0, -1},
	{13256, "yes_or_no", "information_schema", 13255, 0, 1043, 7},
	{1034, "_aclitem", "pg_catalog", 0, 1033, 0, -1},
	{1561, "_bit", "pg_catalog", 0, 1560, 0, -1},
	{1000, "_bool", "pg_catalog", 0, 16, 0, -1},
	{1020, "_box", "pg_catalog", 0, 603, 0, -1},
	{1014, "_bpchar", "pg_catalog", 0, 1042, 0, -1},
	{1001, "_bytea", "pg_catalog", 0, 17, 0, -1},
	{1002, "_char", "pg_catalog", 0, 18, 0, -1},
	{1012, "_cid", "pg_catalog", 0, 29, 0, -1},
	{651, "_cidr", "pg_catalog", 0, 650, 0, -1},
	{719, "_circle", "pg_catalog", 0, 718, 0, -1},
	{1263, "_cstring", "pg_catalog", 0, 2275, 0, -1},
	{1182, "_date", "pg_catalog", 0, 1082, 0, -1},
	{6155, "_datemultirange", "pg_catalog", 0, 4535, 0, -1},
	{3913, "_daterange", "pg_catalog", 0, 3912, 0, -1},
	{1021, "_float4", "pg_catalog", 0, 700, 0, -1},
	{1022, "_float8", "pg_catalog", 0, 701, 0, -1},
	{3644, "_gtsvector", "pg_catalog", 0, 3642, 0, -1},
	{1041, "_inet", "pg_catalog", 0, 869, 0, -1},
	{1005, "_int2", "pg_catalog", 0, 21, 0, -1},
	{1006, "_int2vector", "pg_catalog", 0, 22, 0, -1},
	{1007, "_int4", "pg_catalog", 0, 23, 0, -1},
	{6150, "_int4multirange", "pg_catalog", 0, 4451, 0, -1},
	{3905, "_int4range", "pg_catalog", 0, 3904, 0, -1},
	{1016, "_int8", "pg_catalog", 0, 20, 0, -1},
	{6157, "_int8multirange", "pg_catalog", 0, 4536, 0, -1},
	{3927, "_int8range", "pg_catalog", 0, 3926, 0, -1},
	{1187, "_interval", "pg_catalog", 0, 1186, 0, -1},
	{199, "_json", "pg_catalog", 0, 114, 0, -1},
	{3807, "_jsonb", "pg_catalog", 0, 3802, 0, -1},
	{4073, "_jsonpath", "pg_catalog", 0, 4072, 0, -1},
	{629, "_line", "pg_catalog", 0, 628, 0, -1},
	{1018, "_lseg", "pg_catalog", 0, 601, 0, -1},
	{1040, "_macaddr", "pg_catalog", 0, 829, 0, -1},
	{775, "_macaddr8", "pg_catalog", 0, 774, 0, -1},
	{791, "_money", "pg_catalog", 0, 790, 0, -1},
	{1003, "_name", "pg_catalog", 0, 19, 0, -1},
	{1231, "_numeric", "pg_catalog", 0, 1700, 0, -1},
	{6151, "_nummultirange", "pg_catalog", 0, 4532, 0, -1},
	{3907, "_numrange", "pg_catalog", 0, 3906, 0, -1},
	{1028, "_oid", "pg_catalog", 0, 26, 0, -1},
	{1013, "_oidvector", "pg_catalog", 0, 30, 0, -1},
	{1019, "_path", "pg_catalog", 0, 602, 0, -1},
	{10026, "_pg_aggregate", "pg_catalog", 0, 10027, 0, -1},
	{12356, "_pg_aios", "pg_catalog", 0, 12357, 0, -1},
	{10014, "_pg_am", "pg_catalog", 0, 10015, 0, -1},
	{10016, "_pg_amop", "pg_catalog", 0, 10017, 0, -1},
	{10018, "_pg_amproc", "pg_catalog", 0, 10019, 0, -1},
	{10000, "_pg_attrdef", "pg_catalog", 0, 10001, 0, -1},
	{270, "_pg_attribute", "pg_catalog", 0, 75, 0, -1},
	{10058, "_pg_auth_members", "pg_catalog", 0, 2843, 0, -1},
	{10057, "_pg_authid", "pg_catalog", 0, 2842, 0, -1},
	{12086, "_pg_available_extension_versions", "pg_catalog", 0, 12087, 0, -1},
	{12082, "_pg_available_extensions", "pg_catalog", 0, 12083, 0, -1},
	{12143, "_pg_backend_memory_contexts", "pg_catalog", 0, 12144, 0, -1},
	{10042, "_pg_cast", "pg_catalog", 0, 10043, 0, -1},
	{273, "_pg_class", "pg_catalog", 0, 83, 0, -1},
	{10094, "_pg_collation", "pg_catalog", 0, 10095, 0, -1},
	{12131, "_pg_config", "pg_catalog", 0, 12132, 0, -1},
	{10002, "_pg_constraint", "pg_catalog", 0, 10003, 0, -1},
	{10048, "_pg_conversion", "pg_catalog", 0, 10049, 0, -1},
	{12078, "_pg_cursors", "pg_catalog", 0, 12079, 0, -1},
	{10052, "_pg_database", "pg_catalog", 0, 1248, 0, -1},
	{10053, "_pg_db_role_setting", "pg_catalog", 0, 10054, 0, -1},
	{10087, "_pg_default_acl", "pg_catalog", 0, 10088, 0, -1},
	{10050, "_pg_depend", "pg_catalog", 0, 10051, 0, -1},
	{10040, "_pg_description", "pg_catalog", 0, 10041, 0, -1},
	{10044, "_pg_enum", "pg_catalog", 0, 10045, 0, -1},
	{10038, "_pg_event_trigger", "pg_catalog", 0, 10039, 0, -1},
	{10073, "_pg_extension", "pg_catalog", 0, 10074, 0, -1},
	{12111, "_pg_file_settings", "pg_catalog", 0, 12112, 0, -1},
	{10075, "_pg_foreign_data_wrapper", "pg_catalog", 0, 10076, 0, -1},
	{10077, "_pg_foreign_server", "pg_catalog", 0, 10078, 0, -1},
	{10081, "_pg_foreign_table", "pg_catalog", 0, 10082, 0, -1},
	{12011, "_pg_group", "pg_catalog", 0, 12012, 0, -1},
	{12115, "_pg_hba_file_rules", "pg_catalog", 0, 12116, 0, -1},
	{12119, "_pg_ident_file_mappings", "pg_catalog", 0, 12120, 0, -1},
	{10006, "_pg_index", "pg_catalog", 0, 10007, 0, -1},
	{12044, "_pg_indexes", "pg_catalog", 0, 12045, 0, -1},
	{10004, "_pg_inherits", "pg_catalog", 0, 10005, 0, -1},
	{10089, "_pg_init_privs", "pg_catalog", 0, 10090, 0, -1},
	{10020, "_pg_language", "pg_catalog", 0, 10021, 0, -1},
	{10024, "_pg_largeobject", "pg_catalog", 0, 10025, 0, -1},
	{10022, "_pg_largeobject_metadata", "pg_catalog", 0, 10023, 0, -1},
	{12074, "_pg_locks", "pg_catalog", 0, 12075, 0, -1},
	{3221, "_pg_lsn", "pg_catalog", 0, 3220, 0, -1},
	{12039, "_pg_matviews", "pg_catalog", 0, 12040, 0, -1},
	{10046, "_pg_namespace", "pg_catalog", 0, 10047, 0, -1},
	{10012, "_pg_opclass", "pg_catalog", 0, 10013, 0, -1},
	{10008, "_pg_operator", "pg_catalog", 0, 10009, 0, -1},
	{10010, "_pg_opfamily", "pg_catalog", 0, 10011, 0, -1},
	{10096, "_pg_parameter_acl", "pg_catalog", 0, 10097, 0, -1},
	{10098, "_pg_partitioned_table", "pg_catalog", 0, 10099, 0, -1},
	{12019, "_pg_policies", "pg_catalog", 0, 12020, 0, -1},
	{10083, "_pg_policy", "pg_catalog", 0, 10084, 0, -1},
	{12096, "_pg_prepared_statements", "pg_catalog", 0, 12097, 0, -1},
	{12091, "_pg_prepared_xacts", "pg_catalog", 0, 12092, 0, -1},
	{272, "_pg_proc", "pg_catalog", 0, 81, 0, -1},
	{10106, "_pg_publication", "pg_catalog", 0, 10107, 0, -1},
	{10108, "_pg_publication_namespace", "pg_catalog", 0, 10109, 0, -1},
	{10110, "_pg_publication_rel", "pg_catalog", 0, 10111, 0, -1},
	{12069, "_pg_publication_tables", "pg_catalog", 0, 12070, 0, -1},
	{10100, "_pg_range", "pg_catalog", 0, 10101, 0, -1},
	{10085, "_pg_replication_origin", "pg_catalog", 0, 10086, 0, -1},
	{12344, "_pg_replication_origin_status", "pg_catalog", 0, 12345, 0, -1},
	{12262, "_pg_replication_slots", "pg_catalog", 0, 12263, 0, -1},
	{10034, "_pg_rewrite", "pg_catalog", 0, 10035, 0, -1},
	{12001, "_pg_roles", "pg_catalog", 0, 12002, 0, -1},
	{12024, "_pg_rules", "pg_catalog", 0, 12025, 0, -1},
	{10091, "_pg_seclabel", "pg_catalog", 0, 10092, 0, -1},
	{12100, "_pg_seclabels", "pg_catalog", 0, 12101, 0, -1},
	{10104, "_pg_sequence", "pg_catalog", 0, 10105, 0, -1},
	{12049, "_pg_sequences", "pg_catalog", 0, 12050, 0, -1},
	{12105, "_pg_settings", "pg_catalog", 0, 12106, 0, -1},
	{12006, "_pg_shadow", "pg_catalog", 0, 12007, 0, -1},
	{10059, "_pg_shdepend", "pg_catalog", 0, 10060, 0, -1},
	{10061, "_pg_shdescription", "pg_catalog", 0, 10062, 0, -1},
	{12135, "_pg_shmem_allocations", "pg_catalog", 0, 12136, 0, -1},
	{12139, "_pg_shmem_allocations_numa", "pg_catalog", 0, 12140, 0, -1},
	{10093, "_pg_shseclabel", "pg_catalog", 0, 4066, 0, -1},
	{5039, "_pg_snapshot", "pg_catalog", 0, 5038, 0, -1},
	{12227, "_pg_stat_activity", "pg_catalog", 0, 12228, 0, -1},
	{12188, "_pg_stat_all_indexes", "pg_catalog", 0, 12189, 0, -1},
	{12147, "_pg_stat_all_tables", "pg_catalog", 0, 12148, 0, -1},
	{12290, "_pg_stat_archiver", "pg_catalog", 0, 12291, 0, -1},
	{12294, "_pg_stat_bgwriter", "pg_catalog", 0, 12295, 0, -1},
	{12298, "_pg_stat_checkpointer", "pg_catalog", 0, 12299, 0, -1},
	{12271, "_pg_stat_database", "pg_catalog", 0, 12272, 0, -1},
	{12276, "_pg_stat_database_conflicts", "pg_catalog", 0, 12277, 0, -1},
	{12258, "_pg_stat_gssapi", "pg_catalog", 0, 12259, 0, -1},
	{12302, "_pg_stat_io", "pg_catalog", 0, 12303, 0, -1},
	{12310, "_pg_stat_progress_analyze", "pg_catalog", 0, 12311, 0, -1},
	{12330, "_pg_stat_progress_basebackup", "pg_catalog", 0, 12331, 0, -1},
	{12320, "_pg_stat_progress_cluster", "pg_catalog", 0, 12321, 0, -1},
	{12334, "_pg_stat_progress_copy", "pg_catalog", 0, 12335, 0, -1},
	{12325, "_pg_stat_progress_create_index", "pg_catalog", 0, 12326, 0, -1},
	{12315, "_pg_stat_progress_vacuum", "pg_catalog", 0, 12316, 0, -1},
	{12245, "_pg_stat_recovery_prefetch", "pg_catalog", 0, 12246, 0, -1},
	{12232, "_pg_stat_replication", "pg_catalog", 0, 12233, 0, -1},
	{12267, "_pg_stat_replication_slots", "pg_catalog", 0, 12268, 0, -1},
	{12237, "_pg_stat_slru", "pg_catalog", 0, 12238, 0, -1},
	{12254, "_pg_stat_ssl", "pg_catalog", 0, 12255, 0, -1},
	{12249, "_pg_stat_subscription", "pg_catalog", 0, 12250, 0, -1},
	{12348, "_pg_stat_subscription_stats", "pg_catalog", 0, 12349, 0, -1},
	{12193, "_pg_stat_sys_indexes", "pg_catalog", 0, 12194, 0, -1},
	{12157, "_pg_stat_sys_tables", "pg_catalog", 0, 12158, 0, -1},
	{12280, "_pg_stat_user_functions", "pg_catalog", 0, 12281, 0, -1},
	{12197, "_pg_stat_user_indexes", "pg_catalog", 0, 12198, 0, -1},
	{12166, "_pg_stat_user_tables", "pg_catalog", 0, 12167, 0, -1},
	{12306, "_pg_stat_wal", "pg_catalog", 0, 12307, 0, -1},
	{12241, "_pg_stat_wal_receiver", "pg_catalog", 0, 12242, 0, -1},
	{12152, "_pg_stat_xact_all_tables", "pg_catalog", 0, 12153, 0, -1},
	{12162, "_pg_stat_xact_sys_tables", "pg_catalog", 0, 12163, 0, -1},
	{12285, "_pg_stat_xact_user_functions", "pg_catalog", 0, 12286, 0, -1},
	{12171, "_pg_stat_xact_user_tables", "pg_catalog", 0, 12172, 0, -1},
	{12201, "_pg_statio_all_indexes", "pg_catalog", 0, 12202, 0, -1},
	{12214, "_pg_statio_all_sequences", "pg_catalog", 0, 12215, 0, -1},
	{12175, "_pg_statio_all_tables", "pg_catalog", 0, 12176, 0, -1},
	{12206, "_pg_statio_sys_indexes", "pg_catalog", 0, 12207, 0, -1},
	{12219, "_pg_statio_sys_sequences", "pg_catalog", 0, 12220, 0, -1},
	{12180, "_pg_statio_sys_tables", "pg_catalog", 0, 12181, 0, -1},
	{12210, "_pg_statio_user_indexes", "pg_catalog", 0, 12211, 0, -1},
	{12223, "_pg_statio_user_sequences", "pg_catalog", 0, 12224, 0, -1},
	{12184, "_pg_statio_user_tables", "pg_catalog", 0, 12185, 0, -1},
	{10028, "_pg_statistic", "pg_catalog", 0, 10029, 0, -1},
	{10030, "_pg_statistic_ext", "pg_catalog", 0, 10031, 0, -1},
	{10032, "_pg_statistic_ext_data", "pg_catalog", 0, 10033, 0, -1},
	{12054, "_pg_stats", "pg_catalog", 0, 12055, 0, -1},
	{12059, "_pg_stats_ext", "pg_catalog", 0, 12060, 0, -1},
	{12064, "_pg_stats_ext_exprs", "pg_catalog", 0, 12065, 0, -1},
	{10112, "_pg_subscription", "pg_catalog", 0, 6101, 0, -1},
	{10113, "_pg_subscription_rel", "pg_catalog", 0, 10114, 0, -1},
	{12034, "_pg_tables", "pg_catalog", 0, 12035, 0, -1},
	{10055, "_pg_tablespace", "pg_catalog", 0, 10056, 0, -1},
	{12123, "_pg_timezone_abbrevs", "pg_catalog", 0, 12124, 0, -1},
	{12127, "_pg_timezone_names", "pg_catalog", 0, 12128, 0, -1},
	{10102, "_pg_transform", "pg_catalog", 0, 10103, 0, -1},
	{10036, "_pg_trigger", "pg_catalog", 0, 10037, 0, -1},
	{10063, "_pg_ts_config", "pg_catalog", 0, 10064, 0, -1},
	{10065, "_pg_ts_config_map", "pg_catalog", 0, 10066, 0, -1},
	{10067, "_pg_ts_dict", "pg_catalog", 0, 10068, 0, -1},
	{10069, "_pg_ts_parser", "pg_catalog", 0, 10070, 0, -1},
	{10071, "_pg_ts_template", "pg_catalog", 0, 10072, 0, -1},
	{210, "_pg_type", "pg_catalog", 0, 71, 0, -1},
	{12015, "_pg_user", "pg_catalog", 0, 12016, 0, -1},
	{10079, "_pg_user_mapping", "pg_catalog", 0, 10080, 0, -1},
	{12339, "_pg_user_mappings", "pg_catalog", 0, 12340, 0, -1},
	{12029, "_pg_views", "pg_catalog", 0, 12030, 0, -1},
	{12352, "_pg_wait_events", "pg_catalog", 0, 12353, 0, -1},
	{1017, "_point", "pg_catalog", 0, 600, 0, -1},
	{1027, "_polygon", "pg_catalog", 0, 604, 0, -1},
	{2287, "_record", "pg_catalog", 0, 2249, 0, -1},
	{2201, "_refcursor", "pg_catalog", 0, 1790, 0, -1},
	{2210, "_regclass", "pg_catalog", 0, 2205, 0, -1},
	{4192, "_regcollation", "pg_catalog", 0, 4191, 0, -1},
	{3735, "_regconfig", "pg_catalog", 0, 3734, 0, -1},
	{3770, "_regdictionary", "pg_catalog", 0, 3769, 0, -1},
	{4090, "_regnamespace", "pg_catalog", 0, 4089, 0, -1},
	{2208, "_regoper", "pg_catalog", 0, 2203, 0, -1},
	{2209, "_regoperator", "pg_catalog", 0, 2204, 0, -1},
	{1008, "_regproc", "pg_catalog", 0, 24, 0, -1},
	{2207, "_regprocedure", "pg_catalog", 0, 2202, 0, -1},
	{4097, "_regrole", "pg_catalog", 0, 4096, 0, -1},
	{2211, "_regtype", "pg_catalog", 0, 2206, 0, -1},
	{1009, "_text", "pg_catalog", 0, 25, 0, -1},
	{1010, "_tid", "pg_catalog", 0, 27, 0, -1},
	{1183, "_time", "pg_catalog", 0, 1083, 0, -1},
	{1115, "_timestamp", "pg_catalog", 0, 1114, 0, -1},
	{1185, "_timestamptz", "pg_catalog", 0, 1184, 0, -1},
	{1270, "_timetz", "pg_catalog", 0, 1266, 0, -1},
	{6152, "_tsmultirange", "pg_catalog", 0, 4533, 0, -1},
	{3645, "_tsquery", "pg_catalog", 0, 3615, 0, -1},
	{3909, "_tsrange", "pg_catalog", 0, 3908, 0, -1},
	{6153, "_tstzmultirange", "pg_catalog", 0, 4534, 0, -1},
	{3911, "_tstzrange", "pg_catalog", 0, 3910, 0, -1},
	{3643, "_tsvector", "pg_catalog", 0, 3614, 0, -1},
	{2949, "_txid_snapshot", "pg_catalog", 0, 2970, 0, -1},
	{2951, "_uuid", "pg_catalog", 0, 2950, 0, -1},
	{1563, "_varbit", "pg_catalog", 0, 1562, 0, -1},
	{1015, "_varchar", "pg_catalog", 0, 1043, 0, -1},
	{1011, "_xid", "pg_catalog", 0, 28, 0, -1},
	{271, "_xid8", "pg_catalog", 0, 5069, 0, -1},
	{143, "_xml", "pg_catalog", 0, 142, 0, -1},
	{1033, "aclitem", "pg_catalog", 1034, 0, 0, -1},
	{2276, "any", "pg_catalog", 0, 0, 0, -1},
	{2277, "anyarray", "pg_catalog", 0, 0, 0, -1},
	{5077, "anycompatible", "pg_catalog", 0, 0, 0, -1},
	{5078, "anycompatiblearray", "pg_catalog", 0, 0, 0, -1},
	{4538, "anycompatiblemultirange", "pg_catalog", 0, 0, 0, -1},
	{5079, "anycompatiblenonarray", "pg_catalog", 0, 0, 0, -1},
	{5080, "anycompatiblerange", "pg_catalog", 0, 0, 0, -1},
	{2283, "anyelement", "pg_catalog", 0, 0, 0, -1},
	{3500, "anyenum", "pg_catalog", 0, 0, 0, -1},
	{4537, "anymultirange", "pg_catalog", 0, 0, 0, -1},
	{2776, "anynonarray", "pg_catalog", 0, 0, 0, -1},
	{3831, "anyrange", "pg_catalog", 0, 0, 0, -1},
	{1560, "bit", "pg_catalog", 1561, 0, 0, -1},
	{16, "bool", "pg_catalog", 1000, 0, 0, -1},
	{603, "box", "pg_catalog", 1020, 0, 0, -1},
	{1042, "bpchar", "pg_catalog", 1014, 0, 0, -1},
	{17, "bytea", "pg_catalog", 1001, 0, 0, -1},
	{18, "char", "pg_catalog", 1002, 0, 0, -1},
	{29, "cid", "pg_catalog", 1012, 0, 0, -1},
	{650, "cidr", "pg_catalog", 651, 0, 0, -1},
	{718, "circle", "pg_catalog", 719, 0, 0, -1},
	{2275, "cstring", "pg_catalog", 1263, 0, 0, -1},
	{1082, "date", "pg_catalog", 1182, 0, 0, -1},
	{4535, "datemultirange", "pg_catalog", 6155, 0, 0, -1},
	{3912, "daterange", "pg_catalog", 3913, 0, 0, -1},
	{3838, "event_trigger", "pg_catalog", 0, 0, 0, -1},
	{3115, "fdw_handler", "pg_catalog", 0, 0, 0, -1},
	{700, "float4", "pg_catalog", 1021, 0, 0, -1},
	{701, "float8", "pg_catalog", 1022, 0, 0, -1},
	{3642, "gtsvector", "pg_catalog", 3644, 0, 0, -1},
	{325, "index_am_handler", "pg_catalog", 0, 0, 0, -1},
	{869, "inet", "pg_catalog", 1041, 0, 0, -1},
	{21, "int2", "pg_catalog", 1005, 0, 0, -1},
	{22, "int2vector", "pg_catalog", 1006, 21, 0, -1},
	{23, "int4", "pg_catalog", 1007, 0, 0, -1},
	{4451, "int4multirange", "pg_catalog", 6150, 0, 0, -1},
	{3904, "int4range", "pg_catalog", 3905, 0, 0, -1},
	{20, "int8", "pg_catalog", 1016, 0, 0, -1},
	{4536, "int8multirange", "pg_catalog", 6157, 0, 0, -1},
	{3926, "int8range", "pg_catalog", 3927, 0, 0, -1},
	{2281, "internal", "pg_catalog", 0, 0, 0, -1},
	{1186, "interval", "pg_catalog", 1187, 0, 0, -1},
	{114, "json", "pg_catalog", 199, 0, 0, -1},
	{3802, "jsonb", "pg_catalog", 3807, 0, 0, -1},
	{4072, "jsonpath", "pg_catalog", 4073, 0, 0, -1},
	{2280, "language_handler", "pg_catalog", 0, 0, 0, -1},
	{628, "line", "pg_catalog", 629, 0, 0, -1},
	{601, "lseg", "pg_catalog", 1018, 0, 0, -1},
	{829, "macaddr", "pg_catalog", 1040, 0, 0, -1},
	{774, "macaddr8", "pg_catalog", 775, 0, 0, -1},
	{790, "money", "pg_catalog", 791, 0, 0, -1},
	{19, "name", "pg_catalog", 1003, 0, 0, -1},
	{1700, "numeric", "pg_catalog", 1231, 0, 0, -1},
	{4532, "nummultirange", "pg_catalog", 6151, 0, 0, -1},
	{3906, "numrange", "pg_catalog", 3907, 0, 0, -1},
	{26, "oid", "pg_catalog", 1028, 0, 0, -1},
	{30, "oidvector", "pg_catalog", 1013, 26, 0, -1},
	{602, "path", "pg_catalog", 1019, 0, 0, -1},
	{10027, "pg_aggregate", "pg_catalog", 10026, 0, 0, -1},
	{12357, "pg_aios", "pg_catalog", 12356, 0, 0, -1},
	{10015, "pg_am", "pg_catalog", 10014, 0, 0, -1},
	{10017, "pg_amop", "pg_catalog", 10016, 0, 0, -1},
	{10019, "pg_amproc", "pg_catalog", 10018, 0, 0, -1},
	{10001, "pg_attrdef", "pg_catalog", 10000, 0, 0, -1},
	{75, "pg_attribute", "pg_catalog", 270, 0, 0, -1},
	{2843, "pg_auth_members", "pg_catalog", 10058, 0, 0, -1},
	{2842, "pg_authid", "pg_catalog", 10057, 0, 0, -1},
	{12087, "pg_available_extension_versions", "pg_catalog", 12086, 0, 0, -1},
	{12083, "pg_available_extensions", "pg_catalog", 12082, 0, 0, -1},
	{12144, "pg_backend_memory_contexts", "pg_catalog", 12143, 0, 0, -1},
	{4600, "pg_brin_bloom_summary", "pg_catalog", 0, 0, 0, -1},
	{4601, "pg_brin_minmax_multi_summary", "pg_catalog", 0, 0, 0, -1},
	{10043, "pg_cast", "pg_catalog", 10042, 0, 0, -1},
	{83, "pg_class", "pg_catalog", 273, 0, 0, -1},
	{10095, "pg_collation", "pg_catalog", 10094, 0, 0, -1},
	{12132, "pg_config", "pg_catalog", 12131, 0, 0, -1},
	{10003, "pg_constraint", "pg_catalog", 10002, 0, 0, -1},
	{10049, "pg_conversion", "pg_catalog", 10048, 0, 0, -1},
	{12079, "pg_cursors", "pg_catalog", 12078, 0, 0, -1},
	{1248, "pg_database", "pg_catalog", 10052, 0, 0, -1},
	{10054, "pg_db_role_setting", "pg_catalog", 10053, 0, 0, -1},
	{32, "pg_ddl_command", "pg_catalog", 0, 0, 0, -1},
	{10088, "pg_default_acl", "pg_catalog", 10087, 0, 0, -1},
	{10051, "pg_depend", "pg_catalog", 10050, 0, 0, -1},
	{3402, "pg_dependencies", "pg_catalog", 0, 0, 0, -1},
	{10041, "pg_description", "pg_catalog", 10040, 0, 0, -1},
	{10045, "pg_enum", "pg_catalog", 10044, 0, 0, -1},
	{10039, "pg_event_trigger", "pg_catalog", 10038, 0, 0, -1},
	{10074, "pg_extension", "pg_catalog", 10073, 0, 0, -1},
	{12112, "pg_file_settings", "pg_catalog", 12111, 0, 0, -1},
	{10076, "pg_foreign_data_wrapper", "pg_catalog", 10075, 0, 0, -1},
	{10078, "pg_foreign_server", "pg_catalog", 10077, 0, 0, -1},
	{10082, "pg_foreign_table", "pg_catalog", 10081, 0, 0, -1},
	{12012, "pg_group", "pg_catalog", 12011, 0, 0, -1},
	{12116, "pg_hba_file_rules", "pg_catalog", 12115, 0, 0, -1},
	{12120, "pg_ident_file_mappings", "pg_catalog", 12119, 0, 0, -1},
	{10007, "pg_index", "pg_catalog", 10006, 0, 0, -1},
	{12045, "pg_indexes", "pg_catalog", 12044, 0, 0, -1},
	{10005, "pg_inherits", "pg_catalog", 10004, 0, 0, -1},
	{10090, "pg_init_privs", "pg_catalog", 10089, 0, 0, -1},
	{10021, "pg_language", "pg_catalog", 10020, 0, 0, -1},
	{10025, "pg_largeobject", "pg_catalog", 10024, 0, 0, -1},
	{10023, "pg_largeobject_metadata", "pg_catalog", 10022, 0, 0, -1},
	{12075, "pg_locks", "pg_catalog", 12074, 0, 0, -1},
	{3220, "pg_lsn", "pg_catalog", 3221, 0, 0, -1},
	{12040, "pg_matviews", "pg_catalog", 12039, 0, 0, -1},
	{5017, "pg_mcv_list", "pg_catalog", 0, 0, 0, -1},
	{10047, "pg_namespace", "pg_catalog", 10046, 0, 0, -1},
	{3361, "pg_ndistinct", "pg_catalog", 0, 0, 0, -1},
	{194, "pg_node_tree", "pg_catalog", 0, 0, 0, -1},
	{10013, "pg_opclass", "pg_catalog", 10012, 0, 0, -1},
	{10009, "pg_operator", "pg_catalog", 10008, 0, 0, -1},
	{10011, "pg_opfamily", "pg_catalog", 10010, 0, 0, -1},
	{10097, "pg_parameter_acl", "pg_catalog", 10096, 0, 0, -1},
	{10099, "pg_partitioned_table", "pg_catalog", 10098, 0, 0, -1},
	{12020, "pg_policies", "pg_catalog", 12019, 0, 0, -1},
	{10084, "pg_policy", "pg_catalog", 10083, 0, 0, -1},
	{12097, "pg_prepared_statements", "pg_catalog", 12096, 0, 0, -1},
	{12092, "pg_prepared_xacts", "pg_catalog", 12091, 0, 0, -1},
	{81, "pg_proc", "pg_catalog", 272, 0, 0, -1},
	{10107, "pg_publication", "pg_catalog", 10106, 0, 0, -1},
	{10109, "pg_publication_namespace", "pg_catalog", 10108, 0, 0, -1},
	{10111, "pg_publication_rel", "pg_catalog", 10110, 0, 0, -1},
	{12070, "pg_publication_tables", "pg_catalog", 12069, 0, 0, -1},
	{10101, "pg_range", "pg_catalog", 10100, 0, 0, -1},
	{10086, "pg_replication_origin", "pg_catalog", 10085, 0, 0, -1},
	{12345, "pg_replication_origin_status", "pg_catalog", 12344, 0, 0, -1},
	{12263, "pg_replication_slots", "pg_catalog", 12262, 0, 0, -1},
	{10035, "pg_rewrite", "pg_catalog", 10034, 0, 0, -1},
	{12002, "pg_roles", "pg_catalog", 12001, 0, 0, -1},
	{12025, "pg_rules", "pg_catalog", 12024, 0, 0, -1},
	{10092, "pg_seclabel", "pg_catalog", 10091, 0, 0, -1},
	{12101, "pg_seclabels", "pg_catalog", 12100, 0, 0, -1},
	{10105, "pg_sequence", "pg_catalog", 10104, 0, 0, -1},
	{12050, "pg_sequences", "pg_catalog", 12049, 0, 0, -1},
	{12106, "pg_settings", "pg_catalog", 12105, 0, 0, -1},
	{12007, "pg_shadow", "pg_catalog", 12006, 0, 0, -1},
	{10060, "pg_shdepend", "pg_catalog", 10059, 0, 0, -1},
	{10062, "pg_shdescription", "pg_catalog", 10061, 0, 0, -1},
	{12136, "pg_shmem_allocations", "pg_catalog", 12135, 0, 0, -1},
	{12140, "pg_shmem_allocations_numa", "pg_catalog", 12139, 0, 0, -1},
	{4066, "pg_shseclabel", "pg_catalog", 10093, 0, 0, -1},
	{5038, "pg_snapshot", "pg_catalog", 5039, 0, 0, -1},
	{12228, "pg_stat_activity", "pg_catalog", 12227, 0, 0, -1},
	{12189, "pg_stat_all_indexes", "pg_catalog", 12188, 0, 0, -1},
	{12148, "pg_stat_all_tables", "pg_catalog", 12147, 0, 0, -1},
	{12291, "pg_stat_archiver", "pg_catalog", 12290, 0, 0, -1},
	{12295, "pg_stat_bgwriter", "pg_catalog", 12294, 0, 0, -1},
	{12299, "pg_stat_checkpointer", "pg_catalog", 12298, 0, 0, -1},
	{12272, "pg_stat_database", "pg_catalog", 12271, 0, 0, -1},
	{12277, "pg_stat_database_conflicts", "pg_catalog", 12276, 0, 0, -1},
	{12259, "pg_stat_gssapi", "pg_catalog", 12258, 0, 0, -1},
	{12303, "pg_stat_io", "pg_catalog", 12302, 0, 0, -1},
	{12311, "pg_stat_progress_analyze", "pg_catalog", 12310, 0, 0, -1},
	{12331, "pg_stat_progress_basebackup", "pg_catalog", 12330, 0, 0, -1},
	{12321, "pg_stat_progress_cluster", "pg_catalog", 12320, 0, 0, -1},
	{12335, "pg_stat_progress_copy", "pg_catalog", 12334, 0, 0, -1},
	{12326, "pg_stat_progress_create_index", "pg_catalog", 12325, 0, 0, -1},
	{12316, "pg_stat_progress_vacuum", "pg_catalog", 12315, 0, 0, -1},
	{12246, "pg_stat_recovery_prefetch", "pg_catalog", 12245, 0, 0, -1},
	{12233, "pg_stat_replication", "pg_catalog", 12232, 0, 0, -1},
	{12268, "pg_stat_replication_slots", "pg_catalog", 12267, 0, 0, -1},
	{12238, "pg_stat_slru", "pg_catalog", 12237, 0, 0, -1},
	{12255, "pg_stat_ssl", "pg_catalog", 12254, 0, 0, -1},
	{12250, "pg_stat_subscription", "pg_catalog", 12249, 0, 0, -1},
	{12349, "pg_stat_subscription_stats", "pg_catalog", 12348, 0, 0, -1},
	{12194, "pg_stat_sys_indexes", "pg_catalog", 12193, 0, 0, -1},
	{12158, "pg_stat_sys_tables", "pg_catalog", 12157, 0, 0, -1},
	{12281, "pg_stat_user_functions", "pg_catalog", 12280, 0, 0, -1},
	{12198, "pg_stat_user_indexes", "pg_catalog", 12197, 0, 0, -1},
	{12167, "pg_stat_user_tables", "pg_catalog", 12166, 0, 0, -1},
	{12307, "pg_stat_wal", "pg_catalog", 12306, 0, 0, -1},
	{12242, "pg_stat_wal_receiver", "pg_catalog", 12241, 0, 0, -1},
	{12153, "pg_stat_xact_all_tables", "pg_catalog", 12152, 0, 0, -1},
	{12163, "pg_stat_xact_sys_tables", "pg_catalog", 12162, 0, 0, -1},
	{12286, "pg_stat_xact_user_functions", "pg_catalog", 12285, 0, 0, -1},
	{12172, "pg_stat_xact_user_tables", "pg_catalog", 12171, 0, 0, -1},
	{12202, "pg_statio_all_indexes", "pg_catalog", 12201, 0, 0, -1},
	{12215, "pg_statio_all_sequences", "pg_catalog", 12214, 0, 0, -1},
	{12176, "pg_statio_all_tables", "pg_catalog", 12175, 0, 0, -1},
	{12207, "pg_statio_sys_indexes", "pg_catalog", 12206, 0, 0, -1},
	{12220, "pg_statio_sys_sequences", "pg_catalog", 12219, 0, 0, -1},
	{12181, "pg_statio_sys_tables", "pg_catalog", 12180, 0, 0, -1},
	{12211, "pg_statio_user_indexes", "pg_catalog", 12210, 0, 0, -1},
	{12224, "pg_statio_user_sequences", "pg_catalog", 12223, 0, 0, -1},
	{12185, "pg_statio_user_tables", "pg_catalog", 12184, 0, 0, -1},
	{10029, "pg_statistic", "pg_catalog", 10028, 0, 0, -1},
	{10031, "pg_statistic_ext", "pg_catalog", 10030, 0, 0, -1},
	{10033, "pg_statistic_ext_data", "pg_catalog", 10032, 0, 0, -1},
	{12055, "pg_stats", "pg_catalog", 12054, 0, 0, -1},
	{12060, "pg_stats_ext", "pg_catalog", 12059, 0, 0, -1},
	{12065, "pg_stats_ext_exprs", "pg_catalog", 12064, 0, 0, -1},
	{6101, "pg_subscription", "pg_catalog", 10112, 0, 0, -1},
	{10114, "pg_subscription_rel", "pg_catalog", 10113, 0, 0, -1},
	{12035, "pg_tables", "pg_catalog", 12034, 0, 0, -1},
	{10056, "pg_tablespace", "pg_catalog", 10055, 0, 0, -1},
	{12124, "pg_timezone_abbrevs", "pg_catalog", 12123, 0, 0, -1},
	{12128, "pg_timezone_names", "pg_catalog", 12127, 0, 0, -1},
	{10103, "pg_transform", "pg_catalog", 10102, 0, 0, -1},
	{10037, "pg_trigger", "pg_catalog", 10036, 0, 0, -1},
	{10064, "pg_ts_config", "pg_catalog", 10063, 0, 0, -1},
	{10066, "pg_ts_config_map", "pg_catalog", 10065, 0, 0, -1},
	{10068, "pg_ts_dict", "pg_catalog", 10067, 0, 0, -1},
	{10070, "pg_ts_parser", "pg_catalog", 10069, 0, 0, -1},
	{10072, "pg_ts_template", "pg_catalog", 10071, 0, 0, -1},
	{71, "pg_type", "pg_catalog", 210, 0, 0, -1},
	{12016, "pg_user", "pg_catalog", 12015, 0, 0, -1},
	{10080, "pg_user_mapping", "pg_catalog", 10079, 0, 0, -1},
	{12340, "pg_user_mappings", "pg_catalog", 12339, 0, 0, -1},
	{12030, "pg_views", "pg_catalog", 12029, 0, 0, -1},
	{12353, "pg_wait_events", "pg_catalog", 12352, 0, 0, -1},
	{600, "point", "pg_catalog", 1017, 0, 0, -1},
	{604, "polygon", "pg_catalog", 1027, 0, 0, -1},
	{2249, "record", "pg_catalog", 2287, 0, 0, -1},
	{1790, "refcursor", "pg_catalog", 2201, 0, 0, -1},
	{2205, "regclass", "pg_catalog", 2210, 0, 0, -1},
	{4191, "regcollation", "pg_catalog", 4192, 0, 0, -1},
	{3734, "regconfig", "pg_catalog", 3735, 0, 0, -1},
	{3769, "regdictionary", "pg_catalog", 3770, 0, 0, -1},
	{4089, "regnamespace", "pg_catalog", 4090, 0, 0, -1},
	{2203, "regoper", "pg_catalog", 2208, 0, 0, -1},
	{2204, "regoperator", "pg_catalog", 2209, 0, 0, -1},
	{24, "regproc", "pg_catalog", 1008, 0, 0, -1},
	{2202, "regprocedure", "pg_catalog", 2207, 0, 0, -1},
	{4096, "regrole", "pg_catalog", 4097, 0, 0, -1},
	{2206, "regtype", "pg_catalog", 2211, 0, 0, -1},
	{269, "table_am_handler", "pg_catalog", 0, 0, 0, -1},
	{25, "text", "pg_catalog", 1009, 0, 0, -1},
	{27, "tid", "pg_catalog", 1010, 0, 0, -1},
	{1083, "time", "pg_catalog", 1183, 0, 0, -1},
	{1114, "timestamp", "pg_catalog", 1115, 0, 0, -1},
	{1184, "timestamptz", "pg_catalog", 1185, 0, 0, -1},
	{1266, "timetz", "pg_catalog", 1270, 0, 0, -1},
	{2279, "trigger", "pg_catalog", 0, 0, 0, -1},
	{3310, "tsm_handler", "pg_catalog", 0, 0, 0, -1},
	{4533, "tsmultirange", "pg_catalog", 6152, 0, 0, -1},
	{3615, "tsquery", "pg_catalog", 3645, 0, 0, -1},
	{3908, "tsrange", "pg_catalog", 3909, 0, 0, -1},
	{4534, "tstzmultirange", "pg_catalog", 6153, 0, 0, -1},
	{3910, "tstzrange", "pg_catalog", 3911, 0, 0, -1},
	{3614, "tsvector", "pg_catalog", 3643, 0, 0, -1},
	{2970, "txid_snapshot", "pg_catalog", 2949, 0, 0, -1},
	{705, "unknown", "pg_catalog", 0, 0, 0, -1},
	{2950, "uuid", "pg_catalog", 2951, 0, 0, -1},
	{1562, "varbit", "pg_catalog", 1563, 0, 0, -1},
	{1043, "varchar", "pg_catalog", 1015, 0, 0, -1},
	{2278, "void", "pg_catalog", 0, 0, 0, -1},
	{28, "xid", "pg_catalog", 1011, 0, 0, -1},
	{5069, "xid8", "pg_catalog", 271, 0, 0, -1},
	{142, "xml", "pg_catalog", 143, 0, 0, -1},
}

func completeBuiltinIdentities(supported []*Descriptor) []*Descriptor {
	byID := make(map[ID]*Descriptor, len(builtinIdentities))
	for _, d := range supported {
		byID[d.id] = d
	}
	result := make([]*Descriptor, 0, len(builtinIdentities))
	for _, fact := range builtinIdentities {
		d := byID[fact.id]
		if d == nil {
			if fact.namespace == "information_schema" &&
				(fact.name == "time_stamp" ||
					fact.name == "sql_identifier" ||
					fact.name == "yes_or_no" ||
					fact.name == "cardinal_number" ||
					fact.name == "character_data") {
				// Construct selected domains before arrays capture element authority.
				base := byID[fact.base].Usage()
				base.Typmod = fact.typmod
				checks := fact.name == "yes_or_no" || fact.name == "cardinal_number"
				if fact.name == "yes_or_no" || fact.name == "character_data" {
					base.Collation = CollationRef{ID: 950, Derivation: Default}
				}
				var err error
				d, err = Domain(fact.id, fact.name, fact.namespace+"."+fact.name, base, checks)
				if err != nil {
					panic(err) // Fixed inventory and supported base must be coherent.
				}
			} else {
				d = &Descriptor{id: fact.id, name: fact.name, sql: fact.name, database: strings.ToUpper(fact.name), lookupOnly: true}
			}
			byID[fact.id] = d
		}
		if fact.id == CString {
			d.lookupOnly = false
		}
		d.associatedArray, d.namespace = fact.array, fact.namespace
		if fact.id == AnyArray {
			d.catalogNullOwner = d
		}
		switch fact.id {
		case AnyArray, AnyCompatibleArray, AnyRange, AnyCompatibleRange, AnyMultirange, AnyCompatibleMultirange, PgDDLCommand:
			d.queryNullOwner = d
		}
		if PolymorphicFamily(fact.id) != 0 {
			d.polymorphicOwner = d
		}
		if fact.id == Box {
			d.delimiter = ';'
		}
		result = append(result, d)
	}
	for i, fact := range builtinIdentities {
		d := result[i]
		if fact.base != 0 {
			d.base = byID[fact.base].Usage()
			d.base.Typmod = fact.typmod
			if fact.namespace == "information_schema" && (fact.name == "yes_or_no" || fact.name == "character_data") {
				d.base.Collation = CollationRef{ID: 950, Derivation: Default}
			}
		}
		if fact.element != 0 {
			d.element = byID[fact.element]
			if d.IsCatalogVector() {
				continue
			}
			d.delimiter = d.element.Delimiter()
			d.sql = d.element.SQLName() + "[]"
			// A concrete domain's array is a value type; only lookup-only
			// elements keep their arrays closed.
			d.lookupOnly = d.element.ID() == Macaddr8 ||
				IsOperatorAlias(d.element.ID()) ||
				IsTransactionIdentifier(d.element.BaseType().ID()) && d.element.ID() != Xid && d.element.ID() != Xid8 ||
				!d.element.Concrete() ||
				!d.element.IsDomain() && !ArrayElementAdmitted(d.element.ID()) && !d.IsBuiltinInt4RangeCompanion()
			if IsSnapshot(d.element.BaseType().ID()) {
				d.lookupOnly = true
			}
			if IsFTS(d.element.ID()) && !d.IsBuiltinTSVectorCompanion() {
				d.lookupOnly = true
			}
		}
	}
	installStatisticDescriptors(byID)
	return result
}

// NamespaceName is initialization provenance; catalog wrappers own namespace IDs.
func (d *Descriptor) NamespaceName() string { return d.namespace }

// IsBuiltin reports immutable inventory provenance, not codec executability.
func (d *Descriptor) IsBuiltin() bool { return d != nil && d.namespace != "" }

// IsBuiltinGeometryCompanion reports whether d is one of the seven builtin
// geometric scalars' reciprocal arrays, not a scalar with component subscripts.
func (d *Descriptor) IsBuiltinGeometryCompanion() bool {
	if !d.IsBuiltin() || !d.IsArray() || !d.element.IsBuiltin() {
		return false
	}
	switch d.element.ID() {
	case Point, Box, Circle, Line, Lseg, Path, Polygon:
		return d.ID() == d.element.AssociatedArray()
	default:
		return false
	}
}

// IsBuiltinRefcursorCompanion reports whether d is the reciprocal builtin refcursor array.
func (d *Descriptor) IsBuiltinRefcursorCompanion() bool {
	return d.IsArray() && d.id == RefcursorArray && d.namespace == "pg_catalog" &&
		d.element.id == Refcursor && d.element.namespace == d.namespace && d.element.associatedArray == d.id
}

// IsBuiltinTSVectorCompanion reports whether d is the reciprocal builtin tsvector array.
func (d *Descriptor) IsBuiltinTSVectorCompanion() bool {
	return d.IsArray() && d.id == TSVectorArray && d.name == "_tsvector" && d.namespace == "pg_catalog" &&
		d.element.id == TSVector && d.element.namespace == d.namespace && d.element.associatedArray == d.id
}

// IsBuiltinInt4RangeCompanion reports whether d is the reciprocal builtin int4range array.
func (d *Descriptor) IsBuiltinInt4RangeCompanion() bool {
	return d.IsArray() && d.id == Int4RangeArray && d.name == "_int4range" && d.namespace == "pg_catalog" &&
		d.element.id == Int4Range && d.element.namespace == d.namespace && d.element.associatedArray == d.id
}

// IsBuiltinTextStorageCompanion reports whether d is the reciprocal builtin
// tsvector or int4range array. Ordinary text storage for these companions
// does not confer binary, derived-type or index admission.
func (d *Descriptor) IsBuiltinTextStorageCompanion() bool {
	return d.IsBuiltinTSVectorCompanion() || d.IsBuiltinInt4RangeCompanion()
}

// LookupOnly creates a real identity without granting NULL, codec or storage authority.
func LookupOnly(id ID, name string, array ID) *Descriptor {
	return &Descriptor{id: id, name: name, sql: name, database: strings.ToUpper(name), lookupOnly: true, associatedArray: array}
}

// LookupArray constructs the identity association independently of stored arrays.
func LookupArray(id ID, name string, element *Descriptor) *Descriptor {
	return &Descriptor{
		id:         id,
		name:       name,
		sql:        element.SQLName() + "[]",
		database:   strings.ToUpper(name),
		element:    element,
		lookupOnly: true,
		delimiter:  element.Delimiter(),
	}
}
