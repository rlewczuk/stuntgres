package enginetests

import (
	"strings"
	"stuntgres/internal/engine/hostroutine"
	"testing"
)

func TestHostTransformManifest(t *testing.T) {
	d := registryDefinition()
	extra := d.Programs[0]
	extra.ID = "second"
	d.Programs = append(d.Programs, extra)
	d.Defaults = []hostroutine.DefaultDefinition{{Type: hostroutine.Int8, FromID: "integer", ToID: "integer"}}
	r, err := hostroutine.New(d)
	if err != nil {
		t.Fatal(err)
	}
	reordered := registryDefinition()
	reordered.Programs = []hostroutine.ProgramDefinition{extra, reordered.Programs[0]}
	reordered.Defaults = append([]hostroutine.DefaultDefinition{}, d.Defaults...)
	other, err := hostroutine.New(reordered)
	if err != nil {
		t.Fatal(err)
	}
	if r.Fingerprint() != other.Fingerprint() {
		t.Fatal("declaration order changed logical manifest")
	}
	comment := strings.TrimPrefix(strings.TrimSpace(r.ReplayComment()), "-- ")
	if !strings.HasPrefix(comment, "stuntgres-host-runtime-v2 ") {
		t.Fatal("missing strict current version", comment)
	}
	required, recognized, err := hostroutine.DecodeRequirement(comment)
	if err != nil || !recognized {
		t.Fatal("current prerequisite", recognized, err)
	}
	if err = hostroutine.ValidateRequirement(required, []*hostroutine.Runtime{other}); err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(comment, "stuntgres-host-runtime-v2 ", "stuntgres-host-runtime-v1 ", 1)
	if _, recognized, err = hostroutine.DecodeRequirement(old); !recognized || err == nil {
		t.Fatal("old selector-bearing envelope accepted", recognized, err)
	}
	for _, modify := range []func(*hostroutine.LanguageDefinition){
		func(d *hostroutine.LanguageDefinition) { d.Provider = "different" },
		func(d *hostroutine.LanguageDefinition) { d.ABIVersion = "different" },
		func(d *hostroutine.LanguageDefinition) { d.Programs[0].Version = "different" },
		func(d *hostroutine.LanguageDefinition) { d.Programs[0].Inputs[0] = hostroutine.Text },
		func(d *hostroutine.LanguageDefinition) {
			d.Conversions[0].FromSQL = nil
			d.Conversions[0].FromName = hostroutine.Name{}
			d.Defaults[0].FromID = ""
		},
		func(d *hostroutine.LanguageDefinition) { d.Defaults[0].FromID = "" },
	} {
		changed := r.Definition()
		modify(&changed)
		incompatible, err := hostroutine.New(changed)
		if err != nil {
			t.Fatal(err)
		}
		if incompatible.Fingerprint() == r.Fingerprint() {
			t.Fatal("logical incompatibility lost")
		}
		if err = hostroutine.ValidateRequirement(required, []*hostroutine.Runtime{incompatible}); err == nil {
			t.Fatal("incompatible prerequisite accepted")
		}
	}
}
