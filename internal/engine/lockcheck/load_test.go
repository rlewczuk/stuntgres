package lockcheck

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// pkg is one type-checked package of the module.
type pkg struct {
	path  string
	dir   string
	files []*ast.File
	types *types.Package
	info  *types.Info
	// bodies reports whether function bodies were type-checked (analyzed set).
	bodies bool
}

// loader type-checks module packages from source with the standard library
// only. Packages whose import path has the analyzed prefix keep their bodies
// and a types.Info; every other package is checked without function bodies.
type loader struct {
	fset     *token.FileSet
	root     string // module root directory
	module   string // module path
	analyzed string // import-path prefix of the analyzed set
	pkgs     map[string]*pkg
	std      types.Importer
	loading  map[string]bool
}

func newLoader(root, module, analyzed string) *loader {
	fset := token.NewFileSet()
	build.Default.CgoEnabled = false
	return &loader{fset: fset, root: root, module: module, analyzed: analyzed, pkgs: map[string]*pkg{}, std: importer.ForCompiler(fset, "source", nil), loading: map[string]bool{}}
}

func (l *loader) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if path != l.module && !strings.HasPrefix(path, l.module+"/") {
		return l.std.Import(path)
	}
	p, err := l.load(path)
	if err != nil {
		return nil, err
	}
	return p.types, nil
}

func (l *loader) load(path string) (*pkg, error) {
	if p := l.pkgs[path]; p != nil {
		return p, nil
	}
	if l.loading[path] {
		return nil, fmt.Errorf("import cycle through %s", path)
	}
	l.loading[path] = true
	defer delete(l.loading, path)
	dir := filepath.Join(l.root, strings.TrimPrefix(strings.TrimPrefix(path, l.module), "/"))
	bp, err := build.Default.ImportDir(dir, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p := &pkg{path: path, dir: dir, bodies: path == l.analyzed || strings.HasPrefix(path, l.analyzed+"/")}
	names := append([]string(nil), bp.GoFiles...)
	sort.Strings(names)
	for _, name := range names {
		f, err := parser.ParseFile(l.fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		p.files = append(p.files, f)
	}
	conf := types.Config{Importer: l, IgnoreFuncBodies: !p.bodies, Error: func(err error) { fmt.Fprintln(os.Stderr, "typecheck:", err) }}
	if p.bodies {
		p.info = &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Types: map[ast.Expr]types.TypeAndValue{}}
	}
	p.types, err = conf.Check(path, l.fset, p.files, p.info)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	l.pkgs[path] = p
	return p, nil
}

// loadTree loads every package directory under the analyzed prefix.
func (l *loader) loadTree() ([]*pkg, error) {
	base := filepath.Join(l.root, strings.TrimPrefix(strings.TrimPrefix(l.analyzed, l.module), "/"))
	var out []*pkg
	err := filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if name := d.Name(); name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			return filepath.SkipDir
		}
		bp, err := build.Default.ImportDir(path, 0)
		if err != nil || len(bp.GoFiles) == 0 {
			return nil // no production Go files here
		}
		rel, _ := filepath.Rel(l.root, path)
		p, err := l.load(l.module + "/" + filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		out = append(out, p)
		return nil
	})
	return out, err
}
