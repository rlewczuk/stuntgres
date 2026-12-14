package catalog

import (
	"testing"

	"stuntgres/internal/engine/ids"
)

// constraintTriggerFacts is a minimal TriggersPayload exposing one
// trigger-backed pg_constraint row.
type constraintTriggerFacts struct{}

func (constraintTriggerFacts) Validate(Read, *Relation) error { return nil }
func (constraintTriggerFacts) Len() int                       { return 1 }
func (constraintTriggerFacts) OID(int) ids.OID                { return 300 }
func (constraintTriggerFacts) ConstraintOID(int) ids.OID      { return 9 }
func (constraintTriggerFacts) ConstraintName(int) string      { return "ctr" }
func (constraintTriggerFacts) Visit(visit func(TriggerFact) error) error {
	return visit(TriggerFact{OID: 300, Name: "trg", Constraint: TriggerConstraint{OID: 9, Name: "ctr"}})
}

func constraintCommentRelation() *Relation {
	return &Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 700},
		ObjectNamespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 2200},
		ObjectName:      "commented",
		RelationKind:    TableRelation,
		Constraints: RelationConstraints{
			NotNull:     []NotNullConstraint{{OID: 1, Name: "nn"}},
			Check:       []CheckConstraint{{OID: 2, Name: "chk"}},
			Unique:      []UniqueConstraint{{OID: 3, Name: "uniq"}},
			Exclusion:   []ExclusionConstraint{{OID: 4, Name: "exc"}},
			ForeignKeys: []ForeignKeyConstraint{{OID: 5, Name: "fk"}},
		},
		Triggers: constraintTriggerFacts{},
		ConstraintComments: map[ids.OID]string{
			1:  "not null text",
			2:  "check text",
			3:  "unique text",
			4:  "exclusion text",
			5:  "foreign key text",
			9:  "trigger constraint text",
			99: "stale",
			7:  "",
		},
	}
}

func TestConstraintComments(t *testing.T) {
	owner := constraintCommentRelation()
	state := NewState(1)
	state.SetDescriptor(owner.Address(), owner)
	view := NewRead(nil, state)

	names := map[ids.OID]string{1: "nn", 2: "chk", 3: "uniq", 4: "exc", 5: "fk", 9: "ctr"}
	for oid, name := range names {
		if got, ok := ConstraintOIDByName(owner, name); got != oid || !ok {
			t.Fatalf("ConstraintOIDByName(%q) = %d, %v; want %d", name, got, ok, oid)
		}
		if got, ok := ConstraintNameByOID(owner, oid); got != name || !ok {
			t.Fatalf("ConstraintNameByOID(%d) = %q, %v; want %q", oid, got, ok, name)
		}
	}
	if oid, ok := ConstraintOIDByName(owner, "missing"); oid != 0 || ok {
		t.Fatalf("missing constraint resolved to %d", oid)
	}
	if name, ok := ConstraintNameByOID(owner, 6); ok {
		t.Fatalf("missing oid resolved to %q", name)
	}
	for _, tc := range []struct {
		name string
		oid  ids.OID
		want string
		ok   bool
	}{
		{"not null", 1, "not null text", true},
		{"check", 2, "check text", true},
		{"unique", 3, "unique text", true},
		{"exclusion", 4, "exclusion text", true},
		{"foreign key", 5, "foreign key text", true},
		{"trigger constraint", 9, "trigger constraint text", true},
		{"stale oid", 99, "", false},
		{"empty text", 7, "", false},
		{"zero oid", 0, "", false},
	} {
		text, ok := ConstraintCommentText(view, tc.oid)
		if text != tc.want || ok != tc.ok {
			t.Fatalf("%s: ConstraintCommentText(%d) = %q, %v; want %q, %v", tc.name, tc.oid, text, ok, tc.want, tc.ok)
		}
	}

	visited := make(map[ids.OID]string)
	if err := VisitConstraintComments(view, func(_ *Relation, oid ids.OID, text string) error {
		visited[oid] = text
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := map[ids.OID]string{1: "not null text", 2: "check text", 3: "unique text", 4: "exclusion text", 5: "foreign key text", 9: "trigger constraint text"}
	if len(visited) != len(want) {
		t.Fatalf("visited %v; want %v", visited, want)
	}
	for oid, text := range want {
		if visited[oid] != text {
			t.Fatalf("visited %v; want %v", visited, want)
		}
	}

	// A dropped constraint leaves its stored key inert: the entry survives,
	// while the text lookup and the walk both ignore it.
	dropped := constraintCommentRelation()
	dropped.Constraints.Check = nil
	state = NewState(1)
	state.SetDescriptor(dropped.Address(), dropped)
	view = NewRead(nil, state)
	if text, ok := ConstraintCommentText(view, 2); ok {
		t.Fatalf("dropped constraint text %q resurfaced", text)
	}
	if _, ok := ConstraintOIDByName(dropped, "chk"); ok {
		t.Fatal("dropped constraint resolved by name")
	}
	called := false
	if err := VisitConstraintComments(view, func(_ *Relation, oid ids.OID, _ string) error {
		if oid == 2 {
			called = true
		}
		return nil
	}); err != nil || called {
		t.Fatalf("dropped constraint visited: %v %v", called, err)
	}

	uncommented := NewState(1)
	uncommented.SetDescriptor(owner.Address(), &Relation{
		ObjectAddress: owner.ObjectAddress,
		RelationKind:  TableRelation,
		Constraints:   owner.Constraints,
		Triggers:      owner.Triggers,
	})
	called = false
	if err := VisitConstraintComments(NewRead(nil, uncommented), func(*Relation, ids.OID, string) error {
		called = true
		return nil
	}); err != nil || called {
		t.Fatalf("uncommented catalog visited a comment: %v %v", called, err)
	}
}
