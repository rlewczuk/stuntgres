package sqltype

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestCastImplementedAdmission(t *testing.T) {
	facts := castUnitUniverse(t)
	byName := map[string]castUnitFact{}
	for _, f := range facts {
		if _, ok := byName[f.name]; ok {
			t.Fatal("duplicate unit source", f.name)
		}
		byName[f.name] = f
	}
	edges := castUnitEdges()
	isnRoles := map[string]bool{"ean13": true, "isbn": true, "isbn13": true, "ismn": true, "ismn13": true, "issn": true, "issn13": true, "upc": true}
	for role := range isnRoles {
		if _, ok := byName[role]; !ok {
			t.Fatal("missing ISN admission source", role)
		}
	}
	isnEdges := make(map[[2]string]bool)
	checked, relabels := 0, 0
	for _, edge := range edges {
		if !isnRoles[edge.source] || !isnRoles[edge.target] {
			continue
		}
		pair := [2]string{edge.source, edge.target}
		if isnEdges[pair] {
			t.Fatal("duplicate ISN direct edge", pair)
		}
		isnEdges[pair] = true
		switch {
		case edge.source == "ean13" && edge.context == 'e' && edge.method == 'f':
			checked++
		case edge.source != "ean13" && edge.context == 'a' && edge.method == 'b':
			relabels++
		default:
			t.Fatal("invalid independently specified ISN edge", edge)
		}
	}
	if len(isnEdges) != 20 || checked != 7 || relabels != 13 {
		t.Fatal("incomplete released ISN direct inventory", len(isnEdges), checked, relabels)
	}
	visited := 0
	for _, source := range facts {
		for _, target := range facts {
			for _, mode := range []CoercionContext{Implicit, Assignment, Explicit} {
				t.Run(castUnitLabel(source, target, mode), func(t *testing.T) {
					admitted := castUnitExpected(source, target, mode, byName, edges)
					plan, err := PlanCoercion(source.typ.Usage(), target.typ.Usage(), mode)
					if admitted {
						if err != nil {
							t.Fatal("released kernel operation refused", err)
						}
						// Admission precedes strictness, but an admitted operation
						// still owns its destination NULL and domain entry checks.
						value, err := plan.Apply(context.Background(), Null(source.typ), InputEnvironment{DomainChecks: castUnitDomainRule{}}, OutputEnvironment{})
						if target.name == "cast_required" && source.name != target.name {
							castUnitError(t, err, "23502", "domain cast_required does not allow null values")
						} else if err != nil || !value.IsNull() || value.Type() != target.typ {
							t.Fatal("admitted NULL operation lost destination ownership", value, err)
						}
						return
					}
					if err == nil {
						t.Fatal("forbidden kernel operation admitted")
					}
					var diagnostic *sqlstate.Error
					if !errors.As(err, &diagnostic) {
						t.Fatal("missing owned SQL diagnostic", err)
					}
					if message, vectorTarget := castUnitVectorRejection(source, target, byName); vectorTarget {
						castUnitError(t, err, "42846", message)
						return
					}
					if diagnostic.Code != "42804" {
						t.Fatalf("kernel classification=%s want 42804: %v", diagnostic.Code, err)
					}
				})
				visited++
			}
		}
	}
	if visited != len(facts)*len(facts)*3 {
		t.Fatal("incomplete context Cartesian product", visited)
	}
	// Lookup identities are not executable occurrence shapes. No broad OID2249 or
	// companion-array exemption may turn these into valid ordinary kernel usages.
	for _, d := range Builtins() {
		if d.ID() == 2249 || d.ID() == 2287 {
			if d.Concrete() {
				t.Fatal("generic record catalog identity became concrete", d)
			}
			if _, err := PlanCoercion(d.Usage(), d.Usage(), Explicit); err == nil {
				t.Fatal("lookup-only record entered kernel")
			}
		}
	}
}
