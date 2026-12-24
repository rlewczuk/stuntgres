package views_test

import (
	"reflect"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
)

func TestRuleViewSourceCollectionAuthority(t *testing.T) {
	for _, shape := range []string{"invoker", "definer_over_invoker", "invoker_over_definer", "definer"} {
		t.Run(shape, func(t *testing.T) {
			e, _, base, inner := ruleUnitCatalog(t)
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			auth, err := core.OperationAuthorization(op)
			if err != nil {
				t.Fatal(err)
			}
			actor, ok := auth.Roles.Lookup("pg_monitor")
			if !ok {
				t.Fatal("missing actor role")
			}
			owner, ok := auth.Roles.Lookup("pg_signal_backend")
			if !ok {
				t.Fatal("missing view owner role")
			}
			bootstrap := auth.State.CurrentUser
			base.Owner = bootstrap
			grant := func(role authorization.PrincipalRef) authorization.ACLValue {
				return authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantee: authorization.ACLGrantee{Role: role}, Privileges: authorization.SelectPrivilege, Grantor: bootstrap}}}
			}
			baseRef := enginetest.RuleUnitRef(e, base)
			inner.Owner, inner.RelationKind = owner.Ref, catalog.ViewRelation
			inner.Security.ACL = grant(actor.Ref)
			inner.Security.ACL.Entries = append(inner.Security.ACL.Entries, grant(owner.Ref).Entries...)
			inner.View = stored.NewView(stored.ViewParts{
				Query:   &plan.Query{Root: &plan.SourceNode{QuerySchema: plan.QuerySchema(base.Columns), Ref: baseRef}},
				Invoker: shape == "invoker" || shape == "definer_over_invoker",
				Sources: []stored.ViewLeaf{{Ref: baseRef, Reads: []int32{1}, Attributes: []int32{1, 2}}},
			})
			root := inner
			if shape == "definer_over_invoker" || shape == "invoker_over_definer" {
				outer := *inner
				outer.ObjectAddress.ObjectID++
				outer.ObjectName = "outer_view"
				outer.View = stored.NewView(stored.ViewParts{
					Query:   &plan.Query{Root: &plan.SourceNode{QuerySchema: plan.QuerySchema(inner.Columns), Ref: enginetest.RuleUnitRef(e, inner)}},
					Invoker: shape == "invoker_over_definer",
					Sources: []stored.ViewLeaf{{Ref: enginetest.RuleUnitRef(e, inner), Reads: []int32{1}, Attributes: []int32{1, 2}}},
				})
				next := catalog.CloneState(e.Catalog.State)
				next.SetDescriptor(outer.Address(), &outer)
				e.Catalog.PublishLocked(next)
				root = &outer
			}
			// A nested invoker checks the statement's user even below a
			// definer. A nested definer still reads its base as its own owner.
			callerReads := shape == "invoker" || shape == "definer_over_invoker"
			reader, other := owner.Ref, actor.Ref
			if callerReads {
				reader, other = actor.Ref, owner.Ref
			}
			base.Security.ACL = grant(reader)
			auth.Recapture(e.Catalog.Current())
			// A rule or policy owner's rights are in effect for the statement's
			// user, actor. Neither they nor the occurrence's principal is a
			// view's invoker.
			auth.State.CurrentUser = actor.Ref
			auth.ActAsOwner(owner.Ref)
			leaf := exec.Leaf{Ref: enginetest.RuleUnitRef(e, root), Relation: root, Principal: owner.Ref}
			collect := func(view core.AuthorizationView, leaves ...exec.Leaf) ([]ids.ObjectRef, error) {
				t.Helper()
				e.Mu.Lock()
				defer e.Mu.Unlock()
				return e.QueryTableRefsLocked(view, leaves, nil, ids.SessionToken{}, plan.RowMark{})
			}
			assertCollected := func(leaves ...exec.Leaf) {
				t.Helper()
				refs, err := collect(auth, leaves...)
				if err != nil || !reflect.DeepEqual(refs, []ids.ObjectRef{baseRef}) {
					t.Fatalf("canonical collection lost source authority or physical closure: refs=%v err=%v", refs, err)
				}
			}
			assertCollected(leaf)
			// The same view in a statement of the owner's own.
			direct := auth
			direct.State.CurrentUser, direct.StatementUser = owner.Ref, authorization.PrincipalRef{}
			refs, err := collect(direct, leaf)
			if callerReads {
				defaultUnitDiagnostic(t, err, "42501", "permission denied for table src")
				if len(refs) != 0 {
					t.Fatal("denied occurrence published a physical closure", refs)
				}
				analysis := leaf
				analysis.AnalysisOnly = true
				if _, err := collect(direct, analysis); err != nil {
					t.Fatal("analysis-only occurrence was permission checked", err)
				}
			} else if err != nil {
				t.Fatal("the statement's user replaced a definer's owner", err)
			}
			// Capture a genuinely new catalog ACL snapshot. Collection must use
			// that snapshot, while an already paired snapshot remains unchanged.
			revoked := *base
			revoked.Security.ACL = grant(other)
			next := catalog.CloneState(e.Catalog.State)
			next.SetDescriptor(base.Address(), &revoked)
			current := auth
			current.Recapture(e.Catalog.Read(next))
			refs, err = collect(current, leaf)
			defaultUnitDiagnostic(t, err, "42501", "permission denied for table src")
			if len(refs) != 0 {
				t.Fatal("current grant denial published a physical closure", refs)
			}
			assertCollected(leaf)
			if leaf.Principal != owner.Ref {
				t.Fatal("collection changed caller-owned source recipes")
			}
		})
	}
}
