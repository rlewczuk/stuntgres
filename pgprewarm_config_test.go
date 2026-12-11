package stuntgres

import (
	"errors"
	"math"
	"testing"
)

func TestPgPrewarmConfiguration(t *testing.T) {
	d := NewDriver()
	for _, config := range []PgPrewarmConfig{
		{IntervalSeconds: -1},
		{IntervalSeconds: math.MaxInt32/1000 + 1},
		{Disabled: true},
	} {
		err := d.ConfigurePgPrewarm(config)
		var diagnostic interface{ SQLState() string }
		if err == nil || errors.As(err, &diagnostic) {
			t.Fatalf("invalid host configuration %+v: %v", config, err)
		}
	}
	if err := d.ConfigurePgPrewarm(PgPrewarmConfig{IntervalSeconds: math.MaxInt32 / 1000}); err != nil {
		t.Fatal("maximum interval", err)
	}
	if err := d.ConfigurePgPrewarm(PgPrewarmConfig{}); err == nil {
		t.Fatal("duplicate configuration accepted")
	}
	if _, err := d.OpenConnector("prewarm-bounds"); err != nil {
		t.Fatal(err)
	}

	var other Driver
	if err := other.ConfigurePgPrewarm(PgPrewarmConfig{Preload: true}); err != nil {
		t.Fatal("explicit zero interval on a second Driver", err)
	}
	if _, err := other.OpenConnector("prewarm-bounds"); err != nil {
		t.Fatal(err)
	}

	frozen := NewDriver()
	if _, err := frozen.OpenConnector("prewarm-freeze"); err != nil {
		t.Fatal(err)
	}
	if err := frozen.ConfigurePgPrewarm(PgPrewarmConfig{Preload: true, Disabled: true}); err == nil {
		t.Fatal("first connector must freeze configuration without Ping")
	}
}
