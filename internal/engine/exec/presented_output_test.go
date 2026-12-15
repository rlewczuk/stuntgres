package exec

import (
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type testXMLDiag struct {
	warnings []string
}

func (d *testXMLDiag) XMLInputDiagnostic(err sqlstate.Error) sqlstate.Error { return err }
func (d *testXMLDiag) XMLInputWarning(err sqlstate.Error) {
	d.warnings = append(d.warnings, err.Message)
}

type uncomparableXMLDiag struct {
	fn func(sqlstate.Error)
}

func (d uncomparableXMLDiag) XMLInputDiagnostic(err sqlstate.Error) sqlstate.Error { return err }
func (d uncomparableXMLDiag) XMLInputWarning(err sqlstate.Error) {
	if d.fn != nil {
		d.fn(err)
	}
}

func TestPresentedOutputHandlesUncomparableXMLInput(t *testing.T) {
	var got []string
	ctx := &Context{}
	ctx.Input.XMLInput = uncomparableXMLDiag{fn: func(err sqlstate.Error) {
		got = append(got, err.Message)
	}}
	out1 := ctx.presentedOutput()
	out2 := ctx.presentedOutput()
	out1.XMLNotice(sqlstate.Error{Message: "u1"})
	out2.XMLNotice(sqlstate.Error{Message: "u2"})
	if len(got) != 2 || got[0] != "u1" || got[1] != "u2" {
		t.Fatalf("got = %v, want [u1 u2]", got)
	}
}

func TestPresentedOutputCachesAndInvalidatesXMLNotice(t *testing.T) {
	first := &testXMLDiag{}
	second := &testXMLDiag{}
	ctx := &Context{}
	ctx.Input.XMLInput = first

	out1 := ctx.presentedOutput()
	out2 := ctx.presentedOutput()
	if out1.XMLNotice == nil || out2.XMLNotice == nil {
		t.Fatal("expected non-nil XMLNotice")
	}
	out1.XMLNotice(sqlstate.Error{Message: "w1"})
	out2.XMLNotice(sqlstate.Error{Message: "w2"})
	if len(first.warnings) != 2 || first.warnings[0] != "w1" || first.warnings[1] != "w2" {
		t.Fatalf("first.warnings = %v, want [w1 w2]", first.warnings)
	}

	// Swapping Input.XMLInput must invalidate the cached method value.
	ctx.Input.XMLInput = second
	out3 := ctx.presentedOutput()
	if out3.XMLNotice == nil {
		t.Fatal("expected non-nil XMLNotice after swap")
	}
	out3.XMLNotice(sqlstate.Error{Message: "w3"})
	if len(first.warnings) != 2 || len(second.warnings) != 1 || second.warnings[0] != "w3" {
		t.Fatalf("after swap: first=%v second=%v", first.warnings, second.warnings)
	}
	var _ sqltype.XMLInputDiagnostics = first
}
