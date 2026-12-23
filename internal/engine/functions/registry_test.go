package functions

import (
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/sqltype"
)

func TestLookupClaimsRegisteredNames(t *testing.T) {
	for _, name := range []string{"uuid_extract_version", "uuid_extract_timestamp", "UUID_Extract_Version"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	for _, name := range []string{"xmltext", "xmlcomment"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates {
			t.Fatalf("XML ordinary routine %q not registered", name)
		}
	}
	for _, name := range []string{"XMLTEXT", "XmlComment", "xmlconcat", "xmlelement", "xmlforest", "xmlpi", "xmlroot"} {
		if definition, ok := Lookup(name); ok {
			t.Fatalf("XML special/spelling %q claimed as ordinary routine: %v", name, definition.Names)
		}
	}
	for _, name := range xmlMappingNames {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.NamedCall == nil || !definition.ExactSpelling || !definition.SharedGates || !definition.OwnsLabels {
			t.Fatalf("XML mapping routine %q not registered", name)
		}
		if _, ok := Lookup(strings.ToUpper(name)); ok {
			t.Fatalf("quoted uppercase XML mapping %q was claimed", name)
		}
	}
	// jsonb_delete owns its labels: only its VARIADIC declaration has names.
	if definition, ok := Lookup("jsonb_delete"); !ok || definition.Bind == nil || definition.NamedCall == nil || !definition.ExactSpelling || !definition.SharedGates || !definition.OwnsLabels {
		t.Fatalf("Lookup(jsonb_delete) = %+v, %v", definition.Names, ok)
	}
	// Families that sat in the engine's final name switch keep its exact
	// spelling and its shared label/ResolutionOnly gates.
	for _, name := range []string{"abs", "width_bucket", "log10", "atan2d", "trim_scale"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	// UUID generation sat in the final switch; uuidv7 kept its shift label
	// past the shared label gate.
	for _, name := range []string{"uuidv4", "uuidv7"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels != (name == "uuidv7") {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// format claims every spelling; shared gates send other spellings to the
	// resolution-only diagnostics, as the engine's chain did.
	for _, name := range []string{"format", "FORMAT", "Format"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// The installed uuid-ossp routine sat before the shared gates and matched
	// every spelling; its installed lookup owns exact resolution.
	for _, name := range []string{"uuid_generate_v3", "UUID_Generate_V3", "uuid_generate_v5", "UUID_Generate_V5", "uuid_generate_v1", "UUID_Generate_V1", "uuid_generate_v1mc", "UUID_Generate_V1mc", "uuid_generate_v4", "UUID_Generate_V4", "uuid_nil", "UUID_Nil", "uuid_ns_dns", "UUID_NS_DNS", "uuid_ns_url", "UUID_NS_URL", "uuid_ns_oid", "UUID_NS_OID", "uuid_ns_x500", "UUID_NS_X500"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// Installed cube admission and exact analyzer family recognition share one
	// complete name set, while registry matching retains its folded spelling.
	for _, name := range []string{"cube", "cube_dim", "cube_is_point", "cube_ll_coord", "cube_ur_coord", "cube_coord", "cube_coord_llur", "cube_subset", "cube_union", "cube_inter", "cube_enlarge"} {
		if !CubeFunctionName(name) || CubeFunctionName(strings.ToUpper(name)) {
			t.Fatalf("incorrect exact cube family recognition: %q", name)
		}
		for _, spelling := range []string{name, strings.ToUpper(name)} {
			definition, ok := Lookup(spelling)
			if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates || !slices.Contains(definition.Names, name) || len(definition.Names) != 11 {
				t.Fatalf("Lookup(%q) = %+v, %v", spelling, definition, ok)
			}
		}
	}
	// The array and range families sat before the shared gates and matched names
	// case-insensitively; the bind code owns exact-spelling resolution.
	for _, name := range []string{"array_dims", "Cardinality", "array_sample", "ARRAY_SHUFFLE", "array_append", "ARRAY_SORT", "trim_array", "array_to_string", "array_position", "array_positions", "Array_Remove", "array_replace", "IsEmpty", "lower_inc", "UPPER_INF", "range_merge", "multirange"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	// JSON calls keep each chain predicate's comparison: folded names,
	// lowercased JSON creation and record names, and the exact text-object
	// names of the final switch.
	for _, name := range []string{"to_json", "Row_To_JSON", "JSON_TYPEOF", "jsonb_set", "JSONB_PATH_QUERY_ARRAY", "json_extract_path", "JSON_EXTRACT_PATH", "jsonb_populate_record_valid", "j\u017fon_typeof"} {
		definition, ok := Lookup(name)
		if !ok || definition.Claims == nil || definition.ExactSpelling || definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	for _, name := range []string{"json_object", "jsonb_object"} {
		definition, ok := Lookup(name)
		if !ok || !definition.ExactSpelling || !definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	for _, name := range []string{"extract", "date_part", "date_trunc", "date_bin", "timezone", "date_add", "justify_interval", "to_char", "to_timestamp", "age", "isfinite", "make_date", "make_interval"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
		// Only the make_* constructors accept argument labels.
		if definition.OwnsLabels != strings.HasPrefix(name, "make_") {
			t.Fatalf("Lookup(%q).OwnsLabels = %v", name, definition.OwnsLabels)
		}
	}
	for _, name := range []string{"left", "trim", "split_part", "string_to_array", "string_to_table", "position", "md5", "unicode_assigned"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	// parse_ident and lower/upper sat before the shared gates and claimed
	// any spelling.
	for _, name := range []string{"parse_ident", "PARSE_IDENT", "Parse_Ident", "lower", "UPPER", "Lower"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	if definition, ok := Lookup("like_escape"); !ok || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
		t.Fatalf("Lookup(like_escape) = %v, %v", definition.Names, ok)
	}
	// The variadic string family keeps its chain predicate, which lowercases
	// rather than folds, ahead of the shared gates.
	for _, name := range []string{"concat", "Concat_WS", "QUOTE_IDENT", "pg_client_encoding"} {
		definition, ok := Lookup(name)
		if !ok || definition.Claims == nil || definition.SharedGates {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	if definition, ok := Lookup("to_number"); !ok || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
		t.Fatalf("Lookup(to_number) = %v, %v", definition.Names, ok)
	}
	// regexp_* checks its own labels before the shared gates.
	for _, name := range []string{"regexp_like", "regexp_replace", "regexp_split_to_table"} {
		definition, ok := Lookup(name)
		if !ok || !definition.ExactSpelling || definition.SharedGates || sqltype.RegexpFunctionKind(name) == 0 {
			t.Fatalf("Lookup(%q) = %v, %v", name, definition.Names, ok)
		}
	}
	// similar_to_escape is dispatched by call syntax, not by name.
	// Binary data functions sat in the final switch with exact spelling.
	for _, name := range []string{"convert", "convert_from", "convert_to", "encode", "decode", "substring", "substr", "crc32", "crc32c", "sha224", "sha256", "sha384", "sha512", "bit_count", "get_bit", "get_byte", "set_bit", "set_byte"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// Installed pgcrypto, fuzzystrmatch and unaccent calls sat before the
	// shared gates and matched every folded spelling; the installed lookup
	// owns exact resolution.
	for _, name := range []string{"digest", "HMAC", "crypt", "Gen_Salt", "encrypt", "decrypt", "encrypt_iv", "DECRYPT_IV", "gen_random_bytes", "gen_random_uuid", "fips_mode", "armor", "DEARMOR", "pgp_armor_headers", "pgp_sym_encrypt", "PGP_SYM_DECRYPT", "pgp_sym_encrypt_bytea", "PGP_SYM_DECRYPT_BYTEA",
		"pgp_pub_encrypt", "PGP_PUB_ENCRYPT_BYTEA", "Pgp_Pub_Decrypt", "pgp_pub_decrypt_bytea", "PGP_KEY_ID",
		"levenshtein", "Levenshtein_Less_Equal", "metaphone", "DMETAPHONE", "dmetaphone_alt", "soundex", "\u017foundex", "Difference",
		"unaccent", "UNACCENT", "daitch_mokotoff", "daitch_mo\u212aotoff"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates || definition.Claims != nil {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// random and the sleep functions sat in the final switch with exact
	// spelling behind the shared gates.
	for _, name := range []string{"random", "random_normal", "setseed", "pg_sleep", "pg_sleep_for", "pg_sleep_until"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || !definition.ExactSpelling || !definition.SharedGates || definition.OwnsLabels {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// The clock functions and intagg's installed routines sat before the
	// shared gates and matched every folded spelling.
	for _, name := range []string{"now", "NOW", "transaction_timestamp", "\u017ftatement_timestamp", "Clock_Timestamp", "timeofday",
		"int_array_enum", "INT_ARRAY_ENUM", "int_array_aggregate", "Int_Array_Aggregate"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates || definition.Claims != nil {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	// The ACL value, object ACL and access inquiry calls sat before the shared
	// gates and matched every folded spelling; each name reaches its own
	// family (pg_get_acl's branch preceded the access inquiries).
	for _, name := range []string{"acldefault", "ACLDEFAULT", "MakeAclItem", "aclexplode", "pg_get_acl", "Pg_Get_Acl", "pg_has_role", "PG_HAS_ROLE", "pg_ha\u017f_role", "row_security_active", "row_\u017fecurity_active", "has_table_privilege", "HAS_SEQUENCE_PRIVILEGE", "has_column_privilege", "has_any_column_privilege"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ExactSpelling || definition.SharedGates || definition.Claims != nil || !slices.ContainsFunc(definition.Names, func(n string) bool { return strings.EqualFold(n, name) }) {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	for _, name := range []string{"format_type", "oidvectortypes", "pg_basetype", "pg_typeof"} {
		definition, ok := Lookup(name)
		if !ok || definition.Bind == nil || definition.ProbeCall == nil || !definition.ExactSpelling || definition.SharedGates || definition.Claims != nil {
			t.Fatalf("Lookup(%q) = %+v, %v", name, definition.Names, ok)
		}
	}
	for _, name := range []string{"", "uuid_generate_v4x", "concat_w\u017f", "concatenate", "formats", "Format_Type", "OidVectorTypes", "PG_TYPEOF", "pg_base_types", "uuid_extract", "uuid_extract_versions", "UUIDv7", "uuidv1", "uuidv", "ABS", "Width_Bucket", "absolute", "unnest", "generate_subscripts", "array_agg", "array_cat_agg", "array", "range_agg",
		"JSON_OBJECT", "json_agg", "jsonb_object_agg", "json", "to_j\u017fon", "jsonb_populate_record\u017fet", "json_array", "jsonb_path_query_arrays",
		"Date_Trunc", "MAKE_DATE", "AGE", "ISFINITE", "overlaps", "TO_NUMBER",
		"RANDOM", "Random_Normal", "SETSEED", "randoms", "setseeds", "PG_SLEEP", "Pg_Sleep_For", "pg_sleep_untill", "sleep",
		"current_date", "current_timestamp", "localtimestamp", "clock", "timeofdays", "now_utc", "int_array", "int_array_enumerate", "int_agg_state", "int_agg_final_array", "query_int", "bqarr_in",
		"LIKE_ESCAPE", "REGEXP_MATCH", "regexp", "similar_to_escape", "similar_escape",
		"LEFT", "Trim", "String_To_Table", "JSONB_DELETE",
		"SUBSTRING", "Substr", "Encode", "sha1", "get_bits", "convert_to_text", "pg_size_bytes",
		"digests", "gen_random_bytea", "levenshtein_x", "metaphones", "soundex_code", "unaccent_init", "unaccent_lexize", "daitch",
		"aclitemin", "aclitemout", "aclcontains", "aclinsert", "acl", "pg_get_acl_x", "pg_get_acls", "pg_has_roles", "row_security"} {
		if definition, ok := Lookup(name); ok {
			t.Fatalf("Lookup(%q) claimed by %v", name, definition.Names)
		}
	}
}

func TestDefinitionsAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, definition := range definitions {
		if len(definition.Names) == 0 || definition.Bind == nil {
			t.Fatalf("incomplete definition %v", definition.Names)
		}
		if definition.OwnsLabels && !definition.SharedGates {
			t.Fatalf("definition %v owns labels without shared gates", definition.Names)
		}
		if definition.Claims != nil && definition.ExactSpelling {
			t.Fatalf("definition %v sets both Claims and ExactSpelling", definition.Names)
		}
		for _, name := range definition.Names {
			key := strings.ToLower(name)
			if name == "" || seen[key] {
				t.Fatalf("empty or duplicate name %q", name)
			}
			// The parser folds unquoted names, so an exact name is lowercase.
			if definition.ExactSpelling && name != key {
				t.Fatalf("exact name %q is not lowercase", name)
			}
			if definition.Claims != nil && (name != key || !definition.Claims(name)) {
				t.Fatalf("name %q is not lowercase or not claimed by its predicate", name)
			}
			seen[key] = true
		}
	}
}

func TestInstalledRegistryBindingFamilies(t *testing.T) {
	for _, family := range []struct {
		provider Extension
		names    string
	}{
		{UUIDOsspExtension, "uuid_generate_v4 uuid_nil uuid_ns_dns uuid_ns_url uuid_ns_oid uuid_ns_x500 uuid_generate_v1 uuid_generate_v1mc uuid_generate_v3 uuid_generate_v5"},
		{SSLInfoExtension, "ssl_is_used ssl_version ssl_cipher ssl_client_cert_present ssl_client_serial ssl_client_dn ssl_issuer_dn ssl_client_dn_field ssl_issuer_field ssl_extension_info"},
		{XML2Extension, "xml_valid xpath_string xpath_number xpath_bool xpath_table xpath_nodeset xpath_list"},
		{PgcryptoExtension, "digest hmac crypt gen_salt encrypt decrypt encrypt_iv decrypt_iv gen_random_bytes gen_random_uuid fips_mode armor dearmor pgp_armor_headers pgp_sym_encrypt pgp_sym_decrypt pgp_sym_encrypt_bytea pgp_sym_decrypt_bytea pgp_pub_encrypt pgp_pub_encrypt_bytea pgp_pub_decrypt pgp_pub_decrypt_bytea pgp_key_id"},
		{FuzzystrmatchExtension, "levenshtein levenshtein_less_equal metaphone dmetaphone dmetaphone_alt soundex difference daitch_mokotoff"},
		{UnaccentExtension, "unaccent"},
		{IntaggExtension, "int_array_aggregate int_array_enum"},
		{PgrowlocksExtension, "pgrowlocks"},
		{TablefuncExtension, "normal_rand connectby crosstab crosstab2 crosstab3 crosstab4"},
		{AmcheckExtension, "bt_index_check bt_index_parent_check gin_index_check verify_heapam"},
		{CubeExtension, "cube cube_dim cube_is_point cube_ll_coord cube_ur_coord cube_coord cube_coord_llur cube_subset cube_union cube_inter cube_enlarge cube_overlap cube_contains cube_contained cube_distance distance_taxicab distance_chebyshev"},
		{EarthdistanceExtension, "earth sec_to_gc gc_to_sec ll_to_earth latitude longitude geo_distance"},
		{PageinspectExtension, "brin_page_type brin_metapage_info brin_revmap_data brin_page_items bt_page_items fsm_page_contents gin_metapage_info gin_page_opaque_info gin_leafpage_items page_header page_checksum hash_page_type hash_page_stats hash_page_items hash_metapage_info heap_page_items heap_tuple_infomask_flags tuple_data_split heap_page_item_attrs"},
		{TcnExtension, "triggered_change_notification"},
		{AutoincExtension, "autoinc"},
		{PgstattupleExtension, "pgstatindex pgstathashindex pgstatginindex pgstattuple pgstattuple_approx pg_relpages"},
		{PgvisibilityExtension, "pg_visibility_map pg_visibility pg_visibility_map_summary"},
		{DblinkExtension, "dblink dblink_get_pkey dblink_build_sql_delete dblink_build_sql_insert dblink_build_sql_update"},
		{PgFreespaceExtension, "pg_freespace"},
		{PgPrewarmExtension, "pg_prewarm autoprewarm_start_worker autoprewarm_dump_now"},
		{PgBuffercacheExtension, "pg_buffercache_pages pg_buffercache_evict pg_buffercache_evict_relation pg_buffercache_evict_all pg_buffercache_summary pg_buffercache_usage_counts pg_buffercache_numa_pages"},
		{PgStatStatementsExtension, "pg_stat_statements pg_stat_statements_info pg_stat_statements_reset"},
	} {
		for name := range strings.FieldsSeq(family.names) {
			definition, ok := Lookup(name)
			if !ok || definition.Installed != family.provider {
				t.Fatalf("installed binding recipe %q: family %d, want %d", name, definition.Installed, family.provider)
			}
		}
	}
	autoprewarm := []string{"autoprewarm_start_worker", "autoprewarm_dump_now"}
	for _, name := range autoprewarm {
		definition, ok := Lookup(name)
		if !ok || !slices.Equal(definition.Names, autoprewarm) || definition.NamedCall != nil {
			t.Fatalf("autoprewarm registry row for %q is not the released zero-input pair", name)
		}
	}
	for _, name := range []string{"lower", "format", "json_populate_record", "pg_typeof"} {
		if definition, ok := Lookup(name); !ok || definition.Installed != 0 {
			t.Fatalf("ordinary family %q gained installed gateway dispatch", name)
		}
	}
	for _, name := range []string{
		"hstore", "populate_record", "hstore_from_record", "hstore_populate_record", "pg_stat_statements_1_12",
		"pg_armor", "pg_dearmor", "pgp_sym_encrypt_text", "pgp_sym_decrypt_text",
		"pgp_pub_encrypt_text", "pgp_pub_decrypt_text", "pgp_key_id_w",
	} {
		if _, ok := Lookup(name); ok {
			t.Fatalf("internal or specialized symbol %q exposed as a registry SQL alias", name)
		}
	}
}
