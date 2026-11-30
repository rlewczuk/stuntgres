// Command shop places one order in the PostgreSQL database at DATABASE_URL,
// which must already contain schema.sql.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	shop "example.com/shop-simple"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	db, err := sql.Open("pgx", os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	store := shop.NewStore(db)

	// A unique suffix lets the command run more than once on one database.
	suffix := time.Now().UnixNano()
	customer, err := store.AddCustomer(ctx, fmt.Sprintf("ada-%d@example.com", suffix), "Ada")
	if err != nil {
		return err
	}
	pen, err := store.AddProduct(ctx, fmt.Sprintf("pen-%d", suffix), "Pen", 250, 10)
	if err != nil {
		return err
	}
	order, err := store.PlaceOrder(ctx, customer, []shop.Item{{ProductID: pen, Quantity: 2}})
	if err != nil {
		return err
	}
	fmt.Printf("order %d placed at %s\n", order.ID, order.CreatedAt.Format(time.RFC3339))
	for _, line := range order.Lines {
		fmt.Printf("  product %d: %d x %d cents\n", line.ProductID, line.Quantity, line.PriceCents)
	}
	return nil
}
