package reference_test

import (
	"strconv"
	"strings"
	"testing"
)

// One row per parser statement type that PL/pgSQL can run, and per variant with
// its own block rule: command|read-only|block. A number is the count of leading
// words that name the command in the refusal, a word is the name itself, "="
// starts another whole outcome and empty is success.
// CHECKPOINT, COPY, FETCH, EXECUTE, LISTEN, NOTIFY, UNLISTEN, COMMENT ON
// DATABASE and COMMIT, ROLLBACK and savepoints are unsupported in routines or stuntgres.
const utilitySweepRows = `
ALTER COLLATION uc_coll RENAME TO uc_new|2
ALTER TYPE uc_comp ADD ATTRIBUTE b int|2
ALTER TEXT SEARCH CONFIGURATION uc_cfg DROP MAPPING IF EXISTS FOR email|4
ALTER CONVERSION uc_conv RENAME TO uc_new|2
ALTER DATABASE uc_db SET work_mem = '5MB'|2
ALTER DATABASE uc_db CONNECTION LIMIT 5|2
ALTER DATABASE uc_db SET TABLESPACE pg_default|2|ALTER DATABASE SET TABLESPACE
ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO uc_a|3
ALTER TEXT SEARCH DICTIONARY uc_dict (accept = false)|4
ALTER DOMAIN uc_dom SET NOT NULL|2
ALTER TYPE uc_enum ADD VALUE 'b'|2
ALTER EVENT TRIGGER uc_et DISABLE|3
ALTER EXTENSION citext UPDATE|2
ALTER EXTENSION citext ADD FUNCTION uc_f(int)|2
ALTER INDEX uc_ix RENAME TO uc_new|2
ALTER LANGUAGE uc_lang RENAME TO uc_new|2
ALTER OPERATOR === (int, int) SET (RESTRICT = eqsel)|2
ALTER OPERATOR CLASS uc_opc USING hash RENAME TO uc_new|3
ALTER OPERATOR FAMILY uc_opf USING btree RENAME TO uc_new|3
ALTER TABLE uc_t OWNER TO uc_a|2
ALTER FUNCTION uc_f(int) OWNER TO uc_a|2
ALTER TEXT SEARCH PARSER uc_prs RENAME TO uc_new|4
ALTER POLICY uc_pol ON uc_t USING (true)|2
ALTER PUBLICATION uc_pub SET (publish = 'insert')|2
ALTER ROLE uc_a CREATEDB|2
ALTER ROLE uc_a SET work_mem = '5MB'|2
ALTER ROLE uc_a RENAME TO uc_new|2
ALTER FUNCTION uc_f(int) COST 10|2
ALTER RULE uc_rule ON uc_v RENAME TO uc_new|2
ALTER SCHEMA uc_s RENAME TO uc_new|2
ALTER SEQUENCE uc_seq RESTART|2
ALTER STATISTICS uc_stat RENAME TO uc_new|2
ALTER STATISTICS uc_stat SET SCHEMA uc_s|2
ALTER STATISTICS uc_stat SET STATISTICS 10|2
ALTER SYSTEM SET work_mem = '5MB'||2
ALTER SERVER uc_srv VERSION '2'|2
ALTER SUBSCRIPTION uc_sub SKIP (lsn = '0/1')|2
ALTER SUBSCRIPTION uc_sub SET (binary = true)|2
ALTER SUBSCRIPTION uc_sub SET (failover = true)|2|=25001 ALTER SUBSCRIPTION ... SET (failover) cannot run inside a transaction block
ALTER TABLE uc_t ADD c int|2
ALTER TABLE ALL IN TABLESPACE pg_default SET TABLESPACE pg_default|2
ALTER TABLE uc_part ATTACH PARTITION uc_att FOR VALUES FROM (20) TO (30)|2
ALTER TABLE uc_t ALTER b SET DEFAULT 1|2
ALTER TABLE uc_part DETACH PARTITION uc_part1|2
ALTER TABLE uc_part DETACH PARTITION uc_part1 CONCURRENTLY|2|ALTER TABLE ... DETACH CONCURRENTLY
ALTER TABLE uc_typed OF uc_comp|2
ALTER TABLE uc_t RENAME b TO c|2
ALTER TABLE uc_t RENAME CONSTRAINT uc_t_pkey TO uc_new|2
ALTER TABLE uc_t RENAME TO uc_new|2
ALTER TABLE uc_t SET SCHEMA uc_s|2
ALTER TABLESPACE uc_none RENAME TO uc_new|2|=42704 tablespace "uc_none" does not exist
ALTER TEXT SEARCH TEMPLATE uc_tmpl RENAME TO uc_new|4
ALTER TRIGGER uc_trg ON uc_t RENAME TO uc_new|2
ALTER TYPE uc_comp RENAME TO uc_new|2
ALTER VIEW uc_v RENAME TO uc_new|2
ANALYZE uc_t|
CALL uc_p()|
!CLOSE ALL|
!CLUSTER||1
!CLUSTER uc_t USING uc_ix|
COMMENT ON TABLE uc_t IS 'x'|1
COMMENT ON ROLE uc_a IS 'x'|1
CREATE ACCESS METHOD uc_new TYPE TABLE HANDLER heap_tableam_handler|3
CREATE AGGREGATE uc_new(int) (SFUNC = int4pl, STYPE = int)|2
CREATE CAST (uc_comp AS int) WITH INOUT|2
CREATE COLLATION uc_new (LOCALE = 'C')|2
CREATE TYPE uc_new AS (a int)|2
CREATE TEXT SEARCH CONFIGURATION uc_new (COPY = simple)|4
CREATE CONVERSION uc_new FOR 'LATIN1' TO 'UTF8' FROM iso8859_1_to_utf8|2
CREATE DATABASE uc_made|2|2
CREATE TEXT SEARCH DICTIONARY uc_new (TEMPLATE = simple)|4
CREATE DOMAIN uc_new AS int|2
CREATE TYPE uc_new AS ENUM ('a')|2
CREATE EVENT TRIGGER uc_new ON ddl_command_start EXECUTE FUNCTION uc_etf()|3
CREATE EXTENSION IF NOT EXISTS citext|2
CREATE FUNCTION uc_new() RETURNS int LANGUAGE sql AS 'SELECT 1'|2
CREATE INDEX uc_new ON uc_t (b)|2
CREATE INDEX CONCURRENTLY uc_new ON uc_t (b)|2|3
CREATE LANGUAGE uc_new HANDLER plpgsql_call_handler|2
CREATE OPERATOR !== (LEFTARG = int, RIGHTARG = int, FUNCTION = int4ne)|2
CREATE OPERATOR CLASS uc_new FOR TYPE int8 USING hash AS OPERATOR 1 =, FUNCTION 1 hashint8(bigint)|3
CREATE OPERATOR FAMILY uc_new USING btree|3
CREATE TEXT SEARCH PARSER uc_new (START = prsd_start, GETTOKEN = prsd_nexttoken, END = prsd_end, LEXTYPES = prsd_lextype)|4
CREATE POLICY uc_new ON uc_t|2
CREATE PUBLICATION uc_new|2
CREATE TABLE uc_new AS SELECT 1 AS a|CREATE TABLE AS
CREATE TYPE uc_new AS RANGE (SUBTYPE = int)|2
CREATE ROLE uc_new|2
CREATE RULE uc_new AS ON DELETE TO uc_v DO INSTEAD NOTHING|2
CREATE SCHEMA uc_new|2
CREATE SEQUENCE uc_new|2
CREATE STATISTICS uc_new ON a, b FROM uc_t|2
CREATE SUBSCRIPTION uc_new CONNECTION 'dbname=x password=y' PUBLICATION p WITH (connect = false)|2
CREATE SUBSCRIPTION uc_new CONNECTION 'dbname=x password=y' PUBLICATION p|2|=25001 CREATE SUBSCRIPTION ... WITH (create_slot = true) cannot run inside a transaction block
CREATE TABLE uc_new (a int)|2
CREATE TABLESPACE uc_new LOCATION '/nonexistent_uc'|2|2
CREATE TEXT SEARCH TEMPLATE uc_new (LEXIZE = dsimple_lexize)|4
CREATE TRANSFORM FOR int LANGUAGE sql (FROM SQL WITH FUNCTION dsimple_init(internal))|2
CREATE TRIGGER uc_new BEFORE INSERT ON uc_t FOR EACH ROW EXECUTE FUNCTION uc_trf()|2
CREATE VIEW uc_new AS SELECT 1 AS a|2
CREATE FOREIGN DATA WRAPPER uc_new|4
DEALLOCATE ALL|
!DECLARE uc_cur CURSOR FOR SELECT 1|
DELETE FROM uc_t|1
DISCARD ALL||2
DISCARD TEMP|
DISCARD PLANS|
DO $$BEGIN NULL; END$$|
DROP ACCESS METHOD uc_am|3
DROP CAST (uc_enum AS int)|2
DROP COLLATION uc_coll|2
DROP TEXT SEARCH CONFIGURATION uc_cfg|4
DROP CONVERSION uc_conv|2
DROP DATABASE uc_db|2|2
DROP TEXT SEARCH DICTIONARY uc_dict|4
DROP DOMAIN uc_dom|2
DROP EVENT TRIGGER uc_et|3
DROP EXTENSION citext|2
DROP INDEX uc_ix|2
DROP INDEX CONCURRENTLY uc_ix|2|3
DROP LANGUAGE uc_lang|2
DROP OPERATOR === (int, int)|2
DROP OPERATOR CLASS uc_opc USING hash|3
DROP OPERATOR FAMILY uc_opf USING btree|3
DROP OWNED BY uc_b|2
DROP TEXT SEARCH PARSER uc_prs|4
DROP POLICY uc_pol ON uc_t|2
DROP PUBLICATION uc_pub|2
DROP ROLE uc_b|2
DROP FUNCTION uc_f(int)|2
DROP RULE uc_rule ON uc_v|2
DROP SCHEMA uc_s|2
DROP SEQUENCE uc_seq|2
DROP STATISTICS uc_stat|2
DROP SUBSCRIPTION uc_sub|2|2
DROP TABLE uc_part|2
DROP TABLESPACE IF EXISTS uc_none|2|2
DROP TEXT SEARCH TEMPLATE uc_tmpl|4
DROP TRANSFORM IF EXISTS FOR int LANGUAGE sql|2
DROP TRIGGER uc_trg ON uc_t|2
DROP TYPE uc_enum CASCADE|2
DROP USER MAPPING FOR uc_a SERVER uc_srv|3
DROP VIEW uc_v|2
!EXPLAIN SELECT 1|
INSERT INTO uc_t VALUES (2, 2)|1
LOAD 'auto_explain'|
LOCK TABLE uc_t IN ACCESS EXCLUSIVE MODE|
MERGE INTO uc_t USING (SELECT 1 AS k) s ON uc_t.a = s.k WHEN MATCHED THEN DELETE|1
GRANT SELECT ON uc_t TO uc_a|1
REVOKE SELECT ON uc_t FROM uc_a|1
PREPARE uc_ps AS SELECT 1; DEALLOCATE uc_ps|
REASSIGN OWNED BY uc_b TO uc_a|2
REFRESH MATERIALIZED VIEW uc_mv|3
REINDEX TABLE uc_t|
REINDEX TABLE CONCURRENTLY uc_t||=25001 REINDEX CONCURRENTLY cannot run inside a transaction block
REINDEX SCHEMA public||2
REINDEX DATABASE||2
REINDEX SYSTEM||2
RESET work_mem|
GRANT uc_a TO uc_b|=25006 cannot execute GRANT ROLE in a read-only transaction
REVOKE uc_a FROM uc_b|=25006 cannot execute REVOKE ROLE in a read-only transaction
SET ROLE uc_a|
SECURITY LABEL ON TABLE uc_t IS 'x'|2|=22023 no security label providers have been loaded
PERFORM 1|
SET SESSION AUTHORIZATION uc_a|
SET CONSTRAINTS ALL IMMEDIATE|
SET work_mem = '5MB'|
SET TRANSACTION READ ONLY|
SET TRANSACTION READ WRITE|=25001 transaction read-write mode must be set before any query
SET transaction_read_only = off|=25001 transaction read-write mode must be set before any query
SET TRANSACTION ISOLATION LEVEL SERIALIZABLE|=25001 SET TRANSACTION ISOLATION LEVEL must be called before any query|=25001 SET TRANSACTION ISOLATION LEVEL must be called before any query
SET TRANSACTION DEFERRABLE|=25001 SET TRANSACTION [NOT] DEFERRABLE must be called before any query|=25001 SET TRANSACTION [NOT] DEFERRABLE must be called before any query
!SHOW work_mem|
TRUNCATE uc_t|=25006 cannot execute TRUNCATE TABLE in a read-only transaction
UPDATE uc_t SET b = 2|1
VACUUM uc_t||1
VACUUM (FULL) uc_t||1
VACUUM (ONLY_DATABASE_STATS)||1`

var utilitySweepSetup = []string{
	"CREATE DATABASE uc_db", "CREATE ROLE uc_a", "CREATE ROLE uc_b", "CREATE EXTENSION citext",
	"CREATE TABLE uc_t (a int PRIMARY KEY, b int)", "INSERT INTO uc_t VALUES (1, 1)", "CREATE INDEX uc_ix ON uc_t (b)",
	"CREATE TABLE uc_part (a int) PARTITION BY RANGE (a)", "CREATE TABLE uc_part1 PARTITION OF uc_part FOR VALUES FROM (0) TO (10)",
	"CREATE TABLE uc_att (a int)", "CREATE TABLE uc_typed (a int)",
	"CREATE VIEW uc_v AS SELECT a FROM uc_t", "CREATE MATERIALIZED VIEW uc_mv AS SELECT a FROM uc_t", "CREATE SEQUENCE uc_seq",
	"CREATE SCHEMA uc_s", "CREATE TYPE uc_enum AS ENUM ('a')", "CREATE TYPE uc_comp AS (a int)", "CREATE DOMAIN uc_dom AS int",
	"CREATE FUNCTION uc_f(int) RETURNS int LANGUAGE sql AS 'SELECT $1'", "CREATE PROCEDURE uc_p() LANGUAGE sql AS 'SELECT 1'",
	"CREATE FUNCTION uc_trf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
	"CREATE FUNCTION uc_etf() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN END'",
	"CREATE TRIGGER uc_trg BEFORE INSERT ON uc_t FOR EACH ROW EXECUTE FUNCTION uc_trf()",
	"CREATE RULE uc_rule AS ON INSERT TO uc_v DO INSTEAD NOTHING", "CREATE POLICY uc_pol ON uc_t",
	"CREATE STATISTICS uc_stat ON a, b FROM uc_t", "CREATE COLLATION uc_coll (LOCALE = 'C')",
	"CREATE CONVERSION uc_conv FOR 'LATIN1' TO 'UTF8' FROM iso8859_1_to_utf8",
	"CREATE TEXT SEARCH DICTIONARY uc_dict (TEMPLATE = simple)", "CREATE TEXT SEARCH CONFIGURATION uc_cfg (COPY = simple)",
	"CREATE TEXT SEARCH PARSER uc_prs (START = prsd_start, GETTOKEN = prsd_nexttoken, END = prsd_end, LEXTYPES = prsd_lextype)",
	"CREATE TEXT SEARCH TEMPLATE uc_tmpl (LEXIZE = dsimple_lexize)",
	"CREATE OPERATOR === (LEFTARG = int, RIGHTARG = int, FUNCTION = int4eq)", "CREATE OPERATOR FAMILY uc_opf USING btree",
	"CREATE OPERATOR CLASS uc_opc FOR TYPE int USING hash AS OPERATOR 1 =, FUNCTION 1 hashint4(int)",
	"CREATE CAST (uc_enum AS int) WITH INOUT",
}

// Objects that survive the schema reset of the reference database.
var utilitySweepShared = []struct{ create, drop string }{
	{"CREATE ACCESS METHOD uc_am TYPE TABLE HANDLER heap_tableam_handler", "DROP ACCESS METHOD uc_am"},
	{"CREATE LANGUAGE uc_lang HANDLER plpgsql_call_handler", "DROP LANGUAGE uc_lang"},
	{"CREATE FOREIGN DATA WRAPPER uc_fdw", "DROP FOREIGN DATA WRAPPER uc_fdw CASCADE"},
	{"CREATE SERVER uc_srv FOREIGN DATA WRAPPER uc_fdw", ""},
	{"CREATE USER MAPPING FOR uc_a SERVER uc_srv", ""},
	{"CREATE PUBLICATION uc_pub", "DROP PUBLICATION uc_pub"},
	{"CREATE EVENT TRIGGER uc_et ON ddl_command_start WHEN TAG IN ('SECURITY LABEL') EXECUTE FUNCTION uc_etf()", ""},
	{"CREATE SUBSCRIPTION uc_sub CONNECTION 'dbname=x password=y' PUBLICATION p WITH (connect = false)", "DROP SUBSCRIPTION uc_sub"},
	{"", "ALTER SUBSCRIPTION uc_sub SET (slot_name = NONE)"},
	{"", "DROP SCHEMA uc_s"},
}

func utilitySweepWant(command, field, code, before, after string) string {
	switch {
	case field == "":
		return ""
	case field[0] == '=':
		return field[1:]
	}
	if words, err := strconv.Atoi(field); err == nil {
		field = strings.Join(strings.Fields(strings.TrimPrefix(command, "!"))[:words], " ")
	}
	return code + before + field + after
}

func TestReferenceUtilityChecksSweep(t *testing.T) {
	utilityChecks(t, []string{"uc_db", "uc_made"}, []string{"uc_a", "uc_b", "uc_new"}, func(t *testing.T, u *utilityCheck) {
		t.Cleanup(func() {
			for i := len(utilitySweepShared) - 1; i >= 0; i-- {
				if q := utilitySweepShared[i].drop; q != "" {
					if _, err := u.actor.ExecContext(u.p.Ctx, q); err != nil {
						t.Errorf("%s: %v", q, err)
					}
				}
			}
		})
		u.exec(utilitySweepSetup...)
		for _, object := range utilitySweepShared {
			if object.create != "" {
				u.exec(object.create)
			}
		}
		for _, row := range strings.Split(utilitySweepRows[1:], "\n") {
			field := append(strings.Split(row, "|"), "")
			command, dynamic := strings.CutPrefix(field[0], "!")
			body := command
			if dynamic {
				body = "EXECUTE $q$" + command + "$q$"
			}
			do := "DO $do$BEGIN " + body + "; END$do$"
			readOnly := utilitySweepWant(command, field[1], "25006 ", "cannot execute ", " in a read-only transaction")
			block := utilitySweepWant(command, field[2], "25001 ", "", " cannot run inside a transaction block")
			u.exec("BEGIN")
			u.want(do, block)
			u.exec("ROLLBACK", "BEGIN READ ONLY")
			if readOnly != "" {
				u.want(do, readOnly)
			} else {
				u.want(do, block)
			}
			u.exec("ROLLBACK")
			if strings.HasPrefix(block, "25001") {
				u.want(do, strings.Replace(block, "run inside a transaction block", "be executed from a function", 1))
			}
		}
	})
}
