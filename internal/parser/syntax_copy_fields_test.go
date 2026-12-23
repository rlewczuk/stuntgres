package parser

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	goparser "go/parser"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// copySyntaxStatements are the statements CopyStatement copies, the ones a
// stored definition is bound from. With every Expr and FromItem they are where
// the field inventory starts.
var copySyntaxStatements = []string{"Select", "Insert", "Update", "Delete", "Merge", "CreateView", "CreateQueryTable"}

// copySyntaxExempt are the fields whose type can hold a query but that hold
// none in a bound definition. Where the grammar is what refuses one, template
// parses with the constant at %s and not with a query there.
var copySyntaxExempt = map[string]struct{ reason, template, constant string }{
	"TypeModifier.syntax": {reason: "type modifier; only SECURITY LABEL sets it and Parse clears it",
		template: `SELECT 1::numeric(%s)`, constant: "1"},
	"CycleClause.Value": {reason: "CYCLE mark values are literals",
		template: `WITH RECURSIVE a AS (SELECT 1 AS x) CYCLE x SET m TO %s DEFAULT 'n' USING p SELECT 1`, constant: "'y'"},
	"CycleClause.Default": {reason: "CYCLE mark values are literals",
		template: `WITH RECURSIVE a AS (SELECT 1 AS x) CYCLE x SET m TO 'y' DEFAULT %s USING p SELECT 1`, constant: "'n'"},
	"JSONTableColumn.Path": {reason: "JSON_TABLE column and NESTED paths are string constants",
		template: `SELECT * FROM JSON_TABLE('1', '$' COLUMNS (c int PATH %s)) j`, constant: "'$'"},
	// The grammar takes an expression for the next two; BindJSONTable refuses a
	// query there (analyze/enginetests, TestStoredDefinitionSyntaxRefused).
	"JSONTable.Path":  {reason: "JSON_TABLE root path must be a string constant"},
	"JSONTable.Error": {reason: "top-level ON ERROR takes only ERROR or EMPTY ARRAY"},
}

func TestCopySyntaxFieldsExemptions(t *testing.T) {
	for _, name := range slices.Sorted(maps.Keys(copySyntaxExempt)) {
		exemption := copySyntaxExempt[name]
		if exemption.template == "" {
			continue
		}
		copySyntaxParse(t, fmt.Sprintf(exemption.template, exemption.constant))
		query := fmt.Sprintf(exemption.template, "(SELECT "+exemption.constant+")")
		if _, err := Parse(query); err == nil {
			t.Errorf("%s is exempt (%s) but the grammar takes a query there: %s", name, exemption.reason, query)
		}
	}
}

// The fields are read from the package source, so a new one that can hold a
// query fails here until a case of TestCopySyntax holds a query under it and
// the copy replaces that query.
func TestCopySyntaxFields(t *testing.T) {
	inventory := copySyntaxInventory(t)
	covered := map[string]bool{}
	for _, text := range copySyntaxCases {
		original := copySyntaxParse(t, text)
		copied := copySyntaxOwned(reflect.ValueOf(CopyStatement(original)))
		copySyntaxVisit(reflect.ValueOf(original), func(name string, field reflect.Value) {
			under := copySyntaxOwned(field)
			for node := range under {
				if _, shared := copied[node]; shared {
					return
				}
			}
			if len(under) > 0 {
				covered[name] = true
			}
		})
	}
	t.Logf("%d fields can hold a query", len(inventory))
	for _, name := range slices.Sorted(maps.Keys(inventory)) {
		if !covered[name] {
			t.Errorf("no case of TestCopySyntax shows that the copy replaces a query under %s (%s)", name, inventory[name])
		}
	}
}

// copySyntaxVisit calls visit for every field of every struct under root.
func copySyntaxVisit(root reflect.Value, visit func(name string, field reflect.Value)) {
	seen := map[uintptr]map[reflect.Type]bool{}
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()][v.Type()] {
				return
			}
			if seen[v.Pointer()] == nil {
				seen[v.Pointer()] = map[reflect.Type]bool{}
			}
			seen[v.Pointer()][v.Type()] = true
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			for i := range v.NumField() {
				visit(v.Type().Name()+"."+v.Type().Field(i).Name, v.Field(i))
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(root)
}

// copySyntaxInventory type-checks the package source and returns every field
// under the roots whose type can lead to a SELECT, as "Type.Field" with that
// type. An exempt field is neither returned nor followed.
func copySyntaxInventory(t *testing.T) map[string]string {
	t.Helper()
	source, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	var units []*ast.File
	for _, name := range source.GoFiles {
		unit, err := goparser.ParseFile(files, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, unit)
	}
	config := types.Config{Importer: importer.ForCompiler(files, "source", nil), IgnoreFuncBodies: true}
	pkg, err := config.Check(reflect.TypeFor[Select]().PkgPath(), files, units, nil)
	if err != nil {
		t.Fatal(err)
	}
	named := func(name string) *types.Named {
		object := pkg.Scope().Lookup(name)
		if object == nil {
			t.Fatalf("no type %s", name)
		}
		return object.Type().(*types.Named)
	}
	for _, name := range slices.Sorted(maps.Keys(copySyntaxExempt)) {
		owner, field, _ := strings.Cut(name, ".")
		structure, ok := named(owner).Underlying().(*types.Struct)
		if !ok || !slices.ContainsFunc(slices.Collect(structure.Fields()), func(f *types.Var) bool { return f.Name() == field }) {
			t.Errorf("exempt field %s does not exist", name)
		}
	}
	query := named("Select")
	// implementations of an interface, by value or by pointer receiver.
	implementations := func(of *types.Interface) []types.Type {
		var found []types.Type
		for _, name := range pkg.Scope().Names() {
			object, ok := pkg.Scope().Lookup(name).(*types.TypeName)
			if !ok || object.IsAlias() || types.IsInterface(object.Type()) {
				continue
			}
			if types.Implements(object.Type(), of) {
				found = append(found, object.Type())
			} else if pointer := types.NewPointer(object.Type()); types.Implements(pointer, of) {
				found = append(found, pointer)
			}
		}
		return found
	}
	// parts are the types a value of t can be made of directly.
	parts := func(of types.Type) []types.Type {
		switch u := types.Unalias(of).(type) {
		case *types.Named:
			if set, ok := u.Underlying().(*types.Interface); ok {
				return implementations(set)
			}
			return []types.Type{u.Underlying()}
		case *types.Pointer:
			return []types.Type{u.Elem()}
		case *types.Slice:
			return []types.Type{u.Elem()}
		case *types.Array:
			return []types.Type{u.Elem()}
		case *types.Map:
			return []types.Type{u.Key(), u.Elem()}
		case *types.Struct: // unnamed; a named one is read through fields
			var all []types.Type
			for field := range u.Fields() {
				all = append(all, field.Type())
			}
			return all
		}
		return nil
	}
	// fields of a named struct that are not exempt.
	fields := func(of types.Type) []*types.Var {
		owner, ok := types.Unalias(of).(*types.Named)
		if !ok {
			return nil
		}
		structure, ok := owner.Underlying().(*types.Struct)
		if !ok {
			return nil
		}
		var kept []*types.Var
		for field := range structure.Fields() {
			if _, exempt := copySyntaxExempt[owner.Obj().Name()+"."+field.Name()]; !exempt {
				kept = append(kept, field)
			}
		}
		return kept
	}
	leads := func(of types.Type) bool {
		seen := map[types.Type]bool{}
		var reaches func(types.Type) bool
		reaches = func(of types.Type) bool {
			if of == query {
				return true
			}
			if seen[of] {
				return false
			}
			seen[of] = true
			for _, field := range fields(of) {
				if reaches(field.Type()) {
					return true
				}
			}
			if _, ok := of.Underlying().(*types.Struct); ok {
				return false
			}
			return slices.ContainsFunc(parts(of), reaches)
		}
		return reaches(of)
	}
	inventory, seen := map[string]string{}, map[types.Type]bool{}
	var follow func(types.Type)
	follow = func(of types.Type) {
		if seen[of] {
			return
		}
		seen[of] = true
		for _, field := range fields(of) {
			if leads(field.Type()) {
				name := of.(*types.Named).Obj().Name() + "." + field.Name()
				inventory[name] = types.TypeString(field.Type(), types.RelativeTo(pkg))
				follow(field.Type())
			}
		}
		if _, ok := of.Underlying().(*types.Struct); ok {
			return
		}
		// Which statements a Statement field can hold is for the roots.
		if of != types.Type(named("Statement")) {
			for _, part := range parts(of) {
				follow(part)
			}
		}
	}
	for _, name := range append([]string{"Expr", "FromItem"}, copySyntaxStatements...) {
		follow(named(name))
	}
	return inventory
}
