package shop

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrDuplicateEmail = errors.New("email is already registered")
	ErrOutOfStock     = errors.New("not enough stock")
	ErrNotFound       = errors.New("not found")
)

type Item struct {
	ProductID int64
	Quantity  int
}

// Store works with any PostgreSQL pool opened through GORM.
type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) AddCustomer(ctx context.Context, email, name string) (Customer, error) {
	customer := Customer{Email: email, Name: name}
	err := s.db.WithContext(ctx).Create(&customer).Error
	if sqlState(err) == "23505" {
		return Customer{}, ErrDuplicateEmail
	}
	return customer, err
}

// SaveProduct adds a product, or updates the one with the same SKU.
func (s *Store) SaveProduct(ctx context.Context, product *Product) error {
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "sku"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "price_cents", "stock"}),
	}).Create(product).Error
}

func (s *Store) Product(ctx context.Context, sku string) (Product, error) {
	var product Product
	err := s.db.WithContext(ctx).Where("sku = ?", sku).First(&product).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Product{}, ErrNotFound
	}
	return product, err
}

// PlaceOrder takes the items from stock and records the order, or does nothing.
func (s *Store) PlaceOrder(ctx context.Context, customerID int64, items []Item) (Order, error) {
	order := Order{CustomerID: customerID}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, item := range items {
			var product Product
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&product, item.ProductID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("product %d: %w", item.ProductID, ErrNotFound)
			}
			if err != nil {
				return err
			}
			if product.Stock < item.Quantity {
				return fmt.Errorf("product %d: %w", item.ProductID, ErrOutOfStock)
			}
			err = tx.Model(&product).Update("stock", gorm.Expr("stock - ?", item.Quantity)).Error
			if err != nil {
				return err
			}
			order.Lines = append(order.Lines, OrderLine{
				ProductID: product.ID, Quantity: item.Quantity, PriceCents: product.PriceCents,
			})
		}
		return tx.Create(&order).Error
	})
	if err != nil {
		return Order{}, err
	}
	return order, nil
}

// Order loads an order with its customer, lines and products.
func (s *Store) Order(ctx context.Context, id int64) (Order, error) {
	var order Order
	err := s.db.WithContext(ctx).
		Preload("Customer").
		Preload("Lines", func(db *gorm.DB) *gorm.DB { return db.Order("product_id") }).
		Preload("Lines.Product").
		First(&order, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Order{}, ErrNotFound
	}
	return order, err
}

type CustomerTotal struct {
	Email      string
	Orders     int
	TotalCents int64
}

// Totals reports what every customer has ordered, biggest spender first.
func (s *Store) Totals(ctx context.Context) ([]CustomerTotal, error) {
	var totals []CustomerTotal
	err := s.db.WithContext(ctx).Raw(`
		SELECT c.email, count(DISTINCT o.id) AS orders,
			coalesce(sum(l.quantity * l.price_cents), 0) AS total_cents
		FROM customers c
		LEFT JOIN orders o ON o.customer_id = c.id
		LEFT JOIN order_lines l ON l.order_id = o.id
		GROUP BY c.id
		ORDER BY total_cents DESC, c.id`).Scan(&totals).Error
	return totals, err
}

func sqlState(err error) string {
	var e interface{ SQLState() string }
	if errors.As(err, &e) {
		return e.SQLState()
	}
	return ""
}
