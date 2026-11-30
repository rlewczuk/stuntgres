// Command shop migrates the database at MIGRATION_DATABASE_URL as shop_owner,
// then places one order at DATABASE_URL as shop_app. bootstrap.sql must already
// have created both roles.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	shop "example.com/shop-gorm"
)

func main() {
	ctx := context.Background()
	if err := migrate(ctx); err != nil {
		log.Fatal(err)
	}
	if err := placeOrder(ctx); err != nil {
		log.Fatal(err)
	}
}

func migrate(ctx context.Context) error {
	db, err := sql.Open("pgx", os.Getenv("MIGRATION_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	return shop.Migrate(ctx, db)
}

func placeOrder(ctx context.Context) error {
	db, err := gorm.Open(postgres.Open(os.Getenv("DATABASE_URL")), &gorm.Config{})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	store := shop.NewStore(db)

	// A unique suffix lets the command run more than once on one database.
	suffix := time.Now().UnixNano()
	customer, err := store.AddCustomer(ctx, fmt.Sprintf("ada-%d@example.com", suffix), "Ada")
	if err != nil {
		return err
	}
	pen := shop.Product{SKU: "pen", Name: "Pen", PriceCents: 250, Stock: 10}
	if err := store.SaveProduct(ctx, &pen); err != nil {
		return err
	}
	placed, err := store.PlaceOrder(ctx, customer.ID, []shop.Item{{ProductID: pen.ID, Quantity: 2}})
	if err != nil {
		return err
	}
	order, err := store.Order(ctx, placed.ID)
	if err != nil {
		return err
	}
	fmt.Printf("order %d for %s placed at %s\n", order.ID, order.Customer.Email, order.CreatedAt.Format(time.RFC3339))
	for _, line := range order.Lines {
		fmt.Printf("  %s: %d x %d cents\n", line.Product.SKU, line.Quantity, line.PriceCents)
	}
	return nil
}
