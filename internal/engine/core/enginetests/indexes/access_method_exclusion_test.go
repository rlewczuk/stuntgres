package indexes_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestAccessMethodExclusionDescriptorPrecedence(t *testing.T) {
	for _, name := range []string{"unit_exclusion_method"} {
		for _, kind := range []string{"unresolved", "table", "native_gin"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				e := engine.New()
				selectedName := name
				if kind == "native_gin" {
					selectedName = "gin"
				}
				if kind == "table" {
					enginetest.AccessMethodPublish(t, e, enginetest.AccessMethodUnit(t, e, name, catalog.HeapAccessMethod, 3))
				}
				op, auth := conversionUnitAuth(t, e)
				stage := e.BeginCatalogStage(auth.Catalog)
				defer e.DiscardCatalogStage(stage)
				raw := &parser.ExclusionConstraint{Index: parser.CreateIndex{Method: selectedName, Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "n"}}}}, Operators: []parser.ObjectName{ddlHostName("=")}}
				e.Mu.Lock()
				err := index.StageExclusion(tablecmds.TableHost{DDLHost: core.DDLHost{E: e, Op: op, CatalogStage: stage}}, auth, sqltype.InputEnvironment{}, &catalog.Relation{}, raw, false)
				e.Mu.Unlock()
				code, message := "42704", `access method "`+selectedName+`" does not exist`
				if kind == "native_gin" {
					code, message = "0A000", `access method "gin" does not support exclusion constraints`
				}
				if kind == "table" {
					code, message = "55000", `access method "`+selectedName+`" is not of type INDEX`
				}
				var diagnostic *sqlstate.Error
				if !errors.As(err, &diagnostic) || diagnostic.Code != code || diagnostic.Message != message || diagnostic.Position != "" || stage.DescriptorCount() != 0 {
					t.Fatal("unresolved/kind boundary lost precedence or staged a prefix", err)
				}
			})
		}
		t.Run(name, func(t *testing.T) {
			e := engine.New()
			if _, exists := e.CatalogRead().LookupAccessMethod(name); exists {
				t.Fatal("fixture requires an unregistered custom method name")
			}
			// Genuine descriptors and their method-owned classes, rather than
			// any SQL spelling, determine the exclusion algorithm.
			method, family, class, support := accessMethodClassUnit(t, e, name)
			view := e.CatalogRead()
			builtin, ok := view.OperatorClass(1978)
			if !ok {
				t.Fatal("missing ordinary int4 class")
			}
			equality, ok := view.FamilyOperator(builtin.Family, 23, 23, 3, 's')
			if !ok {
				t.Fatal("missing actual int4 equality member")
			}
			member := *equality
			member.ObjectAddress.ObjectID = enginetest.CatalogUnitOID(t, e)
			member.ObjectRevision = 1
			member.Method, member.Family, member.InternalOwner = method.Address().ObjectID, family.Address().ObjectID, class.Address()
			enginetest.AccessMethodPublish(t, e, &member)
			op, auth := conversionUnitAuth(t, e)
			before := e.CatalogRead()
			if actual, ok := before.LookupAccessMethod(name); !ok || actual != method || actual.Handler != 330 {
				t.Fatal("missing registered descriptor authority", actual)
			}
			physical, ok := method.IndexImplementation()
			if !ok || physical != catalog.BtreeMethod {
				t.Fatal("custom SQL name did not retain real btree implementation")
			}
			stage := e.BeginCatalogStage(before)
			defer e.DiscardCatalogStage(stage)
			h := tablecmds.TableHost{DDLHost: core.DDLHost{E: e, Op: op, CatalogStage: stage}}
			typ, _ := before.LookupType(sqltype.Int4)
			raw := &parser.ExclusionConstraint{
				Name:      parser.Identifier{Text: "am_exclusion_backing"},
				Index:     parser.CreateIndex{Method: name, Keys: []parser.IndexKey{{Column: parser.Identifier{Text: "n"}}}},
				Operators: []parser.ObjectName{ddlHostName("pg_catalog", "=")},
			}
			e.Mu.Lock()
			parent, err := table.NewRelation(h, ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, "am_exclusion_rows", auth.State.CurrentUser, []catalog.Column{{Name: "n", Usage: typ.Usage()}}, nil)
			if err == nil {
				parent.TableMethod = 2
				err = e.StageRowTypeLocked(stage, parent)
			}
			if err == nil {
				err = stage.Create(parent)
			}
			if err == nil {
				err = index.StageExclusion(h, auth, sqltype.InputEnvironment{}, parent, raw, false)
			}
			e.Mu.Unlock()
			if err != nil {
				t.Fatal("registered btree descriptor must supply exclusion authority", err)
			}
			if len(parent.Constraints.Exclusion) != 1 {
				t.Fatal("exclusion constraint not staged")
			}
			backing := h.StageRead().MustRelation(parent.Constraints.Exclusion[0].Index)
			definition := backing.SQLIndex
			if definition == nil || definition.Method != catalog.BtreeMethod || definition.MethodIdentity() != method.Address().ObjectID || len(definition.Keys) != 1 || len(definition.Exclusion) != 1 {
				t.Fatal("exclusion backing lost actual method authority", definition)
			}
			bound := definition.Keys[0].Class
			if bound.OID() != uint32(class.Address().ObjectID) || bound.FamilyOID() != uint32(family.Address().ObjectID) || bound.Support(1).Routine != 351 || bound.Support(1).Member != uint32(support.Address().ObjectID) {
				t.Fatal("exclusion used a builtin class or fabricated support", bound)
			}
			if e.CatalogRead().State() != before.State() {
				t.Fatal("private exclusion stage published catalog changes")
			}
		})
	}
}

func conversionUnitAuth(t *testing.T, e *core.Engine) (*session.Operation, core.AuthorizationView) {
	t.Helper()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return op, auth
}

func ddlHostName(parts ...string) parser.ObjectName {
	name := parser.ObjectName{}
	for _, part := range parts {
		name.Parts = append(name.Parts, parser.Identifier{Text: part})
	}
	return name
}
