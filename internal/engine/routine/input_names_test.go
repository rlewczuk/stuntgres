package routine

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"testing"
)

func TestRoutineInputNameDeclarations(t *testing.T) {
	expected := map[ids.OID][]string{
		2307: {"target"},
		3775: {"target"},
		2022: {"pid", "datid", "pid", "usesysid", "application_name", "state", "query", "wait_event_type", "wait_event", "xact_start", "query_start", "backend_start", "state_change", "client_addr", "client_hostname", "client_port", "backend_xid", "backend_xmin", "backend_type", "ssl", "sslversion", "sslcipher", "sslbits", "ssl_client_dn", "ssl_client_serial", "ssl_issuer_dn", "gss_auth", "gss_princ", "gss_enc", "gss_delegation", "leader_pid", "query_id"},
		6386: {"backend_pid", "backend_type", "object", "context", "reads", "read_bytes", "read_time", "writes", "write_bytes", "write_time", "writebacks", "writeback_time", "extends", "extend_bytes", "extend_time", "hits", "evictions", "reuses", "fsyncs", "fsync_time", "stats_reset"},
		6313: {"backend_pid", "wal_records", "wal_fpi", "wal_bytes", "wal_buffers_full", "stats_reset"},
		6107: {"bid", "subxact_count", "subxact_overflowed"},
		2096: {"pid", "timeout"},
		3436: {"wait", "wait_seconds"},
		2172: {"label", "fast"},
		2739: {"wait_for_archive", "lsn", "labelfile", "spcmapfile"},
		3577: {"transactional", "prefix", "message", "flush"},
		3578: {"transactional", "prefix", "message", "flush"},
		2923: {"tbl", "nulls", "tableforest", "targetns"},
		2924: {"query", "nulls", "tableforest", "targetns"},
		2925: {"cursor", "count", "nulls", "tableforest", "targetns"},
		2926: {"tbl", "nulls", "tableforest", "targetns"},
		2927: {"query", "nulls", "tableforest", "targetns"},
		2928: {"cursor", "nulls", "tableforest", "targetns"},
		2929: {"tbl", "nulls", "tableforest", "targetns"},
		2930: {"query", "nulls", "tableforest", "targetns"},
		2933: {"schema", "nulls", "tableforest", "targetns"},
		2934: {"schema", "nulls", "tableforest", "targetns"},
		2935: {"schema", "nulls", "tableforest", "targetns"},
		2936: {"nulls", "tableforest", "targetns"},
		2937: {"nulls", "tableforest", "targetns"},
		2938: {"nulls", "tableforest", "targetns"},
		6363: {"kwargs"},
		6398: {"schemaname", "relname", "attname", "inherited"},
		6362: {"kwargs"},
		6397: {"schemaname", "relname"},
		1177: {"target", "path", "vars", "silent"},
		1179: {"target", "path", "vars", "silent"},
		1180: {"target", "path", "vars", "silent"},
		2023: {"target", "path", "vars", "silent"},
		2030: {"target", "path", "vars", "silent"},
		1268: {"str", "strict"},
		1686: {"word", "catcode", "barelabel", "catdesc", "baredesc"},
		1689: {"acl", "grantor", "grantee", "privilege_type", "is_grantable"},
		2282: {"name", "ident", "type", "level", "path", "total_bytes", "total_nblocks", "free_bytes", "free_chunks", "used_bytes"},
		2284: {"string", "pattern", "replacement"},
		2285: {"string", "pattern", "replacement", "flags"},
		2289: {"options_array", "option_name", "option_value"},
		2623: {"filename", "size", "access", "modification", "change", "creation", "isdir"},
		2763: {"string", "pattern"},
		2764: {"string", "pattern", "flags"},
		2765: {"string", "pattern"},
		2766: {"string", "pattern", "flags"},
		2767: {"string", "pattern"},
		2768: {"string", "pattern", "flags"},
		2850: {"lsn", "file_name", "file_offset"},
		3084: {"name", "source", "target", "path"},
		3197: {"key", "value"},
		3208: {"from_json", "key", "value"},
		3214: {"from_json", "field_name"},
		3215: {"from_json", "element_index"},
		3216: {"from_json", "element_index"},
		3217: {"from_json", "path_elems"},
		3343: {"from_json", "path_elems"},
		3219: {"from_json", "value"},
		3261: {"target", "strip_in_arrays"},
		3262: {"target", "strip_in_arrays"},
		3270: {"key", "value"},
		3305: {"jsonb_in", "path", "replacement", "create_if_missing"},
		3307: {"filename", "missing_ok", "size", "access", "modification", "change", "creation", "isdir"},
		3353: {"name", "size", "modification"},
		3354: {"name", "size", "modification"},
		3382: {"classid", "objid", "objsubid", "type", "object_names", "object_args"},
		3396: {"string", "pattern"},
		3397: {"string", "pattern", "flags"},
		3423: {"rootrelid", "relid", "parentrelid", "isleaf", "level"},
		3425: {"partitionid", "relid"},
		3427: {"mcv_list", "index", "values", "nulls", "frequency", "base_frequency"},
		3441: {"pg_control_version", "catalog_version_no", "system_identifier", "pg_control_last_modified"},
		3442: {"checkpoint_lsn", "redo_lsn", "redo_wal_file", "timeline_id", "prev_timeline_id", "full_page_writes", "next_xid", "next_oid", "next_multixact_id", "next_multi_offset", "oldest_xid", "oldest_xid_dbid", "oldest_active_xid", "oldest_multi_xid", "oldest_multi_dbid", "oldest_commit_ts_xid", "newest_commit_ts_xid", "checkpoint_time"},
		3443: {"min_recovery_end_lsn", "min_recovery_end_timeline", "backup_start_lsn", "backup_end_lsn", "end_of_backup_record_required"},
		3444: {"max_data_alignment", "database_block_size", "blocks_per_segment", "wal_block_size", "bytes_per_wal_segment", "max_identifier_length", "max_index_columns", "max_toast_chunk_size", "large_object_chunk_size", "float8_pass_by_value", "data_page_checksum_version", "default_char_signedness"},
		3461: {"year", "month", "mday", "hour", "min", "sec"},
		3462: {"year", "month", "mday", "hour", "min", "sec"},
		3463: {"year", "month", "mday", "hour", "min", "sec", "timezone"},
		3464: {"years", "months", "weeks", "days", "hours", "mins", "secs"},
		3465: {"from_json", "value"},
		3478: {"from_json", "field_name"},
		3538: {"value", "delimiter"},
		3545: {"value", "delimiter"},
		3566: {"classid", "objid", "objsubid", "original", "normal", "is_temporary", "object_type", "schema_name", "object_name", "object_identity", "address_names", "address_args"},
		3579: {"jsonb_in", "path", "replacement", "insert_after"},
		3583: {"xid", "timestamp", "roident"},
		3689: {"query", "word", "ndoc", "nentry"},
		3690: {"query", "weights", "word", "ndoc", "nentry"},
		3713: {"parser_oid", "tokid", "alias", "description"},
		3714: {"parser_name", "tokid", "alias", "description"},
		3715: {"parser_oid", "txt", "tokid", "token"},
		3716: {"parser_name", "txt", "tokid", "token"},
		3779: {"slot_name", "immediately_reserve", "temporary", "slot_name", "lsn"},
		3786: {"slot_name", "plugin", "temporary", "twophase", "failover", "slot_name", "lsn"},
		4221: {"src_slot_name", "dst_slot_name", "slot_name", "lsn"},
		4220: {"src_slot_name", "dst_slot_name", "temporary", "slot_name", "lsn"},
		4224: {"src_slot_name", "dst_slot_name", "slot_name", "lsn"},
		4223: {"src_slot_name", "dst_slot_name", "temporary", "slot_name", "lsn"},
		4222: {"src_slot_name", "dst_slot_name", "temporary", "plugin", "slot_name", "lsn"},
		3878: {"slot_name", "upto_lsn", "slot_name", "end_lsn"},
		3782: {"slot_name", "upto_lsn", "upto_nchanges", "options", "lsn", "xid", "data"},
		3783: {"slot_name", "upto_lsn", "upto_nchanges", "options", "lsn", "xid", "data"},
		3784: {"slot_name", "upto_lsn", "upto_nchanges", "options", "lsn", "xid", "data"},
		3785: {"slot_name", "upto_lsn", "upto_nchanges", "options", "lsn", "xid", "data"},
		3819: {"multixid", "xid", "mode"},
		3839: {"classid", "objid", "objsubid", "type", "schema", "name", "identity"},
		3846: {"year", "month", "day"},
		3847: {"hour", "min", "sec"},
		3932: {"from_json", "key", "value"},
		3940: {"from_json", "path_elems"},
		3947: {"from_json", "field_name"},
		3948: {"from_json", "field_name"},
		3949: {"from_json", "element_index"},
		3950: {"from_json", "element_index"},
		3951: {"from_json", "path_elems"},
		3953: {"from_json", "path_elems"},
		3954: {"type", "object_names", "object_args", "classid", "objid", "objsubid"},
		3955: {"from_json", "value"},
		3958: {"from_json", "key", "value"},
		3959: {"from_json", "key", "value"},
		3960: {"base", "from_json", "use_json_as_text"},
		3961: {"base", "from_json", "use_json_as_text"},
		3969: {"from_json", "value"},
		4005: {"target", "path", "vars", "silent"},
		4006: {"target", "path", "vars", "silent"},
		4007: {"target", "path", "vars", "silent"},
		4008: {"target", "path", "vars", "silent"},
		4009: {"target", "path", "vars", "silent"},
		4568: {"classid", "objid", "objsubid", "command_tag", "object_type", "schema_name", "object_identity", "in_extension", "command"},
		5029: {"name", "size", "modification"},
		5030: {"tablespace", "name", "size", "modification"},
		5031: {"name", "size", "modification"},
		5054: {"jsonb_in", "path", "replacement", "create_if_missing", "null_value_treatment"},
		6159: {"fktable", "fkcols", "pktable", "pkcols", "is_array", "is_opt"},
		6168: {"xid", "timestamp", "roident"},
		6183: {"config", "document", "alias", "description", "token", "dictionaries", "dictionary", "lexemes"},
		6184: {"document", "alias", "description", "token", "dictionaries", "dictionary", "lexemes"},
		6211: {"value", "type_name", "message", "detail", "hint", "sql_error_code"},
		6212: {"mean", "stddev"},
		6213: {"file_name", "segment_number", "timeline_id"},
		6224: {"rm_id", "rm_name", "rm_builtin"},
		6321: {"tli", "start_lsn", "end_lsn"},
		6322: {"tli", "start_lsn", "end_lsn", "relfilenode", "reltablespace", "reldatabase", "relforknumber", "relblocknumber", "is_limit_block"},
		6323: {"summarized_tli", "summarized_lsn", "pending_lsn", "summarizer_pid"},
		6251: {"string", "pattern", "replacement", "start", "N", "flags"},
		6252: {"string", "pattern", "replacement", "start", "N"},
		6253: {"string", "pattern", "replacement", "start"},
		6254: {"string", "pattern"},
		6255: {"string", "pattern", "start"},
		6256: {"string", "pattern", "start", "flags"},
		6257: {"string", "pattern"},
		6258: {"string", "pattern", "start"},
		6259: {"string", "pattern", "start", "N"},
		6260: {"string", "pattern", "start", "N", "endoption"},
		6261: {"string", "pattern", "start", "N", "endoption", "flags"},
		6262: {"string", "pattern", "start", "N", "endoption", "flags", "subexpr"},
		6263: {"string", "pattern"},
		6264: {"string", "pattern", "flags"},
		6265: {"string", "pattern"},
		6266: {"string", "pattern", "start"},
		6267: {"string", "pattern", "start", "N"},
		6268: {"string", "pattern", "start", "N", "flags"},
		6269: {"string", "pattern", "start", "N", "flags", "subexpr"},
		6270: {"name", "size", "modification"},
		6271: {"name", "size", "modification"},
		6272: {"slot_name", "name", "size", "modification"},
		6280: {"key", "value"},
		6281: {"key", "value"},
		6282: {"key", "value"},
		6288: {"key", "value"},
		6289: {"key", "value"},
		6290: {"key", "value"},
		6339: {"min", "max"},
		6340: {"min", "max"},
		6341: {"min", "max"},
		6353: {"module_name", "version", "file_name"},
		6385: {"classid", "objid", "objsubid"},
		6389: {"array", "descending"},
		6390: {"array", "descending", "nulls_first"},
		6400: {"name", "size", "modification"},
		6430: {"shift"},
		4566: {"oid"},
		6119: {"pubname", "pubid", "relid", "attrs", "qual"},

		// Installed information-schema declarations are separate from pg_proc.dat.
		13230: {"", "x", "n"},
	}
	seen := 0
	for _, d := range BuiltinProcedures(authorization.PrincipalRef{}) {
		want, named := expected[d.Address().ObjectID]
		if !named {
			if d.InputNames != nil || d.OutputDeclaration() != nil {
				t.Fatal("unexpected named declaration", d.Address())
			}
			continue
		}
		seen++
		if outputs := d.OutputDeclaration(); outputs != nil {
			if d.InputNames != nil || outputs.Inputs()+outputs.Len() != len(want) {
				t.Fatal("duplicate name owner", d.Address())
			}
			for i, name := range want {
				if outputs.Name(i) != name {
					t.Fatal("fixed name", d.Address(), i)
				}
			}
		} else {
			if d.InputNames.Len() != len(want) {
				t.Fatal("input name width", d.Address())
			}
			for i, name := range want {
				if d.InputNames.At(i) != name {
					t.Fatal("input name", d.Address(), i)
				}
			}
		}
	}
	if seen != len(expected) {
		t.Fatal("incomplete named declaration inventory", seen)
	}
}

func TestRoutineInputNameOwnership(t *testing.T) {
	procedures := BuiltinProcedures(authorization.PrincipalRef{})
	again := BuiltinProcedures(authorization.PrincipalRef{})
	for i, d := range procedures {
		if d.InputNames != again[i].InputNames {
			t.Fatal("per-engine name allocation", d.Address())
		}
		if d.LiteralDefaults != again[i].LiteralDefaults {
			t.Fatal("per-engine recipe allocation", d.Address())
		}
	}
}
