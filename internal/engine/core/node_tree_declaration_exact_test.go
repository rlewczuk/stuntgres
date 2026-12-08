package core_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// These complete field templates are independent of the production schema,
// builders and traversal. They transcribe the pinned18.6 fixtures and released
// declaration analysis. Only explicitly named catalog identity slots vary.
// TestReferenceNodeTreeExactRepresentationDeclarationInventory compares the same
// templates with PostgreSQL.
func declarationExactExpected(t *testing.T, read catalog.Read, key string, slots map[string]uint32) string {
	t.Helper()
	want := nodeTreeDeclarations(t)[key]
	if want == "" {
		t.Fatal("missing independent golden", key)
	}
	for {
		start := strings.IndexByte(want, '@')
		if start < 0 {
			break
		}
		end := strings.IndexByte(want[start+1:], '@')
		if end < 0 {
			t.Fatal("unterminated identity slot")
		}
		end += start + 1
		slot := want[start+1 : end]
		value, ok := slots[slot]
		if !ok && (strings.HasPrefix(slot, "operator:") || strings.HasPrefix(slot, "implementation:")) {
			kind, signature, _ := strings.Cut(slot, ":")
			parts := strings.Split(signature, ",")
			if len(parts) != 3 {
				t.Fatal(slot)
			}
			left, _ := strconv.ParseUint(parts[1], 10, 32)
			right, _ := strconv.ParseUint(parts[2], 10, 32)
			for _, d := range read.Descriptors() {
				op, valid := d.(*catalog.Operator)
				if valid && op.Namespace().ObjectID == 11 && op.Name() == parts[0] && op.Left == ids.OID(left) && op.Right == ids.OID(right) {
					value = uint32(op.Address().ObjectID)
					if kind == "implementation" {
						value = uint32(op.Function)
					}
					ok = true
					break
				}
			}
		}
		if !ok && strings.HasPrefix(slot, "db") {
			relation, _ := read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1262})
			kind, number, _ := strings.Cut(slot, ":")
			attribute, _ := strconv.Atoi(number)
			if relation != nil && attribute > 0 && attribute <= len(relation.Columns) {
				col := relation.Columns[attribute-1]
				value = uint32(col.Usage.Type.ID())
				if kind == "dbcoll" {
					value = col.Usage.Collation.ID
				}
				ok = true
			}
		}
		if !ok {
			t.Fatal("unknown identity slot", slot)
		}
		want = want[:start] + strconv.FormatUint(uint64(value), 10) + want[end+1:]
	}
	return want
}
func declarationExactPayload(t *testing.T, tree sqltype.StructuralTree, want string) *sqltype.NodeTreePayload {
	t.Helper()
	carrier, ok := tree.(interface {
		PostgresNodeTree() *sqltype.NodeTreePayload
	})
	if !ok || carrier.PostgresNodeTree() == nil {
		t.Fatal("missing checked declaration carrier")
	}
	payload := carrier.PostgresNodeTree()
	for range 2 {
		size, err := payload.PayloadSize(t.Context())
		if err != nil || size != uint64(len(want)) {
			t.Fatalf("count=%d,%v; independent count=%d", size, err, len(want))
		}
		bytes, err := payload.AppendPayload(t.Context(), nil)
		if err != nil || string(bytes) != want {
			t.Fatalf("payload=%s,%v; independent template=%s", bytes, err, want)
		}
	}
	return payload
}
func TestNodeTreeExactRepresentationDeclarationInventory(t *testing.T) {
	e := engine.New()
	read := e.CatalogRead()
	typ, _ := read.LookupType(sqltype.PgNodeTree)
	seen := 0
	for _, descriptor := range read.Descriptors() {
		d, ok := descriptor.(*catalog.Procedure)
		if !ok || d.Builtin == nil || d.DeclarationBody == nil {
			continue
		}
		seen++
		t.Run(fmt.Sprint(d.Address().ObjectID), func(t *testing.T) {
			want := declarationExactExpected(t, read, "builtin/"+fmt.Sprint(d.Address().ObjectID), nil)
			payload := declarationExactPayload(t, d.DeclarationBody, want)
			_, body, err := core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(t.Context(), read, d, typ)
			if err != nil || body.IsNull() {
				t.Fatal("actual owner acquisition", err)
			}
			tree, err := body.Tree()
			if err != nil || tree != d.DeclarationBody {
				t.Fatal("acquisition lost private body backing", err)
			}
			recipe, ok := proc.RoutineDeclarationRecipe(tree)
			if !ok {
				t.Fatal("lost typed recipe")
			}
			if recipe.Return() != (d.Address().ObjectID != 1215 && d.Address().ObjectID != 1216 && d.Address().ObjectID != 1348 && d.Address().ObjectID != 1993 && d.Address().ObjectID != 6183 && d.Address().ObjectID != 6184) {
				t.Fatal("RETURN/ATOMIC owner mismatch")
			}
			if d.SQLBody != nil || d.SQL != nil || len(d.DeclarationDependencies) != 0 {
				t.Fatal("metadata acquired executable authority")
			}
			state := catalog.CloneState(read.State())
			changed := *d
			changed.Cost = 731
			changed.ObjectRevision++
			state.SetDescriptor(changed.Address(), &changed)
			next := e.Catalog.Read(state)
			_, retained, err := core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(t.Context(), next, &changed, typ)
			if err != nil {
				t.Fatal("metadata demanded executable equality", err)
			}
			retainedTree, _ := retained.Tree()
			if retainedTree != tree {
				t.Fatal("COST replacement rebuilt immutable declaration")
			}
			declarationExactPayload(t, tree, want)
			if payload != tree.(interface {
				PostgresNodeTree() *sqltype.NodeTreePayload
			}).PostgresNodeTree() {
				t.Fatal("retained owner backing changed")
			}
		})
	}
	if seen != 45 {
		t.Fatal("closed builtin inventory", seen)
	}
}

// declarationFamilies lists the installation members with SQL-standard bodies.
var declarationFamilies = []struct {
	name    string
	members []int
}{
	{"citext", []int{42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55}},
	{"earthdistance", []int{2, 3, 4, 5, 6, 7, extension.EarthDistanceProcedureSlot, extension.EarthBoxProcedureSlot}},
	{"pageinspect", []int{19, 20}},
	{"pg_freespacemap", []int{1}},
	{"xml2", []int{6, 7, 9}},
}

// declarationForeignBody is a genuine body of another member or extension.
func declarationForeignBody(read catalog.Read, members []int, installation *catalog.Installation, j int) sqltype.StructuralTree {
	if len(members) > 1 {
		return read.MustProcedure(installation.Members[members[(j+1)%len(members)]]).DeclarationBody
	}
	return read.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 879}).DeclarationBody
}

func declarationMemberOID(t *testing.T, read catalog.Read, installation *catalog.Installation, name string) uint32 {
	t.Helper()
	for _, member := range installation.Members {
		if p, ok := read.Procedure(member); ok && p.Name() == name {
			return uint32(member.ObjectID)
		}
	}
	t.Fatal("missing installed member", name)
	return 0
}

func TestNodeTreeExactRepresentationInstalledDeclarationInventory(t *testing.T) {
	for _, family := range declarationFamilies {
		t.Run(family.name, func(t *testing.T) {
			e, ext := ownershipUnitInstall(t, family.name)
			read := e.CatalogRead()
			slots := map[string]uint32{}
			for j, member := range ext.Installation.Members {
				slots[fmt.Sprintf("member:%d", j)] = uint32(member.ObjectID)
			}
			if family.name == "citext" {
				slots["citext"] = uint32(ext.Installation.Members[0].ObjectID)
			} else if family.name == "earthdistance" {
				slots["earth"], slots["radius"] = uint32(ext.Installation.Members[0].ObjectID), uint32(ext.Installation.Members[2].ObjectID)
				earth := read.MustType(ext.Installation.Members[0])
				cube := read.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(earth.SQLType.DomainBase().Type.ID())})
				installation, ok := catalog.OriginInstallation(cube)
				if !ok {
					t.Fatal("missing genuine cube origin")
				}
				slots["cube"], slots["cube1"], slots["cube2"], slots["coord"] = uint32(cube.SQLType.ID()), uint32(installation.Members[18].ObjectID), uint32(installation.Members[22].ObjectID), uint32(installation.Members[26].ObjectID)
				slots["cubedistance"], slots["cubeenlarge"] = declarationMemberOID(t, read, installation, "cube_distance"), declarationMemberOID(t, read, installation, "cube_enlarge")
			}
			for j, slot := range family.members {
				d := read.MustProcedure(ext.Installation.Members[slot])
				want := declarationExactExpected(t, read, fmt.Sprintf("%s/%d", family.name, j), slots)
				declarationExactPayload(t, d.DeclarationBody, want)
				recipe, ok := proc.RoutineDeclarationRecipe(d.DeclarationBody)
				if !ok || recipe.Len() == 0 {
					t.Fatal("missing retained declaration recipe")
				}
				canonical := ext.Installation.Declarations[slot].(*catalog.Procedure)
				if canonical.DeclarationBody != d.DeclarationBody || d.SQLBody != nil || d.SQL != nil {
					t.Fatal("installed metadata owner not sealed independently")
				}
				if _, err := extension.ProcedureSymbol(read, d); err != nil {
					t.Fatal("genuine installation rejected", err)
				}
				bad := *d
				bad.DeclarationBody = declarationForeignBody(read, family.members, ext.Installation, j)
				state := catalog.CloneState(read.State())
				state.SetDescriptor(bad.Address(), &bad)
				if _, err := extension.ProcedureSymbol(e.Catalog.Read(state), &bad); err == nil {
					t.Fatal("foreign declaration payload admitted")
				}
				declarationExactPayload(t, d.DeclarationBody, want)
			}
		})
	}
}
func TestNodeTreeExactRepresentationBuiltinRewriteInventory(t *testing.T) {
	e := engine.New()
	read := e.CatalogRead()
	seen := 0
	for _, d := range read.Descriptors() {
		relation, ok := d.(*catalog.Relation)
		if !ok || relation.CatalogReturnRule == 0 {
			continue
		}
		seen++
		key := relation.Name()
		switch relation.Address().ObjectID {
		case pgcatalog.ProgressCopyOID:
			key = "copy"
		case pgcatalog.ProgressCreateIndexOID:
			key = "index"
		}
		want := declarationExactExpected(t, read, "rewrite/"+key, nil)
		declarationExactPayload(t, relation.CatalogRewriteDeclaration, want)
		if relation.View != nil {
			t.Fatal("declaration gained executable view authority")
		}
	}
	if seen != 9 {
		t.Fatal("actual nonzero-rule inventory", seen)
	}
	for _, d := range read.Descriptors() {
		if relation, ok := d.(*catalog.Relation); ok && relation.CatalogReturnRule == 0 && relation.CatalogRewriteDeclaration != nil {
			t.Fatal("synthetic returnRule0 payload")
		}
	}
}
func TestNodeTreeExactRepresentationDeclarationAuthority(t *testing.T) {
	e := engine.New()
	read := e.CatalogRead()
	typ, _ := read.LookupType(sqltype.PgNodeTree)
	first := read.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 879})
	other := read.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 880})
	bad := *first
	bad.DeclarationBody = other.DeclarationBody
	state := catalog.CloneState(read.State())
	state.SetDescriptor(bad.Address(), &bad)
	_, body, err := core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(t.Context(), e.Catalog.Read(state), &bad, typ)
	if err == nil || body.Type() != nil {
		t.Fatal("foreign canonical recipe published")
	}
	_, body, err = core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(t.Context(), read, &bad, typ)
	if !errors.Is(err, ids.ErrCatalogReplaced) || body.Type() != nil {
		t.Fatal("detached equal owner published")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	foreign := *typ
	_, body, err = core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(t.Context(), read, first, &foreign)
	if err == nil || body.Type() != nil {
		t.Fatal("same-number foreign descriptor published")
	}
	_, body, err = core.NewCatalogRuntime(core.CatalogRuntimeFields{}).RoutineTrees(ctx, read, first, typ)
	if !errors.Is(err, context.Canceled) || body.Type() != nil {
		t.Fatal("canceled acquisition published metadata")
	}
	want := declarationExactExpected(t, read, "builtin/879", nil)
	declarationExactPayload(t, first.DeclarationBody, want)
}

func TestNodeTreeExactRepresentationDeclarationRemap(t *testing.T) {
	for _, family := range declarationFamilies {
		t.Run(family.name, func(t *testing.T) {
			e, ext := ownershipUnitInstall(t, family.name)
			read := e.CatalogRead()
			mapping := make(map[ids.ObjectAddress]ids.ObjectAddress)
			add := func(installation *catalog.Installation, offset ids.OID) {
				mapping[installation.Cohort] = ids.ObjectAddress{ClassID: installation.Cohort.ClassID, ObjectID: offset}
				for j, source := range installation.Members {
					target := source
					target.ObjectID = offset + ids.OID(j) + 1
					mapping[source] = target
					// A destination must not be mapped again through a second entry.
					following := target
					following.ObjectID += 4000000
					mapping[target] = following
				}
			}
			add(ext.Installation, 1000000)
			slots := map[string]uint32{}
			for j, member := range ext.Installation.Members {
				slots[fmt.Sprintf("member:%d", j)] = uint32(mapping[member].ObjectID)
			}
			if family.name == "citext" {
				slots["citext"] = uint32(mapping[ext.Installation.Members[0]].ObjectID)
			} else if family.name == "earthdistance" {
				earth := read.MustType(ext.Installation.Members[0])
				cube := read.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(earth.SQLType.DomainBase().Type.ID())})
				cubeInstallation, ok := catalog.OriginInstallation(cube)
				if !ok {
					t.Fatal("missing cube installation")
				}
				add(cubeInstallation, 2000000)
				slots["earth"], slots["radius"] = uint32(mapping[ext.Installation.Members[0]].ObjectID), uint32(mapping[ext.Installation.Members[2]].ObjectID)
				slots["cube"], slots["cube1"], slots["cube2"], slots["coord"] = uint32(mapping[cubeInstallation.Members[0]].ObjectID), uint32(mapping[cubeInstallation.Members[18]].ObjectID), uint32(mapping[cubeInstallation.Members[22]].ObjectID), uint32(mapping[cubeInstallation.Members[26]].ObjectID)
				for slot, name := range map[string]string{"cubedistance": "cube_distance", "cubeenlarge": "cube_enlarge"} {
					source := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(declarationMemberOID(t, read, cubeInstallation, name))}
					slots[slot] = uint32(mapping[source].ObjectID)
				}
			}
			remap := extension.DescriptorRemapper(t.Context(), mapping)
			moved, err := remap(ext)
			if err != nil {
				t.Fatal(err)
			}
			installation := moved.(*catalog.Extension).Installation
			if !installation.Valid() || installation == ext.Installation {
				t.Fatal("lost destination sealed installation")
			}
			for j, slot := range family.members {
				source := read.MustProcedure(ext.Installation.Members[slot])
				oldPayload := source.DeclarationBody.(interface {
					PostgresNodeTree() *sqltype.NodeTreePayload
				}).PostgresNodeTree()
				mapped, err := remap(source)
				if err != nil {
					t.Fatal(err)
				}
				destination := mapped.(*catalog.Procedure)
				canonical := installation.Declarations[slot].(*catalog.Procedure)
				if destination.Origin.Installation != installation || destination.DeclarationBody != canonical.DeclarationBody {
					t.Fatal("actual/canonical remap lost shared recipe backing")
				}
				declarationExactPayload(t, destination.DeclarationBody, declarationExactExpected(t, read, fmt.Sprintf("%s/%d", family.name, j), slots))
				if source.DeclarationBody.(interface {
					PostgresNodeTree() *sqltype.NodeTreePayload
				}).PostgresNodeTree() != oldPayload {
					t.Fatal("source payload changed")
				}
				self := map[ids.ObjectAddress]ids.ObjectAddress{source.Address(): source.Address()}
				unchanged, err := extension.DescriptorRemapper(t.Context(), self)(source)
				if err != nil || unchanged.(*catalog.Procedure).DeclarationBody != source.DeclarationBody {
					t.Fatal("identity remap lost immutable backing", err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			failed, err := extension.DescriptorRemapper(ctx, mapping)(ext)
			if !errors.Is(err, context.Canceled) || failed != nil {
				t.Fatal("canceled transfer published partial installation")
			}
			again, err := extension.DescriptorRemapper(t.Context(), mapping)(ext)
			if err != nil || !again.(*catalog.Extension).Installation.Valid() {
				t.Fatal("failed transfer poisoned genuine reuse", err)
			}
		})
	}
}
