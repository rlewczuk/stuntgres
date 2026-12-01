package sqltype

import (
	"context"
	"errors"
	"testing"
)

type deferredProbe struct {
	err   error
	value Value
	reads int
}

func (p *deferredProbe) ResolveDeferred(_ context.Context, row []Value, field int) (Value, error) {
	p.reads++
	if p.err != nil {
		return Value{}, p.err
	}
	return row[field], nil
}

func TestDeferredCell(t *testing.T) {
	integer, text := citextUnitType(t, Int4), citextUnitType(t, Text)
	first, err := Integer(integer, 7)
	if err != nil {
		t.Fatal(err)
	}
	probe := &deferredProbe{}
	row := &DeferredRow{Resolver: probe, Row: []Value{first, String(text, "x")}}
	cell := Deferred(row, 1)
	copied := cell
	if !copied.IsDeferred() || copied.ValidResult(text.Usage()) || copied.Type() != nil {
		t.Fatal("cell is a SQL datum")
	}
	if owner, field := copied.DeferredRow(); owner != row || field != 1 {
		t.Fatal("cell lost its row", owner, field)
	}
	value, err := copied.ResolveDeferred(context.Background())
	if err != nil || !value.ValidResult(text.Usage()) || probe.reads != 1 {
		t.Fatal(value, err, probe.reads)
	}
	if value, err := first.ResolveDeferred(context.Background()); err != nil || value != first || first.IsDeferred() {
		t.Fatal("datum was not returned unchanged", value, err)
	}
	probe.err = errors.New("field failed")
	if _, err := cell.ResolveDeferred(context.Background()); err != probe.err {
		t.Fatal(err)
	}
	var zero Value
	if zero.IsDeferred() {
		t.Fatal("zero value is deferred")
	}
}
