package shop

import (
	"database/sql"
	_ "embed"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"stuntgres"
)

//go:embed bootstrap.sql
var bootstrapSQL string

// newOwnerDB returns a pool connected as shop_owner, with the driver that owns
// the database. A new driver owns a new in-memory cluster, so even the roles
// created by bootstrap.sql are private to the test.
func newOwnerDB(t *testing.T) (*stuntgres.Driver, *sql.DB) {
	t.Helper()
	driver := stuntgres.NewDriver()
	// OpenConnector connects as the superuser postgres.
	connector, err := driver.OpenConnector("shop")
	if err != nil {
		t.Fatal(err)
	}
	admin := sql.OpenDB(connector)
	t.Cleanup(func() { admin.Close() })
	if _, err := admin.ExecContext(t.Context(), bootstrapSQL); err != nil {
		t.Fatal(err)
	}
	return driver, openAs(t, driver, "shop_owner")
}

// openAs connects to the same database as another role, without a password.
// The role's privileges apply exactly as in production.
func openAs(t *testing.T, driver *stuntgres.Driver, role string) *sql.DB {
	t.Helper()
	connector, err := driver.OpenConnectorAs("shop", role)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	return db
}

// newTestDB returns a migrated database, seen through GORM as shop_app.
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	driver, owner := newOwnerDB(t)
	if err := Migrate(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	// Conn hands GORM the stuntgres pool in place of a DSN.
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: openAs(t, driver, "shop_app")}),
		&gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(newTestDB(t))
}
