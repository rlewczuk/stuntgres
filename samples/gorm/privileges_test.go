package shop

import (
	"testing"

	"gorm.io/gorm"
)

func TestAppRoleIsDenied(t *testing.T) {
	t.Parallel()
	db := newTestDB(t).WithContext(t.Context())

	var count int64
	for name, err := range map[string]error{
		"create a table":         db.Exec("CREATE TABLE notes (body text)").Error,
		"delete orders":          db.Where("id > ?", 0).Delete(&Order{}).Error,
		"read migration history": db.Table("goose_db_version").Count(&count).Error,
	} {
		if got := sqlState(err); got != "42501" {
			t.Errorf("%s: SQLSTATE = %q, want 42501 (%v)", name, got, err)
		}
	}
}

func TestAppRoleIsNotSuperuser(t *testing.T) {
	t.Parallel()
	db := newTestDB(t).WithContext(t.Context())

	var role struct {
		Rolname  string
		Rolsuper bool
	}
	err := db.Raw("SELECT rolname, rolsuper FROM pg_roles WHERE rolname = current_user").Scan(&role).Error
	if err != nil {
		t.Fatal(err)
	}
	if role.Rolname != "shop_app" || role.Rolsuper {
		t.Errorf("role = %+v, want shop_app without superuser", role)
	}
}

// A denied statement aborts the transaction it runs in, nothing else.
func TestDenialRollsBackTransaction(t *testing.T) {
	t.Parallel()
	db := newTestDB(t).WithContext(t.Context())

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&Customer{Email: "ada@example.com", Name: "Ada"}).Error; err != nil {
			return err
		}
		return tx.Where("id > ?", 0).Delete(&Order{}).Error
	})
	if got := sqlState(err); got != "42501" {
		t.Fatalf("SQLSTATE = %q, want 42501 (%v)", got, err)
	}
	var customers int64
	if err := db.Model(&Customer{}).Count(&customers).Error; err != nil {
		t.Fatal(err)
	}
	if customers != 0 {
		t.Errorf("customers = %d, want 0", customers)
	}
}
