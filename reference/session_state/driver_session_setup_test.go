package reference_test

import (
	"context"
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func driverSessionScenario(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn, bool)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, mode := range []struct {
				name     string
				prepared bool
			}{
				{"direct", false},
				{"prepared", true},
			} {
				t.Run(mode.name, func(t *testing.T) {
					c, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					defer c.ExecContext(context.Background(), "RESET ALL")
					defer c.ExecContext(context.Background(), "ROLLBACK")
					body(t, p, b, c, mode.prepared)
				})
			}
		})
	}
}

func driverSessionStep(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool, s fixture.Step) {
	t.Helper()
	if prepared {
		s = fixture.Prepared(s)
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
}

// Source: pgjdbc/pgjdbc, pgjdbc/src/main/java/org/postgresql/core/v3/ConnectionFactoryImpl.java (SetupQueryRunner.run) and QueryExecutorImpl.java (beginReadOnlyTransactionQuery), tag REL42.7.13.
func TestReferenceDriverPGJDBCSessionSetup(t *testing.T) {
	driverSessionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool) {
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SET extra_float_digits = 3", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "SHOW extra_float_digits", "extra_float_digits", "3"))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "show transaction_read_only", "transaction_read_only", "off"))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("BEGIN READ ONLY", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "show transaction_read_only", "transaction_read_only", "on"))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("COMMIT", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "show transaction_read_only", "transaction_read_only", "off"))
	})
}

// Source: pgjdbc/pgjdbc, pgjdbc/src/main/java/org/postgresql/core/v3/QueryExecutorImpl.java (setupAutoSave, releaseAutoSave, restoreToAutoSave), tag REL42.7.13.
func TestReferenceDriverPGJDBCAutosave(t *testing.T) {
	driverSessionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool) {
		one := fixture.Select("SELECT 1", []string{"?column?"}, []string{"INT4"}, [][]any{{int64(1)}})
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("BEGIN", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SAVEPOINT PGJDBC_AUTOSAVE", 0))
		driverSessionStep(t, p, b, c, prepared, one)
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("RELEASE SAVEPOINT PGJDBC_AUTOSAVE", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SAVEPOINT PGJDBC_AUTOSAVE", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.Error("SELECT 1/0", "22012"))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("ROLLBACK TO SAVEPOINT PGJDBC_AUTOSAVE", 0))
		driverSessionStep(t, p, b, c, prepared, one)
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("RELEASE SAVEPOINT PGJDBC_AUTOSAVE", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("COMMIT", 0))
	})
}

// Source: rails/rails, activerecord/lib/active_record/connection_adapters/postgresql_adapter.rb (configure_connection, internal_set_config), tag v8.1.4.1.
func TestReferenceDriverActiveRecordSessionSetup(t *testing.T) {
	driverSessionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, prepared bool) {
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SET SESSION standard_conforming_strings TO on", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "SHOW standard_conforming_strings", "standard_conforming_strings", "on"))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SET SESSION intervalstyle TO iso_8601", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "SHOW intervalstyle", "IntervalStyle", "iso_8601"))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SET SESSION timezone TO 'UTC'", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.Exec("SET client_min_messages TO 'warning'", 0))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "SHOW client_min_messages", "client_min_messages", "warning"))
		driverSessionStep(t, p, b, c, prepared, fixture.LocalReferenceSelect(b.PG, "SHOW TIME ZONE", "TimeZone", "UTC"))
	})
}
