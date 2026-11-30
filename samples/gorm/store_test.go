package shop

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func addCustomer(t *testing.T, s *Store, email string) Customer {
	t.Helper()
	customer, err := s.AddCustomer(t.Context(), email, "Test")
	if err != nil {
		t.Fatal(err)
	}
	return customer
}

func addProduct(t *testing.T, s *Store, sku string, priceCents int64, stock int) Product {
	t.Helper()
	product := Product{SKU: sku, Name: "Test", PriceCents: priceCents, Stock: stock}
	if err := s.SaveProduct(t.Context(), &product); err != nil {
		t.Fatal(err)
	}
	return product
}

func wantStock(t *testing.T, s *Store, sku string, want int) {
	t.Helper()
	product, err := s.Product(t.Context(), sku)
	if err != nil {
		t.Fatal(err)
	}
	if product.Stock != want {
		t.Errorf("stock of %s = %d, want %d", sku, product.Stock, want)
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

func TestSaveProductUpdatesExistingSKU(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	first := addProduct(t, s, "pen", 250, 5)
	second := addProduct(t, s, "pen", 300, 9)

	if second.ID != first.ID {
		t.Errorf("id = %d, want %d", second.ID, first.ID)
	}
	got, err := s.Product(t.Context(), "pen")
	if err != nil {
		t.Fatal(err)
	}
	if got != second {
		t.Errorf("product = %+v, want %+v", got, second)
	}
}

func TestSaveProductRejectsNegativePrice(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	// The CHECK constraint of the migrated schema is what rejects the row.
	err := s.SaveProduct(t.Context(), &Product{SKU: "pen", Name: "Pen", PriceCents: -1})
	if got := sqlState(err); got != "23514" {
		t.Fatalf("SQLSTATE = %q, want 23514 (%v)", got, err)
	}
}

func TestProductNotFound(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	if _, err := s.Product(t.Context(), "pen"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestPlaceOrder(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ada := addCustomer(t, s, "ada@example.com")
	pen := addProduct(t, s, "pen", 250, 5)

	placed, err := s.PlaceOrder(t.Context(), ada.ID, []Item{{ProductID: pen.ID, Quantity: 2}})
	if err != nil {
		t.Fatal(err)
	}
	order, err := s.Order(t.Context(), placed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if order.Customer != ada {
		t.Errorf("customer = %+v, want %+v", order.Customer, ada)
	}
	if age := time.Since(order.CreatedAt); age < -time.Minute || age > time.Minute {
		t.Errorf("created at %v, want now", order.CreatedAt)
	}
	pen.Stock = 3
	want := []OrderLine{{OrderID: order.ID, ProductID: pen.ID, Product: pen, Quantity: 2, PriceCents: 250}}
	if !slices.Equal(order.Lines, want) {
		t.Errorf("lines = %+v, want %+v", order.Lines, want)
	}
}

func TestPlaceOrderRollsBackWhenOutOfStock(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ada := addCustomer(t, s, "ada@example.com")
	pen := addProduct(t, s, "pen", 250, 5)
	ink := addProduct(t, s, "ink", 100, 1)

	_, err := s.PlaceOrder(t.Context(), ada.ID, []Item{
		{ProductID: pen.ID, Quantity: 1},
		{ProductID: ink.ID, Quantity: 2},
	})
	if !errors.Is(err, ErrOutOfStock) {
		t.Fatalf("error = %v, want ErrOutOfStock", err)
	}
	wantStock(t, s, "pen", 5)
	wantStock(t, s, "ink", 1)
}

func TestPlaceOrderRejectsUnknownCustomer(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	pen := addProduct(t, s, "pen", 250, 5)

	_, err := s.PlaceOrder(t.Context(), 42, []Item{{ProductID: pen.ID, Quantity: 1}})
	if got := sqlState(err); got != "23503" {
		t.Fatalf("SQLSTATE = %q, want 23503 (%v)", got, err)
	}
	wantStock(t, s, "pen", 5)
}

func TestTotals(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ada := addCustomer(t, s, "ada@example.com")
	grace := addCustomer(t, s, "grace@example.com")
	pen := addProduct(t, s, "pen", 250, 10)
	ink := addProduct(t, s, "ink", 100, 10)
	for _, o := range []struct {
		customer Customer
		items    []Item
	}{
		{ada, []Item{{ProductID: ink.ID, Quantity: 1}}},
		{grace, []Item{{ProductID: pen.ID, Quantity: 2}, {ProductID: ink.ID, Quantity: 1}}},
		{grace, []Item{{ProductID: ink.ID, Quantity: 1}}},
	} {
		if _, err := s.PlaceOrder(t.Context(), o.customer.ID, o.items); err != nil {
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
