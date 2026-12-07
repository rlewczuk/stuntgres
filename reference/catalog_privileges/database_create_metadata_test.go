package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func databaseCreateMetadata(name, owner string) fixture.Step {
	query := "SELECT d.datname,r.rolname,d.encoding,d.datlocprovider,d.datcollate,d.datctype,d.datistemplate,d.datallowconn,d.datconnlimit,d.datacl FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.oid=d.datdba WHERE d.datname=$1"
	return fixture.Select(query, []string{"datname", "rolname", "encoding", "datlocprovider", "datcollate", "datctype", "datistemplate", "datallowconn", "datconnlimit", "datacl"}, []string{"NAME", "NAME", "INT4", "CHAR", "TEXT", "TEXT", "BOOL", "BOOL", "INT4", "_ACLITEM"}, [][]any{{name, owner, int64(6), "c", "C", "C", false, true, int64(-1), nil}}, name)
}

func TestReferenceDatabaseCreateMetadata(t *testing.T) {
	databaseCreateScenario(t, func(c *databaseCreateCase) {
		t := c.t
		owner := c.scalar("SELECT current_user")
		var previous int64
		for i, name := range []string{"dc_metadata", "DC quoted é"} {
			c.create(name, "", i == 1)
			s := databaseCreateMetadata(name, owner)
			c.run(s)
			var oid int64
			if err := c.conn.QueryRowContext(c.p.Ctx, "SELECT oid FROM pg_database WHERE datname=$1", name).Scan(&oid); err != nil {
				t.Fatal(err)
			}
			if oid <= 0 || oid == previous {
				t.Fatalf("database identities %d, %d", previous, oid)
			}
			previous = oid
			db, _, recorder := c.pool(name, "")
			fixture.RunStep(t, c.p.Ctx, db, recorder, fixture.Prepared(s))
			fixture.RunStep(t, c.p.Ctx, db, recorder, fixture.Select("SELECT current_database(),current_catalog", []string{"current_database", "current_catalog"}, []string{"NAME", "NAME"}, [][]any{{name, name}}))
			var selectedOID int64
			if err := db.QueryRowContext(c.p.Ctx, "SELECT oid FROM pg_database WHERE datname=current_database()").Scan(&selectedOID); err != nil || selectedOID != oid {
				t.Fatalf("selected identity %d, want %d: %v", selectedOID, oid, err)
			}
		}
		q := "SELECT datname FROM pg_database WHERE datname IN ('dc_metadata','dc_metadata_late') ORDER BY datname"
		heldQuery, err := c.conn.PrepareContext(c.p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer heldQuery.Close()
		held := fixture.HeldStatement{Executor: c.conn, Statement: heldQuery, SQL: q}
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.Select(q, []string{"datname"}, []string{"NAME"}, [][]any{{"dc_metadata"}}))
		old, err := c.backend.DB.QueryContext(c.p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		c.create("dc_metadata_late", "", false)
		if !old.Next() {
			t.Fatal("old registry result lost", old.Err())
		}
		var oldName string
		if err := old.Scan(&oldName); err != nil || oldName != "dc_metadata" {
			t.Fatalf("old registry row %q: %v", oldName, err)
		}
		if old.Next() || old.Err() != nil {
			t.Fatal("old registry result changed", old.Err())
		}
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.Select(q, []string{"datname"}, []string{"NAME"}, [][]any{{"dc_metadata"}, {"dc_metadata_late"}}))
	})
}

func TestReferenceDatabaseCreateOptions(t *testing.T) {
	databaseCreateScenario(t, func(c *databaseCreateCase) {
		owner := c.scalar("SELECT current_user")
		for i, options := range []string{
			"WITH OWNER DEFAULT TEMPLATE DEFAULT ENCODING DEFAULT LC_COLLATE DEFAULT LC_CTYPE DEFAULT",
			"ENCODING = 6 TEMPLATE = template1 OWNER = '" + owner + "' LC_CTYPE = 'C' LC_COLLATE = 'C'",
			"WITH LC_COLLATE 'C' OWNER \"" + owner + "\" ENCODING 'UTF8' LC_CTYPE 'C' TEMPLATE 'template1'",
			"ENCODING 'UTF-8'",
			"LC_COLLATE 'POSIX'",
		} {
			name := fmt.Sprintf("dc_options_%d", i)
			c.create(name, options, i%2 == 1)
			c.run(fixture.Select("SELECT datname,encoding,datcollate,datctype FROM pg_database WHERE datname=$1", []string{"datname", "encoding", "datcollate", "datctype"}, []string{"NAME", "INT4", "TEXT", "TEXT"}, [][]any{{name, int64(6), "C", "C"}}, name))
		}
		query := "CREATE DATABASE dc_suffix ENCODING 'UTF8' garbage"
		c.remember("dc_suffix")
		d := databaseCreateDiagnostic("42601", "syntax error at end of input")
		d.Position = fixture.Position(len([]rune(query)) + 1)
		c.run(fixture.ErrorDiagnostic(query, d))
		c.absent("dc_suffix")
		c.create("dc_strategy", "STRATEGY WAL_LOG", false)
		const name, option = "dc_boundary_1", "LOCALE_PROVIDER libc"
		if c.backend.PG {
			c.create(name, option, false)
		} else {
			c.remember(name)
			c.error("CREATE DATABASE "+name+" "+option, "0A000", "CREATE DATABASE with LOCALE_PROVIDER is not supported")
			c.absent(name)
		}
		// Native capability boundary only: PostgreSQL locale spellings and
		// availability depend on the oracle environment, not this native contract.
		if !c.backend.PG {
			for _, option := range []string{"LC_COLLATE", "LC_CTYPE"} {
				name := "dc_locale_" + strings.ToLower(option)
				c.remember(name)
				c.error("CREATE DATABASE "+name+" "+option+" 'C.UTF-8'", "0A000", "CREATE DATABASE with "+option+" other than C is not supported")
				c.absent(name)
			}
		}
	})
}

func TestReferenceDatabaseCreatePrepared(t *testing.T) {
	databaseCreateScenario(t, func(c *databaseCreateCase) {
		t := c.t
		name := "dc_prepared"
		c.remember(name)
		query := "CREATE DATABASE dc_prepared OWNER dc_actor"
		stmt, err := c.conn.PrepareContext(c.p.Ctx, query)
		if err != nil {
			t.Fatal("quiet utility Prepare:", err)
		}
		defer stmt.Close()
		c.absent(name)
		held := fixture.HeldStatement{Executor: c.conn, Statement: stmt, SQL: query}
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.ErrorDiagnostic(query, databaseCreateDiagnostic("42704", "role \"dc_actor\" does not exist")))
		c.absent(name)
		c.run(fixture.Exec("CREATE ROLE dc_actor CREATEDB", 0))
		c.run(fixture.Exec("SET ROLE dc_actor", 0))
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.Exec(query, 0))
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.ErrorDiagnostic(query, databaseCreateDiagnostic("42P04", "database \"dc_prepared\" already exists")))
		c.run(fixture.Exec("RESET ROLE", 0))
		c.run(fixture.Select("SELECT datname FROM pg_database WHERE datname=$1", []string{"datname"}, []string{"NAME"}, [][]any{{name}}, name))
		// Permissions must be checked at each execution, not captured by Prepare.
		c.run(fixture.Exec("ALTER ROLE dc_actor NOCREATEDB", 0))
		c.run(fixture.Exec("SET ROLE dc_actor", 0))
		fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, fixture.ErrorDiagnostic(query, databaseCreateDiagnostic("42501", "permission denied to create database")))
		c.run(fixture.Exec("RESET ROLE", 0))
		c.run(fixture.Select("SELECT 42 AS healthy", []string{"healthy"}, []string{"INT4"}, [][]any{{int64(42)}}))
	})
}

func TestReferenceDatabaseTemplateZero(t *testing.T) {
	databaseCreateScenario(t, func(c *databaseCreateCase) {
		t := c.t
		const (
			direct   = "dc_zero_direct"
			prepared = "dc_zero_held"
			blocked  = "dc_zero_blocked"
			owner    = "dc_actor"
			heldSQL  = "CREATE DATABASE " + prepared + " TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'C' LC_CTYPE 'C'"
			oidQuery = "SELECT oid::bigint AS oid FROM pg_catalog.pg_database WHERE datname=$1"
			localSQL = "SELECT v FROM dc_zero_local"
		)
		c.run(fixture.Exec("CREATE TABLE dc_zero_caller(v integer)", 0))
		c.run(fixture.Exec("INSERT INTO dc_zero_caller VALUES (7)", 1))
		c.run(fixture.Exec("CREATE ROLE "+owner+" CREATEDB", 0))
		c.remember(prepared)
		stmt, err := c.conn.PrepareContext(c.p.Ctx, heldSQL)
		if err != nil {
			t.Fatal("quiet utility Prepare:", err)
		}
		defer stmt.Close()
		c.absent(prepared)
		held := fixture.HeldStatement{Executor: c.conn, Statement: stmt, SQL: heldSQL}
		runHeldCreate := func(s fixture.Step) { fixture.RunStep(t, c.p.Ctx, held, c.backend.Recorder, s) }

		c.run(fixture.Exec("SET ROLE "+owner, 0))
		c.create(direct, "TEMPLATE template0", false)
		runHeldCreate(fixture.Exec(heldSQL, 0))
		c.run(fixture.Exec("RESET ROLE", 0))

		databaseOID := func(name string) int64 {
			var oid int64
			if err := c.conn.QueryRowContext(c.p.Ctx, oidQuery, name).Scan(&oid); err != nil {
				t.Fatal(err)
			}
			return oid
		}
		directOID, heldOID := databaseOID(direct), databaseOID(prepared)
		if directOID <= 0 || heldOID <= 0 || directOID == heldOID {
			t.Fatalf("template0 clone identities: direct %d, held %d", directOID, heldOID)
		}

		directDB, _, directRec := c.pool(direct, "")
		heldDB, heldRaw, heldRec := c.pool(prepared, "")
		runDirect := func(s fixture.Step) { fixture.RunStep(t, c.p.Ctx, directDB, directRec, s) }
		runPrepared := func(s fixture.Step) { fixture.RunStep(t, c.p.Ctx, heldDB, heldRec, s) }
		for _, target := range []struct {
			name string
			oid  int64
			run  func(fixture.Step)
		}{
			{direct, directOID, runDirect},
			{prepared, heldOID, runPrepared},
		} {
			metadata := databaseCreateMetadata(target.name, owner)
			c.run(metadata)
			target.run(fixture.Prepared(metadata))
			target.run(fixture.Select("SELECT current_database()", []string{"current_database"}, []string{"NAME"}, [][]any{{target.name}}))
			target.run(fixture.Select("SELECT oid::bigint AS oid FROM pg_catalog.pg_database WHERE datname=current_database()", []string{"oid"}, []string{"INT8"}, [][]any{{target.oid}}))
			target.run(fixture.Select("SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON e.extnamespace=n.oid WHERE e.extname='plpgsql'", []string{"nspname"}, []string{"NAME"}, [][]any{{"pg_catalog"}}))
			target.run(fixture.Select("SELECT nspname FROM pg_namespace WHERE nspname IN ('public','pg_catalog','information_schema') ORDER BY nspname", []string{"nspname"}, []string{"NAME"}, [][]any{{"information_schema"}, {"pg_catalog"}, {"public"}}))
			target.run(fixture.Select("SELECT c.relname,c.relkind,t.typname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace JOIN pg_type t ON t.oid=c.reltype WHERE n.nspname='pg_catalog' AND c.relname='pg_database'", []string{"relname", "relkind", "typname"}, []string{"NAME", "CHAR", "NAME"}, [][]any{{"pg_database", "r", "pg_database"}}))
			target.run(fixture.Select("SELECT relname FROM pg_class WHERE relname='dc_zero_caller'", []string{"relname"}, []string{"NAME"}, nil))
			target.run(fixture.Exec("CREATE TABLE dc_zero_local(v integer)", 0))
		}
		runDirect(fixture.Exec("INSERT INTO dc_zero_local VALUES (11)", 1))
		runPrepared(fixture.Exec("INSERT INTO dc_zero_local VALUES (22)", 1))
		directRows := fixture.Select(localSQL, []string{"v"}, []string{"INT4"}, [][]any{{int64(11)}})
		heldRows := fixture.Select(localSQL, []string{"v"}, []string{"INT4"}, [][]any{{int64(22)}})
		callerRows := fixture.Select("SELECT v FROM dc_zero_caller", []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}})
		runDirect(directRows)
		runPrepared(heldRows)
		c.run(callerRows)
		c.run(fixture.Select("SELECT relname FROM pg_class WHERE relname='dc_zero_local'", []string{"relname"}, []string{"NAME"}, nil))

		runHeldCreate(fixture.ErrorDiagnostic(heldSQL, databaseCreateDiagnostic("42P04", `database "`+prepared+`" already exists`)))
		c.run(fixture.Select(oidQuery, []string{"oid"}, []string{"INT8"}, [][]any{{heldOID}}, prepared))
		runPrepared(heldRows)
		c.error("CREATE DATABASE template0 TEMPLATE template0", "42P04", `database "template0" already exists`)
		c.remember(blocked)
		c.run(fixture.Exec("BEGIN", 0))
		c.error("CREATE DATABASE "+blocked+" TEMPLATE template0", "25001", "CREATE DATABASE cannot run inside a transaction block")
		c.run(fixture.Exec("ROLLBACK", 0))
		c.absent(blocked)

		databaseDropClose(t, heldDB, heldRaw)
		c.run(fixture.Exec("DROP DATABASE "+prepared, 0))
		c.absent(prepared)
		missing, missingRaw, _ := c.pool(prepared, "")
		fatal := databaseCreateDiagnostic("3D000", `database "`+prepared+`" does not exist`)
		fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
		fixture.AssertDiagnostic(t, missing.PingContext(c.p.Ctx), &fatal)
		databaseDropClose(t, missing, missingRaw)
		runDirect(directRows)
		c.run(callerRows)
	})
}
