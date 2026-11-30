// Package shop stores customers, products and orders in PostgreSQL.
package shop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrDuplicateEmail = errors.New("email is already registered")
	ErrOutOfStock     = errors.New("not enough stock")
	ErrNotFound       = errors.New("not found")
)

type Order struct {
	ID         int64
	CustomerID int64
	CreatedAt  time.Time
	Lines      []OrderLine
}

type OrderLine struct {
	ProductID  int64
	Quantity   int
	PriceCents int64
}

type Item struct {
	ProductID int64
	Quantity  int
}

// Store works with any PostgreSQL pool.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) AddCustomer(ctx context.Context, email, name string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		"INSERT INTO customers (email, name) VALUES ($1, $2) RETURNING id", email, name).Scan(&id)
	if sqlState(err) == "23505" {
		return 0, ErrDuplicateEmail
	}
	return id, err
}

func (s *Store) AddProduct(ctx context.Context, sku, name string, priceCents int64, stock int) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		"INSERT INTO products (sku, name, price_cents, stock) VALUES ($1, $2, $3, $4) RETURNING id",
		sku, name, priceCents, stock).Scan(&id)
	return id, err
}

// PlaceOrder takes the items from stock and records the order, or does nothing.
func (s *Store) PlaceOrder(ctx context.Context, customerID int64, items []Item) (Order, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback()

	order := Order{CustomerID: customerID}
	err = tx.QueryRowContext(ctx,
		"INSERT INTO orders (customer_id) VALUES ($1) RETURNING id, created_at", customerID).
		Scan(&order.ID, &order.CreatedAt)
	if err != nil {
		return Order{}, err
	}
	for _, item := range items {
		line := OrderLine{ProductID: item.ProductID, Quantity: item.Quantity}
		err := tx.QueryRowContext(ctx,
			"UPDATE products SET stock = stock - $2 WHERE id = $1 RETURNING price_cents",
			item.ProductID, item.Quantity).Scan(&line.PriceCents)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return Order{}, fmt.Errorf("product %d: %w", item.ProductID, ErrNotFound)
		case sqlState(err) == "23514":
			return Order{}, fmt.Errorf("product %d: %w", item.ProductID, ErrOutOfStock)
		case err != nil:
			return Order{}, err
		}
		_, err = tx.ExecContext(ctx,
			"INSERT INTO order_lines (order_id, product_id, quantity, price_cents) VALUES ($1, $2, $3, $4)",
			order.ID, line.ProductID, line.Quantity, line.PriceCents)
		if err != nil {
			return Order{}, err
		}
		order.Lines = append(order.Lines, line)
	}
	if err := tx.Commit(); err != nil {
		return Order{}, err
	}
	return order, nil
}

func (s *Store) Stock(ctx context.Context, productID int64) (int, error) {
	var stock int
	err := s.db.QueryRowContext(ctx, "SELECT stock FROM products WHERE id = $1", productID).Scan(&stock)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return stock, err
}

type CustomerTotal struct {
	Email      string
	Orders     int
	TotalCents int64
}

// Totals reports what every customer has ordered, biggest spender first.
func (s *Store) Totals(ctx context.Context) ([]CustomerTotal, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.email, count(DISTINCT o.id), coalesce(sum(l.quantity * l.price_cents), 0)
		FROM customers c
		LEFT JOIN orders o ON o.customer_id = c.id
		LEFT JOIN order_lines l ON l.order_id = o.id
		GROUP BY c.id
		ORDER BY 3 DESC, c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var totals []CustomerTotal
	for rows.Next() {
		var t CustomerTotal
		if err := rows.Scan(&t.Email, &t.Orders, &t.TotalCents); err != nil {
			return nil, err
		}
		totals = append(totals, t)
	}
	return totals, rows.Err()
}

func sqlState(err error) string {
	var e interface{ SQLState() string }
	if errors.As(err, &e) {
		return e.SQLState()
	}
	return ""
}
