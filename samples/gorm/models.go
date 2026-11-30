// Package shop stores customers, products and orders in PostgreSQL with GORM.
package shop

import "time"

type Customer struct {
	ID    int64
	Email string
	Name  string
}

type Product struct {
	ID         int64
	SKU        string
	Name       string
	PriceCents int64
	Stock      int
}

type Order struct {
	ID         int64
	CustomerID int64
	Customer   Customer
	CreatedAt  time.Time `gorm:"autoCreateTime:false;default:now()"`
	Lines      []OrderLine
}

type OrderLine struct {
	OrderID    int64 `gorm:"primaryKey;autoIncrement:false"`
	ProductID  int64 `gorm:"primaryKey;autoIncrement:false"`
	Product    Product
	Quantity   int
	PriceCents int64
}
