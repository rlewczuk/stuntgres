package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceIdentitySerialAndNativeBoundaries(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			// Retain the migrated witnesses' actual plain DB.Exec and DB.Query routes.
			identityRefExec(t, backend.DB, `CREATE TABLE serial_witness(id SERIAL)`, 0)
			identityRefExec(t, backend.DB, `INSERT INTO serial_witness DEFAULT VALUES`, 1)
			identityRefRows(t, backend.DB, `SELECT * FROM serial_witness`, [][]int64{{1}})
			identityRefExec(t, backend.DB, `CREATE TABLE i(id INT GENERATED ALWAYS AS IDENTITY)`, 0)

			identityRefExec(t, backend.DB, `UPDATE i SET id=DEFAULT`, 0)
			// INCLUDING IDENTITY now admits independently owned sequence behavior.
			identityRefExec(t, backend.DB, `CREATE TABLE clone(LIKE i INCLUDING IDENTITY)`, 0)
			identityRefExec(t, backend.DB, `INSERT INTO clone DEFAULT VALUES`, 1)
			identityRefRows(t, backend.DB, `SELECT * FROM clone`, [][]int64{{1}})
		})
	}
}
