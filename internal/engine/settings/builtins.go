package settings

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/sqltype/pgencoding18"
)

var applicationName = Definition{
	Name: "application_name", Type: String,
	Category:    "Reporting and Logging / What to Log",
	Description: "Sets the application name to be reported in statistics and logs.",
	Normalize:   normalizeApplicationName,
	Flags:       flagNotInSample,
}
var builtins = []Definition{
	applicationName,
	{Name: "is_superuser", Type: Boolean, Access: ReadOnly, BootDefault: "off", Category: "Preset Options", Description: "Shows whether the current user is a superuser.", Flags: flagNoResetAll | flagNoShowAll | flagNotInSample},
	{Name: "deadlock_timeout", Type: Integer, Access: Privileged, Unit: Milliseconds, IntegerMin: 1, IntegerMax: math.MaxInt32, BootDefault: "1000", Category: "Lock Management", Description: "Sets the time to wait on a lock before checking for deadlock."},
	{Name: "max_locks_per_transaction", Type: Integer, Access: StartupOnly, IntegerMin: 10, IntegerMax: math.MaxInt32, BootDefault: "64", Category: "Lock Management", Description: "Sets the maximum number of locks per transaction.", ExtraDescription: `The shared lock table is sized on the assumption that at most "max_locks_per_transaction" objects per server process or prepared transaction will need to be locked at any one time.`},
	{Name: "max_pred_locks_per_page", Type: Integer, Access: Sighup, IntegerMax: math.MaxInt32, BootDefault: "2", Category: "Lock Management", Description: "Sets the maximum number of predicate-locked tuples per page.", ExtraDescription: "If more than this number of tuples on the same page are locked by a connection, those locks are replaced by a page-level lock."},
	{Name: "max_pred_locks_per_relation", Type: Integer, Access: Sighup, IntegerMin: math.MinInt32, IntegerMax: math.MaxInt32, BootDefault: "-2", Category: "Lock Management", Description: "Sets the maximum number of predicate-locked pages and tuples per relation.", ExtraDescription: "If more than this total of pages and tuples in the same relation are locked by a connection, those locks are replaced by a relation-level lock."},
	{Name: "max_pred_locks_per_transaction", Type: Integer, Access: StartupOnly, IntegerMin: 10, IntegerMax: math.MaxInt32, BootDefault: "64", Category: "Lock Management", Description: "Sets the maximum number of predicate locks per transaction.", ExtraDescription: `The shared predicate lock table is sized on the assumption that at most "max_pred_locks_per_transaction" objects per server process or prepared transaction will need to be locked at any one time.`},
	{Name: "config_file", Type: String, Access: StartupOnly, BootDefaultNull: true, ReadRestricted: true, NativeStartup: &StartupDefault{Value: "/stuntgres/simulated/postgresql.conf"}, Category: "File Locations", Description: "Sets the server's main configuration file."},
	{Name: "data_directory", Type: String, Access: StartupOnly, BootDefaultNull: true, ReadRestricted: true, NativeStartup: &StartupDefault{Value: "/stuntgres/simulated/data"}, Category: "File Locations", Description: "Sets the server's data directory."},
	{Name: "external_pid_file", Type: String, Access: StartupOnly, BootDefaultNull: true, ReadRestricted: true, NativeStartup: &StartupDefault{ResetNull: true}, Category: "File Locations", Description: "Writes the postmaster PID to the specified file."},
	{Name: "hba_file", Type: String, Access: StartupOnly, BootDefaultNull: true, ReadRestricted: true, NativeStartup: &StartupDefault{Value: "/stuntgres/simulated/pg_hba.conf"}, Category: "File Locations", Description: `Sets the server's "hba" configuration file.`},
	{Name: "ident_file", Type: String, Access: StartupOnly, BootDefaultNull: true, ReadRestricted: true, NativeStartup: &StartupDefault{Value: "/stuntgres/simulated/pg_ident.conf"}, Category: "File Locations", Description: `Sets the server's "ident" configuration file.`},
	{Name: "authentication_timeout", Type: Integer, Access: Sighup, Unit: seconds, IntegerMin: 1, IntegerMax: 600, BootDefault: "60", Category: "Connections and Authentication / Authentication", Description: "Sets the maximum allowed time to complete client authentication."},
	{Name: "bonjour", Type: Boolean, Access: StartupOnly, BootDefault: "off", Category: "Connections and Authentication / Connection Settings", Description: "Enables advertising the server via Bonjour."},
	{Name: "bonjour_name", Type: String, Access: StartupOnly, Category: "Connections and Authentication / Connection Settings", Description: "Sets the Bonjour service name.", ExtraDescription: "An empty string means use the computer name."},
	{Name: "client_connection_check_interval", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Connections and Authentication / TCP Settings", Description: "Sets the time interval between checks for disconnection while running queries.", ExtraDescription: "0 disables connection checks."},
	{Name: "gss_accept_delegation", Type: Boolean, Access: Sighup, BootDefault: "off", Category: "Connections and Authentication / Authentication", Description: "Sets whether GSSAPI delegation should be accepted from the client."},
	{Name: "krb_caseins_users", Type: Boolean, Access: Sighup, BootDefault: "off", Category: "Connections and Authentication / Authentication", Description: "Sets whether Kerberos and GSSAPI user names should be treated as case-insensitive."},
	{Name: "krb_server_keyfile", Type: String, Access: Sighup, ReadRestricted: true, BootDefault: "FILE:/etc/krb5.keytab", Category: "Connections and Authentication / Authentication", Description: "Sets the location of the Kerberos server key file."},
	{Name: "listen_addresses", Type: String, Access: StartupOnly, BootDefault: "localhost", Category: "Connections and Authentication / Connection Settings", Description: "Sets the host name or IP address(es) to listen to."},
	{Name: "max_connections", Type: Integer, Access: StartupOnly, IntegerMin: 1, IntegerMax: 262143, BootDefault: "100", Category: "Connections and Authentication / Connection Settings", Description: "Sets the maximum number of concurrent connections."},
	{Name: "md5_password_warnings", Type: Boolean, BootDefault: "on", Category: "Connections and Authentication / Authentication", Description: "Enables deprecation warnings for MD5 passwords."},
	{Name: "oauth_validator_libraries", Type: String, Access: Sighup, ReadRestricted: true, Category: "Connections and Authentication / Authentication", Description: "Lists libraries that may be called to validate OAuth v2 bearer tokens."},
	{Name: "password_encryption", Type: Enum, BootDefault: "scram-sha-256", EnumValues: []string{"md5", "scram-sha-256"}, Category: "Connections and Authentication / Authentication", Description: "Chooses the algorithm for encrypting passwords."},
	{Name: "port", Type: Integer, Access: StartupOnly, IntegerMin: 1, IntegerMax: 65535, BootDefault: "5432", Category: "Connections and Authentication / Connection Settings", Description: "Sets the TCP port the server listens on."},
	{Name: "reserved_connections", Type: Integer, Access: StartupOnly, IntegerMax: 262143, BootDefault: "0", Category: "Connections and Authentication / Connection Settings", Description: "Sets the number of connection slots reserved for roles with privileges of pg_use_reserved_connections."},
	{Name: "scram_iterations", Type: Integer, IntegerMin: 1, IntegerMax: math.MaxInt32, BootDefault: "4096", Category: "Connections and Authentication / Authentication", Description: "Sets the iteration count for SCRAM secret generation."},
	{Name: "ssl", Type: Boolean, Access: Sighup, BootDefault: "off", Category: "Connections and Authentication / SSL", Description: "Enables SSL connections."},
	{Name: "ssl_ca_file", Type: String, Access: Sighup, Category: "Connections and Authentication / SSL", Description: "Location of the SSL certificate authority file."},
	{Name: "ssl_cert_file", Type: String, Access: Sighup, BootDefault: "server.crt", Category: "Connections and Authentication / SSL", Description: "Location of the SSL server certificate file."},
	{Name: "ssl_ciphers", Type: String, Access: Sighup, ReadRestricted: true, BootDefault: "HIGH:MEDIUM:+3DES:!aNULL", Category: "Connections and Authentication / SSL", Description: "Sets the list of allowed TLSv1.2 (and lower) ciphers."},
	{Name: "ssl_crl_dir", Type: String, Access: Sighup, Category: "Connections and Authentication / SSL", Description: "Location of the SSL certificate revocation list directory."},
	{Name: "ssl_crl_file", Type: String, Access: Sighup, Category: "Connections and Authentication / SSL", Description: "Location of the SSL certificate revocation list file."},
	{Name: "ssl_dh_params_file", Type: String, Access: Sighup, ReadRestricted: true, Category: "Connections and Authentication / SSL", Description: "Location of the SSL DH parameters file.", ExtraDescription: "An empty string means use compiled-in default parameters."},
	{Name: "ssl_groups", Type: String, Access: Sighup, ReadRestricted: true, BootDefault: "X25519:prime256v1", Category: "Connections and Authentication / SSL", Description: "Sets the group(s) to use for Diffie-Hellman key exchange.", ExtraDescription: "Multiple groups can be specified using a colon-separated list."},
	{Name: "ssl_key_file", Type: String, Access: Sighup, BootDefault: "server.key", Category: "Connections and Authentication / SSL", Description: "Location of the SSL server private key file."},
	{Name: "ssl_max_protocol_version", Type: Enum, Access: Sighup, ReadRestricted: true, EnumValues: []string{"", "TLSv1", "TLSv1.1", "TLSv1.2", "TLSv1.3"}, Category: "Connections and Authentication / SSL", Description: "Sets the maximum SSL/TLS protocol version to use."},
	{Name: "ssl_min_protocol_version", Type: Enum, Access: Sighup, ReadRestricted: true, BootDefault: "TLSv1.2", EnumValues: []string{"TLSv1", "TLSv1.1", "TLSv1.2", "TLSv1.3"}, Category: "Connections and Authentication / SSL", Description: "Sets the minimum SSL/TLS protocol version to use."},
	{Name: "ssl_passphrase_command", Type: String, Access: Sighup, ReadRestricted: true, Category: "Connections and Authentication / SSL", Description: "Command to obtain passphrases for SSL.", ExtraDescription: "An empty string means use the built-in prompting mechanism."},
	{Name: "ssl_passphrase_command_supports_reload", Type: Boolean, Access: Sighup, BootDefault: "off", Category: "Connections and Authentication / SSL", Description: `Controls whether "ssl_passphrase_command" is called during server reload.`},
	{Name: "ssl_prefer_server_ciphers", Type: Boolean, Access: Sighup, BootDefault: "on", Category: "Connections and Authentication / SSL", Description: "Give priority to server ciphersuite order."},
	{Name: "ssl_tls13_ciphers", Type: String, Access: Sighup, ReadRestricted: true, Category: "Connections and Authentication / SSL", Description: "Sets the list of allowed TLSv1.3 cipher suites.", ExtraDescription: "An empty string means use the default cipher suites."},
	{Name: "superuser_reserved_connections", Type: Integer, Access: StartupOnly, IntegerMax: 262143, BootDefault: "3", Category: "Connections and Authentication / Connection Settings", Description: "Sets the number of connection slots reserved for superusers."},
	{Name: "tcp_keepalives_count", Type: Integer, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Connections and Authentication / TCP Settings", Description: "Maximum number of TCP keepalive retransmits.", ExtraDescription: "Number of consecutive keepalive retransmits that can be lost before a connection is considered dead. 0 means use the system default."},
	{Name: "tcp_keepalives_idle", Type: Integer, Unit: seconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Connections and Authentication / TCP Settings", Description: "Time between issuing TCP keepalives.", ExtraDescription: "0 means use the system default."},
	{Name: "tcp_keepalives_interval", Type: Integer, Unit: seconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Connections and Authentication / TCP Settings", Description: "Time between TCP keepalive retransmits.", ExtraDescription: "0 means use the system default."},
	{Name: "tcp_user_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Connections and Authentication / TCP Settings", Description: "TCP user timeout.", ExtraDescription: "0 means use the system default."},
	{Name: "unix_socket_directories", Type: String, Access: StartupOnly, ReadRestricted: true, BootDefault: "/tmp", Category: "Connections and Authentication / Connection Settings", Description: "Sets the directories where Unix-domain sockets will be created."},
	{Name: "unix_socket_group", Type: String, Access: StartupOnly, Category: "Connections and Authentication / Connection Settings", Description: "Sets the owning group of the Unix-domain socket.", ExtraDescription: "The owning user of the socket is always the user that starts the server. An empty string means use the user's default group."},
	{Name: "unix_socket_permissions", Type: Integer, Access: StartupOnly, IntegerMax: 511, BootDefault: "511", Category: "Connections and Authentication / Connection Settings", Description: "Sets the access permissions of the Unix-domain socket.", ExtraDescription: "Unix-domain sockets use the usual Unix file system permission set. The parameter value is expected to be a numeric mode specification in the form accepted by the chmod and umask system calls. (To use the customary octal format the number must start with a 0 (zero).)"},
	{Name: "row_security", Type: Boolean, BootDefault: "on", Category: "Client Connection Defaults / Statement Behavior", Description: "Enables row security.", ExtraDescription: "When enabled, row security will be applied to all users."},
	{Name: "plpgsql.check_asserts", Type: Boolean, BootDefault: "on", Category: "Customized Options", Description: "Perform checks given in ASSERT statements."},
	{Name: "track_commit_timestamp", Type: Boolean, Access: StartupOnly, BootDefault: "off", Category: "Replication / Sending Servers", Description: "Collects transaction commit time."},
	{Name: "stats_fetch_consistency", Type: Enum, BootDefault: "cache", EnumValues: []string{"none", "cache", "snapshot"}, Category: "Statistics / Cumulative Query and Index Statistics", Description: "Sets the consistency of accesses to statistics data."},
	{Name: "track_activities", Type: Boolean, Access: Privileged, BootDefault: "on", Category: "Statistics / Cumulative Query and Index Statistics", Description: "Collects information about executing commands."},
	{Name: "track_counts", Type: Boolean, Access: Privileged, BootDefault: "on", Category: "Statistics / Cumulative Query and Index Statistics", Description: "Collects statistics on database activity."},
	{Name: "track_functions", Type: Enum, Access: Privileged, BootDefault: "none", EnumValues: []string{"none", "pl", "all"}, Category: "Statistics / Cumulative Query and Index Statistics", Description: "Collects function-level statistics on database activity."},
	{Name: "track_io_timing", Type: Boolean, Access: Privileged, BootDefault: "off", Category: "Statistics / Cumulative Query and Index Statistics", Description: "Collects timing statistics for database I/O activity."},
	{Name: "track_wal_io_timing", Type: Boolean, Access: Privileged, BootDefault: "off", Category: "Statistics / Cumulative Query and Index Statistics", Description: "Collects timing statistics for WAL I/O activity."},
	{Name: "default_transaction_isolation", Type: Enum, BootDefault: "read committed", EnumValues: []string{"serializable", "repeatable read", "read committed", "read uncommitted"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the transaction isolation level of each new transaction."},
	{Name: "transaction_isolation", Type: Enum, BootDefault: "read committed", EnumValues: []string{"serializable", "repeatable read", "read committed", "read uncommitted"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the current transaction's isolation level.", Flags: flagNoReset | flagNoResetAll | flagNotInSample},
	{Name: "default_transaction_read_only", Type: Boolean, BootDefault: "off", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the default read-only status of new transactions."},
	{Name: "transaction_read_only", Type: Boolean, BootDefault: "off", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the current transaction's read-only status.", Flags: flagNoReset | flagNoResetAll | flagNotInSample},
	{Name: "default_transaction_deferrable", Type: Boolean, BootDefault: "off", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the default deferrable status of new transactions."},
	{Name: "transaction_deferrable", Type: Boolean, BootDefault: "off", Category: "Client Connection Defaults / Statement Behavior", Description: "Whether to defer a read-only serializable transaction until it can be executed with no possible serialization failures.", Flags: flagNoReset | flagNoResetAll | flagNotInSample},
	{Name: "bytea_output", Type: Enum, BootDefault: "hex", EnumValues: []string{"escape", "hex"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the output format for bytea."},
	{Name: "timezone", Type: String, BootDefault: "GMT", NativeStartup: &StartupDefault{Value: "UTC"}, Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the time zone for displaying and interpreting time stamps."},
	{Name: "datestyle", Type: String, BootDefault: "ISO, MDY", Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the display format for date and time values.", ExtraDescription: "Also controls interpretation of ambiguous date inputs."},
	{Name: "intervalstyle", Type: Enum, BootDefault: "postgres", EnumValues: []string{"postgres", "postgres_verbose", "sql_standard", "iso_8601"}, Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the display format for interval values."},
	{Name: "timezone_abbreviations", Type: String, BootDefaultNull: true, NativeStartup: &StartupDefault{Value: "Default"}, Category: "Client Connection Defaults / Locale and Formatting", Description: "Selects a file of time zone abbreviations."},
	ClientMinMessages,
	{Name: "client_encoding", Type: String, BootDefault: "SQL_ASCII", NativeStartup: &StartupDefault{Value: "UTF8"}, Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the client's character set encoding.", Normalize: normalizeClientEncoding},
	{Name: "lc_messages", Type: String, Access: Privileged, NativeStartup: &StartupDefault{Value: "C"}, Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the language in which messages are displayed.", ExtraDescription: "An empty string means use the operating system setting.", Normalize: normalizeLCMessages},
	{Name: "lc_monetary", Type: String, BootDefault: "C", Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the locale for formatting monetary amounts.", ExtraDescription: "An empty string means use the operating system setting.", Normalize: normalizeLCMonetary},
	{Name: "lc_numeric", Type: String, BootDefault: "C", Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the locale for formatting numbers.", ExtraDescription: "An empty string means use the operating system setting.", Normalize: normalizeLCNumeric},
	{Name: "lc_time", Type: String, BootDefault: "C", Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the locale for formatting date and time values.", ExtraDescription: "An empty string means use the operating system setting.", Normalize: normalizeLCTime},
	icuValidationLevel,
	{Name: "extra_float_digits", Type: Integer, BootDefault: "1", IntegerMin: -15, IntegerMax: 3, Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets the number of digits displayed for floating-point values.", ExtraDescription: "This affects real, double precision, and geometric data types. A zero or negative parameter value is added to the standard number of digits (FLT_DIG or DBL_DIG as appropriate). Any value greater than zero selects precise output mode."},
	{Name: "search_path", Type: String, BootDefault: `"$user", public`, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the schema search order for names that are not schema-qualified.", Flags: flagExplain},
	{Name: "log_statement_stats", Type: Boolean, Access: Privileged, BootDefault: "off", Category: "Statistics / Monitoring", Description: "Writes cumulative performance statistics to the server log."},
	{Name: "allow_alter_system", Type: Boolean, Access: Sighup, BootDefault: "on", Category: "Version and Platform Compatibility / Other Platforms and Clients", Description: "Allows running the ALTER SYSTEM command.", ExtraDescription: "Can be set to off for environments where global configuration changes should be made using a different method."},
	{Name: "array_nulls", Type: Boolean, BootDefault: "on", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Enables input of NULL elements in arrays.", ExtraDescription: "When turned on, unquoted NULL in an array input value means a null value; otherwise it is taken literally."},
	{Name: "backslash_quote", Type: Enum, BootDefault: "safe_encoding", EnumValues: []string{"safe_encoding", "on", "off"}, Normalize: normalizeBackslashQuote, Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: `Sets whether "\'" is allowed in string literals.`},
	{Name: "default_with_oids", Type: Boolean, BootDefault: "off", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Create new tables with OIDs by default.", Flags: flagNoShowAll | flagNotInSample},
	{Name: "escape_string_warning", Type: Boolean, BootDefault: "on", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Warn about backslash escapes in ordinary string literals."},
	{Name: "lo_compat_privileges", Type: Boolean, Access: Privileged, BootDefault: "off", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Enables backward compatibility mode for privilege checks on large objects.", ExtraDescription: "Skips privilege checks when reading or modifying large objects, for compatibility with PostgreSQL releases prior to 9.0."},
	{Name: "synchronize_seqscans", Type: Boolean, BootDefault: "on", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Enables synchronized sequential scans."},
	{Name: "transform_null_equals", Type: Boolean, BootDefault: "off", Category: "Version and Platform Compatibility / Other Platforms and Clients", Description: `Treats "expr=NULL" as "expr IS NULL".`, ExtraDescription: "When turned on, expressions of the form expr = NULL (or NULL = expr) are treated as expr IS NULL, that is, they return true if expr evaluates to the null value, and false otherwise. The correct behavior of expr = NULL is to always return null (unknown)."},
	{Name: "standard_conforming_strings", Type: Boolean, BootDefault: "on", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "Causes '...' strings to treat backslashes literally."},
	{Name: "quote_all_identifiers", Type: Boolean, BootDefault: "off", Category: "Version and Platform Compatibility / Previous PostgreSQL Versions", Description: "When generating SQL fragments, quote all identifiers."},
	{Name: "statement_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum allowed duration of any statement.", ExtraDescription: "0 disables the timeout."},
	{Name: "lock_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum allowed duration of any wait for a lock.", ExtraDescription: "0 disables the timeout."},
	{Name: "max_parallel_workers_per_gather", Type: Integer, IntegerMax: 1024, BootDefault: "2", Category: "Resource Usage / Worker Processes", Description: "Sets the maximum number of parallel processes per executor node.", Flags: flagExplain},
	{Name: "transaction_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum allowed duration of any transaction within a session (not a prepared transaction).", ExtraDescription: "0 disables the timeout."},
	{Name: "idle_in_transaction_session_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum allowed idle time between queries, when in a transaction.", ExtraDescription: "0 disables the timeout."},
	{Name: "idle_session_timeout", Type: Integer, Unit: Milliseconds, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum allowed idle time between queries, when not in a transaction.", ExtraDescription: "0 disables the timeout."},
	{Name: "check_function_bodies", Type: Boolean, BootDefault: "on", Category: "Client Connection Defaults / Statement Behavior", Description: "Check routine bodies during CREATE FUNCTION and CREATE PROCEDURE."},
	{Name: "createrole_self_grant", Type: String, Normalize: normalizeCreateroleSelfGrant, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets whether a CREATEROLE user automatically grants the role to themselves, and with which options.", ExtraDescription: "An empty string disables automatic self grants."},
	{Name: "default_table_access_method", Type: String, BootDefault: "heap", Normalize: NormalizeCatalogName, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the default table access method for new tables."},
	{Name: "default_tablespace", Type: String, Normalize: NormalizeCatalogName, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the default tablespace to create tables and indexes in.", ExtraDescription: "An empty string means use the database's default tablespace."},
	{Name: "default_text_search_config", Type: String, BootDefault: "pg_catalog.simple", Category: "Client Connection Defaults / Locale and Formatting", Description: "Sets default text search configuration."},
	{Name: "default_toast_compression", Type: Enum, BootDefault: "pglz", EnumValues: []string{"pglz", "lz4"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the default compression method for compressible values."},
	{Name: "dynamic_library_path", Type: String, Access: Privileged, ReadRestricted: true, BootDefault: "$libdir", Category: "Client Connection Defaults / Other Defaults", Description: "Sets the path for dynamically loadable modules.", ExtraDescription: "If a dynamically loadable module needs to be opened and the specified name does not have a directory component (i.e., the name does not contain a slash), the system will search this path for the specified file."},
	{Name: "event_triggers", Type: Boolean, Access: Privileged, BootDefault: "on", Category: "Client Connection Defaults / Statement Behavior", Description: "Enables event triggers.", ExtraDescription: "When enabled, event triggers will fire for all applicable statements."},
	{Name: "extension_control_path", Type: String, Access: Privileged, ReadRestricted: true, BootDefault: "$system", Category: "Client Connection Defaults / Other Defaults", Description: "Sets the path for extension control files.", ExtraDescription: "The remaining extension script and secondary control files are then loaded from the same directory where the primary control file was found."},
	{Name: "gin_fuzzy_search_limit", Type: Integer, IntegerMax: math.MaxInt32, BootDefault: "0", Category: "Client Connection Defaults / Other Defaults", Description: "Sets the maximum allowed result for exact search by GIN.", ExtraDescription: "0 means no limit."},
	{Name: "gin_pending_list_limit", Type: Integer, Unit: kilobytes, IntegerMin: 64, IntegerMax: math.MaxInt32, BootDefault: "4096", Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the maximum size of the pending list for GIN index."},
	{Name: "jit_provider", Type: String, Access: StartupOnly, ReadRestricted: true, BootDefault: "llvmjit", Category: "Client Connection Defaults / Shared Library Preloading", Description: "JIT provider to use."},
	{Name: "local_preload_libraries", Type: String, Category: "Client Connection Defaults / Shared Library Preloading", Description: "Lists unprivileged shared libraries to preload into each backend."},
	{Name: "restrict_nonsystem_relation_kind", Type: String, Normalize: normalizeRestrictedRelationKind, Category: "Client Connection Defaults / Statement Behavior", Description: "Prohibits access to non-system relations of specified kinds.", Flags: flagNotInSample},
	{Name: "session_preload_libraries", Type: String, Access: Privileged, ReadRestricted: true, Category: "Client Connection Defaults / Shared Library Preloading", Description: "Lists shared libraries to preload into each backend."},
	{Name: "session_replication_role", Type: Enum, Access: Privileged, BootDefault: "origin", EnumValues: []string{"origin", "replica", "local"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the session's behavior for triggers and rewrite rules."},
	{Name: "shared_preload_libraries", Type: String, Access: StartupOnly, ReadRestricted: true, Category: "Client Connection Defaults / Shared Library Preloading", Description: "Lists shared libraries to preload into server."},
	{Name: "temp_tablespaces", Type: String, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets the tablespace(s) to use for temporary tables and sort files.", ExtraDescription: "An empty string means use the database's default tablespace."},
	{Name: "xmlbinary", Type: Enum, BootDefault: "base64", EnumValues: []string{"base64", "hex"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets how binary values are to be encoded in XML."},
	{Name: "xmloption", Type: Enum, BootDefault: "content", EnumValues: []string{"content", "document"}, Category: "Client Connection Defaults / Statement Behavior", Description: "Sets whether XML data in implicit parsing and serialization operations is to be considered as documents or content fragments."},
}

func normalizeApplicationName(value string) (string, *sqlstate.Error, error) {
	if !utf8.ValidString(value) {
		return "", nil, errors.New("stuntgres: invalid UTF-8 setting")
	}
	return applicationNameValue(value)
}

// StartupApplicationName admits the original pre-converter bytes. The database
// is UTF8 already: NAME clipping uses its mblen rule, not validation or decoding
// with the requested client encoding. The returned value must not be reparsed.
func StartupApplicationName(value string) (Value, *sqlstate.Error, error) {
	if strings.IndexByte(value, 0) >= 0 {
		return Value{}, nil, errors.New("stuntgres: NUL startup application name")
	}
	text, notice, err := applicationNameValue(value)
	return Value{Text: text}, notice, err
}

func applicationNameValue(value string) (string, *sqlstate.Error, error) {
	var notice *sqlstate.Error
	if len(value) > 63 {
		n := 0
		for n < len(value) {
			width := pgencoding18.Length(6, value[n:])
			if n+width > 63 {
				break
			}
			n += width
		}
		notice = &sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "42622", Message: fmt.Sprintf(`identifier "%s" will be truncated to "%s"`, value, value[:n])}
		value = value[:n]
	}
	return sqltype.CleanApplicationName(value), notice, nil
}
