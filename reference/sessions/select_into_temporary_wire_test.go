//go:build !noservertests

package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceServerSelectIntoTemporaryFeatureSmoke(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			dsn := f.DSNFor(b)
			owner, peer := serverAuthenticated(t, dsn), serverAuthenticated(t, dsn)
			const catalogCount = "SELECT count(*) FROM pg_catalog.pg_class WHERE relname = "
			const persistence = "SELECT relpersistence FROM pg_catalog.pg_class WHERE oid = "
			wantRows := [][]string{{"1"}, {"2"}, {"3"}, {"4"}}
			for _, route := range []struct {
				name     string
				extended bool
			}{
				{"select_into_temp_wire_held", true},
				{"select_into_temp_wire_direct", false},
			} {
				frames := owner.query(t, "BEGIN")
				serverWantTags(t, frames, "CZ")
				serverWantCompletions(t, frames, "BEGIN")
				serverWantReady(t, frames, 'T')

				query := "SELECT a INTO TEMP TABLE " + route.name + " FROM (VALUES (1), (2), (3), (4)) AS v(a)"
				if route.extended {
					const stmt, portal = "select_into_temp_stmt", "select_into_temp_portal"
					frames = serverCycle(t, owner, serverParse(stmt, query), serverDescribe('S', stmt))
					serverWantTags(t, frames, "1tnZ")
					serverWantReady(t, frames, 'T')
					if got := frames[1].body; string(got) != "\x00\x00" {
						t.Fatalf("ParameterDescription = %x; want zero parameters", got)
					}

					// The owner must see no catalog entry even within this transaction.
					catalog := catalogCount + "'" + route.name + "'"
					frames = owner.query(t, catalog)
					serverWantTags(t, frames, "TDCZ")
					serverWantReady(t, frames, 'T')
					serverWantValues(t, frames, [][]string{{"0"}})

					frames = serverCycle(t, owner, serverBind(portal, stmt, nil, nil), serverDescribe('P', portal))
					serverWantTags(t, frames, "2nZ")
					serverWantReady(t, frames, 'T')
					frames = owner.query(t, catalog)
					serverWantTags(t, frames, "TDCZ")
					serverWantReady(t, frames, 'T')
					serverWantValues(t, frames, [][]string{{"0"}})

					frames = serverCycle(t, owner, serverExecute(portal, 0))
				} else {
					frames = owner.query(t, query)
				}
				serverWantTags(t, frames, "CZ") // No RowDescription or DataRow.
				serverWantCompletions(t, frames, "SELECT 4")
				serverWantReady(t, frames, 'T')

				serverScalar(t, owner, persistence+"'"+route.name+"'::regclass", "t")
				read := "SELECT a FROM " + route.name + " ORDER BY a"
				frames = owner.query(t, read)
				serverWantTags(t, frames, "TDDDDCZ")
				serverWantReady(t, frames, 'T')
				if got := serverColumns(t, frames); len(got) != 1 || got[0].name != "a" || got[0].oid != 23 {
					t.Fatalf("%s: columns = %+v; want a INT4 (OID 23)", route.name, got)
				}
				serverWantValues(t, frames, wantRows)

				frames = owner.query(t, "COMMIT")
				serverWantTags(t, frames, "CZ")
				serverWantCompletions(t, frames, "COMMIT")
				serverWantReady(t, frames, 'I')
				frames = owner.query(t, read)
				serverWantTags(t, frames, "TDDDDCZ")
				serverWantReady(t, frames, 'I')
				serverWantValues(t, frames, wantRows)

				frames = peer.query(t, "SELECT a FROM "+route.name)
				serverWantTags(t, frames, "EZ")
				serverNotificationError(t, frames, "42P01", `relation "`+route.name+`" does not exist`, "15")
				serverWantReady(t, frames, 'I')
			}

			frames := owner.query(t, "BEGIN")
			serverWantTags(t, frames, "CZ")
			serverWantCompletions(t, frames, "BEGIN")
			serverWantReady(t, frames, 'T')
			frames = owner.query(t, "SELECT 7 AS a INTO TEMPORARY select_into_temp_wire_rollback")
			serverWantTags(t, frames, "CZ")
			serverWantCompletions(t, frames, "SELECT 1")
			serverWantReady(t, frames, 'T')
			serverScalar(t, owner, persistence+"'select_into_temp_wire_rollback'::regclass", "t")
			frames = owner.query(t, "ROLLBACK")
			serverWantTags(t, frames, "CZ")
			serverWantCompletions(t, frames, "ROLLBACK")
			serverWantReady(t, frames, 'I')
			serverScalar(t, owner, catalogCount+"'select_into_temp_wire_rollback'", "0")

			// Use a column divisor to fail at execution, with no explicit rollback
			// between the error and the owner's check for partial publication.
			frames = owner.query(t, "SELECT 8 / a AS a INTO TEMP TABLE select_into_temp_wire_failed FROM (VALUES (2), (0)) AS v(a)")
			serverWantTags(t, frames, "EZ")
			serverNotificationError(t, frames, "22012", "division by zero", "")
			serverWantReady(t, frames, 'I')
			serverScalar(t, owner, catalogCount+"'select_into_temp_wire_failed'", "0")
		})
	}
}
