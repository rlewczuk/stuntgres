package enginetests

import (
	"context"
	"errors"
	"strings"
	"stuntgres/internal/engine/hostroutine"
	"testing"
)

func registryDefinition() hostroutine.LanguageDefinition {
	return hostroutine.LanguageDefinition{Provider: "unit-provider", ABIVersion: "integer-v1", Name: "unit_host", HandlerName: hostroutine.Name{Schema: "public", Name: "unit_handler"}, Handler: func(ctx context.Context, p hostroutine.ProgramFunc, args []hostroutine.Object) (hostroutine.Object, error) {
		return p(ctx, args)
	}, Conversions: []hostroutine.ConversionDefinition{{ID: "integer", Type: hostroutine.Int8, Bootstrap: true, FromName: hostroutine.Name{Schema: "public", Name: "unit_from"}, ToName: hostroutine.Name{Schema: "public", Name: "unit_to"}, FromSQL: func(_ context.Context, v hostroutine.SQLValue) (hostroutine.Object, error) {
		if v.Null {
			return hostroutine.Object{Null: true}, nil
		}
		return hostroutine.Object{Value: v.Int64}, nil
	}, ToSQL: func(_ context.Context, v hostroutine.Object) (hostroutine.SQLValue, error) {
		if v.Null {
			return hostroutine.SQLValue{Type: hostroutine.Int8, Null: true}, nil
		}
		n, ok := v.Value.(int64)
		if !ok {
			return hostroutine.SQLValue{}, errors.New("not an integer object")
		}
		return hostroutine.SQLValue{Type: hostroutine.Int8, Int64: n}, nil
	}}}, Programs: []hostroutine.ProgramDefinition{{ID: "increment", Version: "1", Inputs: []hostroutine.Type{hostroutine.Int8}, Result: hostroutine.Int8, Execute: func(_ context.Context, args []hostroutine.Object) (hostroutine.Object, error) {
		n, ok := args[0].Value.(int64)
		if !ok {
			return hostroutine.Object{}, errors.New("wrong object")
		}
		return hostroutine.Object{Value: n + 1}, nil
	}}}}
}
func TestHostRegistryOwnership(t *testing.T) {
	original := registryDefinition()
	r, err := hostroutine.New(original)
	if err != nil {
		t.Fatal(err)
	}
	original.Programs[0].Inputs[0] = hostroutine.Text
	original.Conversions[0].ID = "mutated"
	p := r.Program("increment")
	if p == nil || p.Runtime() != r || r.Conversion("integer").Runtime() != r {
		t.Fatal("immutable token ownership lost")
	}
	copy := r.Definition()
	copy.Programs[0].Inputs[0] = hostroutine.Text
	copy.Conversions[0].Type = hostroutine.Text
	if p.Definition().Inputs[0] != hostroutine.Int8 || r.Conversion("integer").Definition().Type != hostroutine.Int8 || r.Conversion("integer").Definition().ID != "integer" {
		t.Fatal("registration backing escaped")
	}
	conversion := r.Conversion("integer")
	result, err := p.Invoke(context.Background(), []hostroutine.SQLValue{{Type: hostroutine.Int8, Int64: 7}}, []*hostroutine.Conversion{conversion}, conversion, nil)
	if err != nil || result.Type != hostroutine.Int8 || result.Int64 != 8 {
		t.Fatal(result, err)
	}
	fresh, err := hostroutine.New(registryDefinition())
	if err != nil {
		t.Fatal(err)
	}
	if fresh == r || fresh.Program("increment") == p || fresh.Conversion("integer") == r.Conversion("integer") || fresh.Fingerprint() != r.Fingerprint() {
		t.Fatal("fresh logical registration reused source tokens or changed stable identity")
	}
	for _, modify := range []func(*hostroutine.LanguageDefinition){func(d *hostroutine.LanguageDefinition) { d.Handler = nil }, func(d *hostroutine.LanguageDefinition) { d.Programs[0].Execute = nil }, func(d *hostroutine.LanguageDefinition) { d.Conversions = append(d.Conversions, d.Conversions[0]) }, func(d *hostroutine.LanguageDefinition) { d.Programs[0].Inputs[0] = hostroutine.Type("unsupported") }, func(d *hostroutine.LanguageDefinition) {
		d.Defaults = []hostroutine.DefaultDefinition{{Type: hostroutine.Int8, FromID: "absent"}}
	}} {
		d := registryDefinition()
		modify(&d)
		if _, err := hostroutine.New(d); err == nil {
			t.Fatal("invalid registration accepted")
		}
	}
	d := registryDefinition()
	d.ABIVersion = "integer-v2"
	incompatible, err := hostroutine.New(d)
	if err != nil {
		t.Fatal(err)
	}
	if incompatible.Fingerprint() == r.Fingerprint() {
		t.Fatal("ABI mismatch lost")
	}
	for _, modify := range []func(*hostroutine.LanguageDefinition){func(d *hostroutine.LanguageDefinition) { d.Name = strings.Repeat("x", 64) }, func(d *hostroutine.LanguageDefinition) { d.HandlerName.Schema = "bad\x00schema" }, func(d *hostroutine.LanguageDefinition) { d.Provider = string([]byte{0xff}) }, func(d *hostroutine.LanguageDefinition) { d.Programs[0].ID = "bad\x00program" }} {
		d := registryDefinition()
		modify(&d)
		if _, err := hostroutine.New(d); err == nil {
			t.Fatal("unrepresentable native registration accepted")
		}
	}
	// Exercise the real Invoke unwind: a handler retaining its lent capability
	// receives an ended-invocation error and its lent argument backing is empty.
	var retained hostroutine.ProgramFunc
	var retainedArgs []hostroutine.Object
	calls := 0
	lending := registryDefinition()
	originalProgram := lending.Programs[0].Execute
	lending.Programs[0].Execute = func(ctx context.Context, args []hostroutine.Object) (hostroutine.Object, error) {
		calls++
		return originalProgram(ctx, args)
	}
	lending.Handler = func(ctx context.Context, program hostroutine.ProgramFunc, args []hostroutine.Object) (hostroutine.Object, error) {
		retained = program
		retainedArgs = args
		return program(ctx, args)
	}
	lender, err := hostroutine.New(lending)
	if err != nil {
		t.Fatal(err)
	}
	token := lender.Conversion("integer")
	if _, err = lender.Program("increment").Invoke(context.Background(), []hostroutine.SQLValue{{Type: hostroutine.Int8, Int64: 7}}, []*hostroutine.Conversion{token}, token, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(retainedArgs) != 1 || retainedArgs[0].Value != nil || retainedArgs[0].Null {
		t.Fatal("handler retained live argument backing")
	}
	if _, err = retained(context.Background(), []hostroutine.Object{{Value: int64(99)}}); err == nil || calls != 1 {
		t.Fatal("retained handler capability executed outside invocation", calls, err)
	}
}
