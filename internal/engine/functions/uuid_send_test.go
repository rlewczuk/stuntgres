package functions

import (
	"context"
	"errors"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
	"testing"
)

func uuidSendUnitNode(t *testing.T, arg expr.Expr) UUIDSend {
	t.Helper()
	types := inspectCarrierTypes()
	node, err := NewUUIDSend(expr.Info{Usage: types[sqltype.Bytea].Usage()}, arg)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func TestUUIDSendVectors(t *testing.T) {
	types := inspectCarrierTypes()
	uuidDesc := types[sqltype.UUID]
	inputs := [][16]byte{
		{},
		{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		{0x01, 0x8f, 0x0a, 0x00, 0x00, 0x00, 0x70, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		{0x00, 0x01, 0x7f, 0x80, 0xfe, 0xff, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80, 0x90, 0xa0},
	}
	for _, want := range inputs {
		value, err := sqltype.UUIDValue(uuidDesc, want)
		if err != nil {
			t.Fatal(err)
		}
		order := []int{}
		arg := stringUnitArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: value, order: &order}
		node := uuidSendUnitNode(t, arg)
		got, err := node.Eval(&stringUnitContext{Context: context.Background()})
		if err != nil || got.Type() != node.Usage.Type || len(order) != 1 {
			t.Fatal(want, got, err, order)
		}
		raw, err := got.Binary()
		if err != nil || raw != string(want[:]) {
			t.Fatalf("%x: binary %x err=%v", want, []byte(raw), err)
		}
	}
	parsed, err := uuidDesc.Input(context.Background(), "018f0a00-0000-7000-8000-000000000000", -1)
	if err != nil {
		t.Fatal(err)
	}
	order := []int{}
	node := uuidSendUnitNode(t, stringUnitArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: parsed, order: &order})
	got, err := node.Eval(&stringUnitContext{Context: context.Background()})
	if raw, binaryErr := got.Binary(); err != nil || binaryErr != nil || raw != string(inputs[2][:]) {
		t.Fatalf("parsed UUID bytes %x %v %v", []byte(raw), err, binaryErr)
	}
}

func TestUUIDSendStrictDemand(t *testing.T) {
	types := inspectCarrierTypes()
	uuidDesc := types[sqltype.UUID]
	value, err := sqltype.UUIDValue(uuidDesc, [16]byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	order := []int{}
	arg := stringUnitArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: value, order: &order}
	node := uuidSendUnitNode(t, arg)
	got, err := node.Eval(&stringUnitContext{Context: context.Background()})
	if err != nil || got.IsNull() || len(order) != 1 {
		t.Fatal(got, err, order)
	}
	arg.value = sqltype.Null(uuidDesc)
	node = uuidSendUnitNode(t, arg)
	order = nil
	got, err = node.Eval(&stringUnitContext{Context: context.Background()})
	if err != nil || !got.IsNull() || got.Type() != node.Usage.Type || len(order) != 1 {
		t.Fatal(got, err, order)
	}
	failure := errors.New("uuid send child error")
	arg.value = value
	arg.err = failure
	node = uuidSendUnitNode(t, arg)
	if _, err := node.Eval(&stringUnitContext{Context: context.Background()}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	arg.err = nil
	arg.value = sqltype.Null(uuidDesc)
	arg.literal = true
	node = uuidSendUnitNode(t, arg)
	order = nil
	got, err = node.Eval(&stringUnitContext{Context: context.Background()})
	if err != nil || !got.IsNull() || len(order) != 0 {
		t.Fatal(got, err, order)
	}
}

type uuidSendCancelArgument struct {
	expr.Info
	value  sqltype.Value
	cancel context.CancelFunc
	calls  int
}

func (a *uuidSendCancelArgument) ResultUsage() sqltype.Usage { return a.Info.Usage }
func (a *uuidSendCancelArgument) Eval(expr.Context) (sqltype.Value, error) {
	a.calls++
	a.cancel()
	return a.value, nil
}

func TestUUIDSendCancellation(t *testing.T) {
	types := inspectCarrierTypes()
	uuidDesc := types[sqltype.UUID]
	value, err := sqltype.UUIDValue(uuidDesc, [16]byte{0xff})
	if err != nil {
		t.Fatal(err)
	}
	order := []int{}
	node := uuidSendUnitNode(t, stringUnitArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: value, order: &order})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := node.Eval(&stringUnitContext{Context: ctx}); !errors.Is(err, context.Canceled) || len(order) != 0 {
		t.Fatal(err, order)
	}
	ctx, cancel = context.WithCancel(context.Background())
	arg := &uuidSendCancelArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: value, cancel: cancel}
	node = uuidSendUnitNode(t, arg)
	if _, err := node.Eval(&stringUnitContext{Context: ctx}); !errors.Is(err, context.Canceled) || arg.calls != 1 {
		t.Fatal(err, arg.calls)
	}
}

func TestUUIDSendProperties(t *testing.T) {
	types := inspectCarrierTypes()
	uuidDesc := types[sqltype.UUID]
	value, err := sqltype.UUIDValue(uuidDesc, [16]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	order := []int{}
	arg := stringUnitArgument{Info: expr.Info{Usage: uuidDesc.Usage()}, value: value, order: &order}
	node := uuidSendUnitNode(t, arg)
	if expr.IntrinsicProperties(expr.ExactImmutable).Volatility != expr.Immutable || node.IntrinsicVolatility() != expr.Immutable || expr.StrictNull(node) != expr.StrictAfter || node.Validate() != nil {
		t.Fatal("invalid intrinsic properties")
	}
	bad := node
	bad.Arg = nil
	if bad.Validate() == nil {
		t.Fatal("missing argument accepted")
	}
	bad = node
	bad.Usage = types[sqltype.UUID].Usage()
	if bad.Validate() == nil {
		t.Fatal("wrong result accepted")
	}
	bad = node
	bad.Arg = stringUnitArgument{Info: expr.Info{Usage: types[sqltype.Text].Usage()}, value: value, order: &order}
	if bad.Validate() == nil {
		t.Fatal("wrong argument accepted")
	}
	bad = node
	bad.Usage = types[sqltype.Bytea].Usage()
	bad.Usage.Typmod = 1
	if bad.Validate() == nil {
		t.Fatal("malformed result accepted")
	}
}
