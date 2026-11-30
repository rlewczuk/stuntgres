package shop

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func addCustomer(t *testing.T, s *Store, email string) int64 {
	t.Helper()
	id, err := s.AddCustomer(t.Context(), email, "Test")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addProduct(t *testing.T, s *Store, sku string, priceCents int64, stock int) int64 {
	t.Helper()
	id, err := s.AddProduct(t.Context(), sku, "Test", priceCents, stock)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func wantStock(t *testing.T, s *Store, productID int64, want int) {
	t.Helper()
	got, err := s.Stock(t.Context(), productID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("stock of product %d = %d, want %d", productID, got, want)
	}
}

func TestAddCustomerRejectsDuplicateEmail(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	addCustomer(t, s, "ada@example.com")

	_, err := s.AddCustomer(t.Context(), "ada@example.com", "Other")
	if !errors.Is(err, ErrDuplicateEmail) {
		t.Fatalf("error = %v, want ErrDuplicateEmail", err)
	}
}

func TestAddProductRejectsNegativePrice(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	// The CHECK constraint of the real schema is what rejects the row.
	_, err := s.AddProduct(t.Context(), "pen", "Pen", -1, 1)
	if got := sqlState(err); got != "23514" {
		t.Fatalf("SQLSTATE = %q, want 23514 (%v)", got, err)
	}
}

func TestPlaceOrder(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	customer := addCustomer(t, s, "ada@example.com")
	pen := addProduct(t, s, "pen", 250, 5)

	order, err := s.PlaceOrder(t.Context(), customer, []Item{{ProductID: pen, Quantity: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []OrderLine{{ProductID: pen, Quantity: 2, PriceCents: 250}}; !slices.Equal(order.Lines, want) {
		t.Errorf("lines = %v, want %v", order.Lines, want)
	}
	if age := time.Since(order.CreatedAt); age < -time.Minute || age > time.Minute {
		t.Errorf("created at %v, want now", order.CreatedAt)
	}
	wantStock(t, s, pen, 3)
}

func TestPlaceOrderRollsBackWhenOutOfStock(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	customer := addCustomer(t, s, "ada@example.com")
	pen := addProduct(t, s, "pen", 250, 5)
	ink := addProduct(t, s, "ink", 100, 1)

	_, err := s.PlaceOrder(t.Context(), customer, []Item{
		{ProductID: pen, Quantity: 1},
		{ProductID: ink, Quantity: 2},
	})
	if !errors.Is(err, ErrOutOfStock) {
		t.Fatalf("error = %v, want ErrOutOfStock", err)
	}
	wantStock(t, s, pen, 5)
	wantStock(t, s, ink, 1)
	totals, err := s.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []CustomerTotal{{Email: "ada@example.com"}}; !slices.Equal(totals, want) {
		t.Errorf("totals = %v, want %v", totals, want)
	}
}

func TestPlaceOrderRejectsUnknownCustomer(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	_, err := s.PlaceOrder(t.Context(), 42, nil)
	if got := sqlState(err); got != "23503" {
		t.Fatalf("SQLSTATE = %q, want 23503 (%v)", got, err)
	}
}

func TestPlaceOrderRejectsUnknownProduct(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	customer := addCustomer(t, s, "ada@example.com")

	_, err := s.PlaceOrder(t.Context(), customer, []Item{{ProductID: 42, Quantity: 1}})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestTotals(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ada := addCustomer(t, s, "ada@example.com")
	grace := addCustomer(t, s, "grace@example.com")
	pen := addProduct(t, s, "pen", 250, 10)
	ink := addProduct(t, s, "ink", 100, 10)
	for _, o := range []struct {
		customer int64
		items    []Item
	}{
		{ada, []Item{{ProductID: ink, Quantity: 1}}},
		{grace, []Item{{ProductID: pen, Quantity: 2}, {ProductID: ink, Quantity: 1}}},
		{grace, []Item{{ProductID: ink, Quantity: 1}}},
	} {
		if _, err := s.PlaceOrder(t.Context(), o.customer, o.items); err != nil {
			t.Fatal(err)
		}
	}

	totals, err := s.Totals(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []CustomerTotal{
		{Email: "grace@example.com", Orders: 2, TotalCents: 700},
		{Email: "ada@example.com", Orders: 1, TotalCents: 100},
	}
	if !slices.Equal(totals, want) {
		t.Errorf("totals = %v, want %v", totals, want)
	}
}
