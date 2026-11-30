package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWImportAdmission(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pf_import_admission_actor"})
	fixture.SchemaReferenceCleanup(t, "pf_import_admission")
	provider := &fixture.ExternalSQLProvider{}
	p := fixture.NewScenarioWithDriverConfig(t, func(d *stuntgres.Driver) error {
		return postgresFDWConfigure(d, provider, fixture.ExternalSQLFixtureVersion, true)
	})
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		run(fixture.Exec("CREATE ROLE pf_import_admission_actor", 0))
		defer postgresFDWImportCleanup(t, c,
			"ROLLBACK", "RESET ROLE",
			"DROP EXTENSION IF EXISTS file_fdw CASCADE",
			"DROP FOREIGN DATA WRAPPER IF EXISTS pf_import_no_handler CASCADE",
			"DROP SCHEMA IF EXISTS pf_import_admission CASCADE",
			"DROP OWNED BY pf_import_admission_actor CASCADE", "DROP ROLE pf_import_admission_actor")
		before := provider.OpenCalls()
		postgresFDWInstall(run)
		run(fixture.Exec("CREATE FOREIGN DATA WRAPPER pf_alias HANDLER postgres_fdw_handler VALIDATOR postgres_fdw_validator", 0))
		run(fixture.Exec("CREATE SERVER pf_import_alias FOREIGN DATA WRAPPER pf_alias OPTIONS(host '127.0.0.1',port '1')", 0))
		run(fixture.Exec("CREATE SCHEMA pf_import_admission", 0))
		run(fixture.Exec("SET ROLE pf_import_admission_actor", 0))

		const prefix = "IMPORT FOREIGN SCHEMA pf_not_a_remote_probe FROM SERVER "
		const into = " INTO pf_import_admission"
		const badFlags = " OPTIONS(invalid 'on')"
		const alias = prefix + "pf_import_alias"
		run(postgresFDWError(prefix+"pf_server_absent"+into+badFlags, "42704", `server "pf_server_absent" does not exist`))
		run(postgresFDWError(alias+" INTO pf_destination_absent"+badFlags, "42501", "permission denied for foreign server pf_import_alias"))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("GRANT USAGE ON FOREIGN SERVER pf_import_alias TO pf_import_admission_actor", 0))
		run(fixture.Exec("SET ROLE pf_import_admission_actor", 0))
		run(postgresFDWError(alias+" INTO pf_destination_absent"+badFlags, "3F000", `schema "pf_destination_absent" does not exist`))
		run(postgresFDWError(alias+into+badFlags, "42501", "permission denied for schema pf_import_admission"))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("GRANT USAGE ON SCHEMA pf_import_admission TO pf_import_admission_actor", 0))
		run(fixture.Exec("SET ROLE pf_import_admission_actor", 0))
		run(postgresFDWError(alias+into+badFlags, "42501", "permission denied for schema pf_import_admission"))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("GRANT CREATE ON SCHEMA pf_import_admission TO pf_import_admission_actor", 0))
		run(fixture.Exec("SET ROLE pf_import_admission_actor", 0))
		run(postgresFDWError(alias+into+badFlags, "HV00D", `invalid option "invalid"`))
		for _, tc := range []struct{ option, value string }{
			{"import_collate", "yes"}, {"import_default", "1"}, {"import_default", "falſe"},
			{"import_generated", "t"}, {"import_not_null", " ON "},
		} {
			run(postgresFDWError(alias+into+" OPTIONS("+tc.option+" "+fileFDWLiteral(tc.value)+")", "42601", tc.option+" requires a Boolean value"))
		}
		const importOptions = " OPTIONS(import_collate 'ON', import_default 'FaLsE', import_not_null 'false', import_not_null 'TrUe')"
		run(postgresFDWError(alias+into+importOptions, "42704", `user mapping not found for user "pf_import_admission_actor", server "pf_import_alias"`))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("CREATE FOREIGN DATA WRAPPER pf_import_no_handler NO HANDLER NO VALIDATOR", 0))
		run(fixture.Exec("CREATE SERVER pf_import_no_handler_server FOREIGN DATA WRAPPER pf_import_no_handler", 0))
		run(postgresFDWError(prefix+"pf_import_no_handler_server"+into, "55000", `foreign-data wrapper "pf_import_no_handler" has no handler`))
		run(fixture.Exec("CREATE EXTENSION file_fdw", 0))
		run(fixture.Exec("CREATE SERVER pf_import_file_server FOREIGN DATA WRAPPER file_fdw", 0))
		run(postgresFDWError(prefix+"pf_import_file_server"+into, "HV00P", `foreign-data wrapper "file_fdw" does not support IMPORT FOREIGN SCHEMA`))
		postgresFDWImportRelations(run, "pf_import_admission")
		if !b.PG && provider.OpenCalls() != before {
			t.Fatal("stock declarations, preparation or rejected imports opened transport")
		}
	})
}
