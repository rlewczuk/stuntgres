package abiparity

import (
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// pyProto is a ctypes prototype: restype and argtypes as written in _ffi.py.
type pyProto struct {
	ret  string
	args []string
}

type pyDecl struct {
	name     string // libpq spelling
	proto    pyProto
	required bool
}

type pyStruct struct {
	names []string
	types []string
}

// A type is evaluated when its source expression is bound. stars counts
// POINTER constructors; the base retains ctypes' conversion semantics.
type pyType struct {
	base  string
	stars int
}

type pyFFICopy struct {
	decls     []pyDecl
	callbacks map[string]pyProto
	structs   map[string]pyStruct
	aliases   map[string]pyType
	imports   pyImports
}

func pySymbolName(name string) string {
	first, _ := utf8.DecodeRuneInString(name)
	if unicode.IsUpper(first) {
		return "S" + name
	}
	return "s" + name
}

var pyDeclFields = [...]string{"name", "restype", "argtypes", "required", "gil"}

func parsePyFFI(d diagnostics, src []byte) *pyFFICopy {
	py := &pyFFICopy{
		callbacks: map[string]pyProto{},
		structs:   map[string]pyStruct{},
		aliases:   map[string]pyType{},
		imports:   pyImports{},
	}
	flags := map[string]bool{}
	var requiredDefault *bool
	var class string
	var field, bodyIndent int
	var layoutSeen, declSeen, tableSeen bool
	endClass := func() {
		switch {
		case class == "Decl" && field != len(pyDeclFields):
			d.Errorf("_ffi.py Decl: missing field %s", pyDeclFields[field])
		case class != "" && class != "Decl":
			if !layoutSeen {
				d.Errorf("_ffi.py %s: _fields_ not found", class)
			}
			delete(flags, class)
			py.aliases[class] = pyType{base: class}
		}
		class = ""
		bodyIndent = 0
	}
	for stmt := range pyStatements(d, "_ffi.py", src) {
		ts := stmt.tokens
		if stmt.indent > 0 {
			if bodyIndent == 0 {
				bodyIndent = stmt.indent
			} else if stmt.indent != bodyIndent {
				d.Errorf("_ffi.py %s line %d: unexpected indentation in %s", class, stmt.line, pyText(ts))
				continue
			}
			if pyDocstring(ts) {
				continue
			}
			switch class {
			case "Decl":
				if field >= len(pyDeclFields) || len(ts) < 3 || ts[0] != pyDeclFields[field] || ts[1] != ":" {
					d.Errorf("_ffi.py Decl: unsupported or out-of-order field %s", pyText(ts))
					continue
				}
				name := pyDeclFields[field]
				field++
				annot, expr := pyAssignment(ts)
				if len(annot) < 3 || (expr != nil && len(expr) == 0) {
					d.Errorf("_ffi.py Decl.%s: malformed field %s", name, pyText(ts))
					continue
				}
				if name == "required" && expr != nil {
					if b, ok := pyBool(flags, expr); ok {
						requiredDefault = &b
					} else {
						d.Errorf("_ffi.py Decl.required: unsupported or unresolved boolean %s", pyText(expr))
					}
				}
			case "":
				d.Errorf("_ffi.py line %d: unexpected indented declaration %s", stmt.line, pyText(ts))
			default:
				if ts[0] != "_fields_" || layoutSeen {
					d.Errorf("_ffi.py %s: unsupported or duplicate layout declaration %s", class, pyText(ts))
					continue
				}
				layoutSeen = true
				py.structs[class] = py.parseFields(d, class, ts[1:])
			}
			continue
		}
		endClass()
		if ts[0] == "def" && tableSeen {
			// Loader implementation follows the declaration preamble.
			break
		}
		if ts[0] == "class" {
			name, base, ok := pyClass(ts)
			if ok && (base == "NamedTuple" || base == "Structure") && !py.imports[base] {
				d.Errorf("_ffi.py %s: unresolved class base %s", name, base)
				continue
			}
			switch {
			case ok && name == "Decl" && base == "NamedTuple" && !declSeen:
				class, field, declSeen = name, 0, true
			case ok && strings.HasSuffix(name, "_struct") && base == "Structure":
				if _, exists := py.typeOf(name); exists {
					d.Errorf("_ffi.py %s: duplicate ctypes declaration", name)
				} else {
					class, layoutSeen = name, false
				}
			default:
				d.Errorf("_ffi.py line %d: unsupported or duplicate class %s", stmt.line, pyText(ts))
			}
			continue
		}
		if ts[0] == "import" || ts[0] == "from" {
			if !py.imports.read(d, "_ffi.py", stmt, func(name string) bool {
				_, flag := flags[name]
				_, alias := py.aliases[name]
				return flag || alias
			}) {
				return py
			}
			continue
		}
		if pyDocstring(ts) {
			continue
		}
		lhs, rhs := pyAssignment(ts)
		if ts[0] == "DECLARATIONS" {
			if tableSeen || !declSeen || rhs == nil || (len(lhs) > 1 && lhs[1] != ":") {
				d.Errorf("_ffi.py DECLARATIONS: unsupported or duplicate table declaration")
				continue
			}
			tableSeen = true
			py.parseRows(d, rhs, flags, requiredDefault)
			continue
		}
		py.bind(d, stmt.line, lhs, rhs, flags)
	}
	endClass()
	if !declSeen {
		d.Errorf("_ffi.py Decl: NamedTuple declaration not found")
	}
	if !tableSeen {
		d.Errorf("_ffi.py DECLARATIONS: table not found")
	}
	return py
}

// bind resolves assignment RHSs before publishing any LHS (including tuple
// assignment). Flags can be rebound; an unmodeled ctypes rebind is rejected.
func (py *pyFFICopy) bind(d diagnostics, line int, lhs, rhs []string, flags map[string]bool) {
	if len(lhs) > 2 && pyIdent(lhs[0]) && lhs[1] == ":" {
		lhs = lhs[:1]
	}
	names, lhsTuple, namesOK := pyAssignmentList(lhs)
	values, rhsTuple, valuesOK := pyAssignmentList(rhs)
	if !namesOK || !valuesOK || len(names) == 0 || len(names) != len(values) || lhsTuple != rhsTuple {
		d.Errorf("_ffi.py line %d: unsupported assignment to %s", line, pyText(lhs))
		return
	}
	type binding struct {
		typ           pyType
		callback      pyProto
		flag, hasFlag bool
	}
	pending := make([]binding, len(names))
	for i, lhs := range names {
		name := pyText(lhs)
		if len(lhs) != 1 || !pyIdent(name) {
			d.Errorf("_ffi.py line %d: unsupported assignment target %s", line, name)
			continue
		}
		switch name {
		case "True", "False", "Decl", "DECLARATIONS", "POINTER", "CFUNCTYPE", "Structure", "NamedTuple", "ctypes":
			d.Errorf("_ffi.py %s: rebinding a declaration name is unsupported", name)
			continue
		}
		expr := values[i]
		if b, ok := pyBool(flags, expr); ok {
			pending[i].flag, pending[i].hasFlag = b, true
		} else if parts, ok := py.imports.callbackArgs(expr); ok {
			if len(parts) == 0 {
				d.Errorf("_ffi.py %s: CFUNCTYPE requires a restype", name)
				continue
			}
			if proto, ok := py.parseProto(d, name, parts[0], parts[1:]); ok {
				pending[i] = binding{typ: pyType{base: name}, callback: proto}
			}
		} else if typ, ok := py.typeOf(pyText(expr)); ok {
			pending[i].typ = typ
		} else if len(expr) != 1 || !pyStringToken(expr[0]) {
			d.Errorf("_ffi.py %s: unsupported or unresolved assignment %s", name, pyText(expr))
		}
	}
	for i, lhs := range names {
		if len(lhs) != 1 || !pyIdent(lhs[0]) {
			continue
		}
		name := lhs[0]
		if _, exists := py.typeOf(name); exists || pyCType(name) {
			d.Errorf("_ffi.py %s: rebinding a ctypes name is unsupported", name)
			continue
		}
		b := pending[i]
		delete(flags, name)
		switch {
		case b.hasFlag:
			flags[name] = b.flag
		case b.typ.base != "":
			py.aliases[name] = b.typ
			if b.callback.ret != "" {
				py.callbacks[name] = b.callback
			}
		}
	}
}

func pyBool(flags map[string]bool, expr []string) (bool, bool) {
	if len(expr) != 1 {
		return false, false
	}
	switch expr[0] {
	case "True":
		return true, true
	case "False":
		return false, true
	default:
		b, ok := flags[expr[0]]
		return b, ok
	}
}

func (py *pyFFICopy) parseRows(d diagnostics, rhs []string, flags map[string]bool, def *bool) {
	rows, ok := pyTuple(rhs)
	if !ok || len(rows) == 0 {
		d.Errorf("_ffi.py DECLARATIONS: expected a nonempty tuple of Decl rows")
		return
	}
	seen := make(map[string]bool, len(rows))
	py.decls = make([]pyDecl, 0, len(rows))
	for i, row := range rows {
		parts, ok := pyCall(row, "Decl")
		if !ok {
			d.Errorf("_ffi.py DECLARATIONS row %d: unsupported declaration %s", i+1, pyText(row))
			continue
		}
		decl, ok := py.parseRow(d, i+1, parts, flags, def)
		if !ok {
			continue
		}
		if seen[decl.name] {
			d.Errorf("_ffi.py %s: duplicate Decl row", decl.name)
		}
		seen[decl.name] = true
		py.decls = append(py.decls, decl)
	}
}

func (py *pyFFICopy) parseRow(d diagnostics, row int, parts [][]string, flags map[string]bool, def *bool) (pyDecl, bool) {
	var decl pyDecl
	var element string
	// Report the declaration name even when another field makes the row invalid.
	for i, part := range parts {
		lhs, rhs := pyAssignment(part)
		if slices.Equal(lhs, []string{"name"}) || (i == 0 && rhs == nil) {
			if rhs == nil {
				rhs = lhs
			}
			if name, ok := pyString(rhs); ok && pyIdent(name) {
				element = name
			}
		}
	}
	if element == "" {
		element = fmt.Sprintf("DECLARATIONS row %d", row)
	}
	var fields [len(pyDeclFields)][]string
	var keyword bool
	for pos, part := range parts {
		lhs, rhs := pyAssignment(part)
		slot := pos
		if rhs != nil {
			keyword = true
			slot = slices.Index(pyDeclFields[:], pyText(lhs))
			if slot < 0 {
				d.Errorf("_ffi.py %s: unknown Decl field %s", element, pyText(lhs))
				return decl, false
			}
		} else {
			if keyword || pos >= len(fields) {
				d.Errorf("_ffi.py %s: unexpected positional Decl field %s", element, pyText(part))
				return decl, false
			}
			rhs = lhs
		}
		if len(rhs) == 0 {
			d.Errorf("_ffi.py %s.%s: missing Decl field value", element, pyDeclFields[slot])
			return decl, false
		}
		if fields[slot] != nil {
			d.Errorf("_ffi.py %s: duplicate Decl field %s", element, pyDeclFields[slot])
			return decl, false
		}
		fields[slot] = rhs
	}
	name, ok := pyString(fields[0])
	if !ok || !pyIdent(name) {
		d.Errorf("_ffi.py %s.name: expected a literal C identifier", element)
		return decl, false
	}
	decl.name = name
	args, ok := pyTuple(fields[2])
	if !ok {
		d.Errorf("_ffi.py %s.argtypes: expected a tuple, got %s", name, pyText(fields[2]))
		return decl, false
	}
	if fields[3] != nil {
		b, ok := pyBool(flags, fields[3])
		if !ok {
			d.Errorf("_ffi.py %s.required: unsupported or unresolved boolean %s", name, pyText(fields[3]))
			return decl, false
		}
		decl.required = b
	} else if def != nil {
		decl.required = *def
	} else {
		d.Errorf("_ffi.py %s.required: omitted flag has no resolved Decl.required default", name)
		return decl, false
	}
	decl.proto, ok = py.parseProto(d, name, fields[1], args)
	return decl, ok
}

func (py *pyFFICopy) parseFields(d diagnostics, class string, rhs []string) pyStruct {
	var s pyStruct
	rows, ok := pyList(rhs, "=", "[", "]")
	if !ok {
		d.Errorf("_ffi.py %s._fields_: expected a list of (name, type) tuples", class)
		return s
	}
	for i, row := range rows {
		parts, ok := pyTuple(row)
		if !ok || len(parts) != 2 {
			d.Errorf("_ffi.py %s._fields_: unsupported field %d %s", class, i+1, pyText(row))
			continue
		}
		name, ok := pyString(parts[0])
		if !ok || !pyIdent(name) {
			d.Errorf("_ffi.py %s._fields_: invalid field name %s", class, pyText(parts[0]))
			continue
		}
		expr := pyText(parts[1])
		if _, ok := py.typeOf(expr); !ok {
			d.Errorf("_ffi.py %s._fields_.%s: unsupported or unresolved ctypes type %s", class, name, expr)
			continue
		}
		s.names, s.types = append(s.names, name), append(s.types, expr)
	}
	return s
}

func (py *pyFFICopy) parseProto(d diagnostics, name string, ret []string, args [][]string) (pyProto, bool) {
	proto := pyProto{ret: pyText(ret)}
	_, valid := py.typeOf(proto.ret)
	if !valid {
		d.Errorf("_ffi.py %s.restype: unsupported or unresolved ctypes type %s", name, proto.ret)
	}
	if len(args) > 0 {
		proto.args = make([]string, len(args))
	}
	for i, arg := range args {
		expr := pyText(arg)
		if typ, ok := py.typeOf(expr); !ok || typ.base == "None" {
			d.Errorf("_ffi.py %s.argtype %d: unsupported or unresolved ctypes type %s", name, i+1, expr)
			valid = false
		}
		proto.args[i] = expr
	}
	return proto, valid
}

func (py *pyFFICopy) typeOf(expr string) (pyType, bool) {
	var stars int
	var qualified bool
	for {
		expr, qualified = strings.CutPrefix(expr, "ctypes.")
		if qualified && !py.imports["ctypes"] {
			return pyType{}, false
		}
		inner, pointer := strings.CutPrefix(expr, "POINTER(")
		if !pointer {
			break
		}
		if !qualified && !py.imports["POINTER"] {
			return pyType{}, false
		}
		var ok bool
		expr, ok = strings.CutSuffix(inner, ")")
		if !ok {
			return pyType{}, false
		}
		expr = strings.TrimSuffix(expr, ",")
		stars++
	}
	if expr == "None" {
		return pyType{base: expr}, stars == 0 && !qualified
	}
	if pyCType(expr) {
		return pyType{base: expr, stars: stars}, qualified || py.imports[expr]
	}
	typ, ok := py.aliases[expr]
	typ.stars += stars
	return typ, ok && !qualified && (typ.base != "None" || typ.stars == 0)
}

func (py *pyFFICopy) addressPreserving(expr string) bool {
	typ, ok := py.typeOf(expr)
	return ok && (typ.stars > 0 || typ.base == "c_void_p")
}

// diff compares a ctypes prototype with the header's prototype.
func (py *pyFFICopy) diff(a *abi, got pyProto, want prototype) []string {
	var out []string
	if !py.fits(a, got.ret, a.resolve(want.ret)) {
		out = append(out, fmt.Sprintf("restype %s does not fit %s", got.ret, spell(want.ret)))
	}
	if len(got.args) != len(want.params) {
		return append(out, fmt.Sprintf("%d argtypes, the header has %d parameters", len(got.args), len(want.params)))
	}
	for i, arg := range got.args {
		if !py.fits(a, arg, a.resolve(want.params[i])) {
			out = append(out, fmt.Sprintf("argtype %d %s does not fit %s", i+1, arg, spell(want.params[i])))
		}
	}
	return out
}

// fits reports whether the ctypes expression passes a value of C type c (already
// resolved by abi.resolve). ctypes has no const; c_char_p and c_void_p both pass
// a char pointer, and c_void_p also passes a callback pointer.
func (py *pyFFICopy) fits(a *abi, expr string, c cType) bool {
	typ, ok := py.typeOf(expr)
	if !ok {
		return false
	}
	var base []string
	depth := -typ.stars
	for _, tok := range c {
		switch tok {
		case "const":
		case "*":
			depth++
		default:
			base = append(base, tok)
		}
	}
	b := strings.Join(base, " ")
	switch typ.base {
	case "None":
		return b == "void" && depth == 0
	case "c_int":
		return b == "int" && depth == 0
	case "c_uint":
		return b == "unsigned int" && depth == 0
	case "c_size_t":
		return b == "size_t" && depth == 0
	case "c_int64":
		return b == "int64_t" && depth == 0
	case "c_char":
		return b == "char" && depth == 0
	case "c_ubyte":
		return b == "unsigned char" && depth == 0
	case "c_char_p":
		return depth == 1 && (b == "char" || b == "unsigned char")
	case "c_void_p":
		_, callback := a.callbacks[b]
		return depth == 1 || (depth == 0 && callback)
	}
	if _, ok := py.structs[typ.base]; ok {
		return depth == 0 && b == libspqName(strings.TrimSuffix(typ.base, "_struct"))
	}
	return depth == 0 && b != "" && pyCallbacks[typ.base] == b
}

func parsePyEnums(d diagnostics, src []byte) map[string]map[string]int {
	out := map[string]map[string]int{}
	imports := pyImports{}
	var class string
	var members map[string]int
	var bodyIndent int
	for stmt := range pyStatements(d, "_enums.py", src) {
		ts := stmt.tokens
		if stmt.indent == 0 {
			class, members, bodyIndent = "", nil, 0
			if ts[0] == "import" || ts[0] == "from" {
				if !imports.read(d, "_enums.py", stmt, nil) {
					return out
				}
				continue
			}
			if pyDocstring(ts) {
				continue
			}
			name, base, ok := pyClass(ts)
			if !ok || (base != "enum.IntEnum" && base != "IntEnum") {
				d.Errorf("_enums.py line %d: unsupported IntEnum declaration %s", stmt.line, pyText(ts))
				continue
			}
			if !imports[strings.TrimSuffix(base, ".IntEnum")] {
				d.Errorf("_enums.py %s: unresolved class base %s", name, base)
				continue
			}
			class = name
			members = map[string]int{}
			if _, duplicate := out[name]; duplicate {
				d.Errorf("_enums.py %s: duplicate IntEnum class", name)
			}
			out[name] = members
			continue
		}
		if members == nil || pyDocstring(ts) {
			continue
		}
		if bodyIndent == 0 {
			bodyIndent = stmt.indent
		} else if stmt.indent != bodyIndent {
			d.Errorf("_enums.py %s line %d: unexpected indentation in %s", class, stmt.line, pyText(ts))
			continue
		}
		lhs, rhs := pyAssignment(ts)
		name := pyText(lhs)
		v, ok := pyEnumValue(rhs)
		if len(lhs) != 1 || !pyIdent(name) || !ok {
			d.Errorf("_enums.py %s.%s: unsupported member declaration %s", class, name, pyText(ts))
			continue
		}
		if _, duplicate := members[name]; duplicate {
			d.Errorf("_enums.py %s.%s: duplicate IntEnum member", class, name)
		}
		members[name] = v
	}
	if len(out) == 0 {
		d.Errorf("_enums.py: no IntEnum classes found")
	}
	return out
}

func pyEnumValue(ts []string) (int, bool) {
	if parts, ok := pyCall(ts, "ord"); ok && len(parts) == 1 {
		s, ok := pyString(parts[0])
		r, n := utf8.DecodeRuneInString(s)
		return int(r), ok && n > 0 && n == len(s) && utf8.ValidString(s)
	}
	if len(ts) != 1 && (len(ts) != 2 || (ts[0] != "-" && ts[0] != "+")) {
		return 0, false
	}
	if last := ts[len(ts)-1]; len(last) > 1 && last[0] == '0' && strings.Trim(last, "0") != "" {
		return 0, false
	}
	v, err := strconv.Atoi(pyText(ts))
	return v, err == nil
}

// Only these imports provide declaration facts. Recognize the other imports
// used by the preamble, but reject unknown origins, members, and renames.
type pyImports map[string]bool

func (imports pyImports) read(d diagnostics, file string, stmt pyStmt, conflicts func(string) bool) bool {
	ts := stmt.tokens
	unsupported := func() bool {
		d.Errorf("%s: unsupported import %s (line %d)", file, pyText(ts), stmt.line)
		return false
	}
	module, names := "", ts[1:]
	if ts[0] == "from" {
		i := slices.Index(ts, "import")
		if i < 2 {
			return unsupported()
		}
		module, names = pyText(ts[1:i]), ts[i+1:]
	}
	if module != "" && len(names) >= 2 && names[0] == "(" && names[len(names)-1] == ")" {
		names = names[1 : len(names)-1]
	} else if len(names) > 0 && names[len(names)-1] == "," {
		return unsupported()
	}
	parts, ok := pySplit(names)
	if !ok || len(parts) == 0 {
		return unsupported()
	}
	for _, part := range parts {
		name := pyText(part)
		switch {
		case module == "" && (name == "ctypes" || name == "enum"),
			module == "ctypes" && (pyCType(name) || name == "POINTER" || name == "CFUNCTYPE" || name == "Structure"),
			module == "typing" && name == "NamedTuple",
			module == "enum" && name == "IntEnum":
			imports[name] = true
		case module == "" && name == "threading",
			module == "typing" && (name == "Any" || name == "Callable"),
			module == "__future__" && name == "annotations",
			module == "." && name == "_loader":
			// Not a declaration provider, but still binds a local name.
		case module == ".." && name == "errors as e":
			name = "e"
		default:
			d.Errorf("%s: unsupported import binding %s in %s (line %d)", file, name, pyText(ts), stmt.line)
			return false
		}
		if conflicts != nil && conflicts(name) {
			d.Errorf("%s %s: import overwrites a declaration binding (line %d)", file, name, stmt.line)
			return false
		}
	}
	return true
}

func pyCType(name string) bool {
	switch name {
	case "c_int", "c_uint", "c_int64", "c_size_t", "c_char", "c_ubyte", "c_char_p", "c_void_p":
		return true
	}
	return false
}

func (imports pyImports) callbackArgs(ts []string) ([][]string, bool) {
	if len(ts) > 2 && ts[0] == "ctypes" && ts[1] == "." {
		if !imports["ctypes"] {
			return nil, false
		}
		ts = ts[2:]
	} else if !imports["CFUNCTYPE"] {
		return nil, false
	}
	return pyCall(ts, "CFUNCTYPE")
}

// pyStatements lexes declaration statements, not Python code. A bracketed
// expression can span physical lines; strings and comments never affect depth.
type pyStmt struct {
	tokens       []string
	line, indent int
}

func pyStatements(d diagnostics, file string, src []byte) iter.Seq[pyStmt] {
	return func(yield func(pyStmt) bool) {
		var stmt pyStmt
		type opener struct {
			close    byte
			line, at int
		}
		var brackets []opener
		line := 1
		for s := string(src); s != ""; {
			ch := s[0]
			switch ch {
			case '\n':
				if len(brackets) == 0 {
					if len(stmt.tokens) > 0 && !yield(stmt) {
						return
					}
					stmt = pyStmt{}
				}
				line++
				s = s[1:]
				continue
			case ' ', '\t', '\r':
				if len(stmt.tokens) == 0 {
					stmt.indent++
				}
				s = s[1:]
				continue
			case '#':
				if i := strings.IndexByte(s, '\n'); i >= 0 {
					s = s[i:]
					continue
				}
				s = ""
				continue
			}
			if len(stmt.tokens) == 0 {
				stmt.line = line
			}
			n := 1
			switch ch {
			case '"', '\'':
				n = pyQuotedLen(s)
				if n == 0 {
					d.Errorf("%s line %d: unclosed string in %s", file, line, pyText(stmt.tokens[max(0, len(stmt.tokens)-8):]))
					return
				}
				line += strings.Count(s[:n], "\n")
			case '(', '[', '{':
				close := byte(')')
				switch ch {
				case '[':
					close = ']'
				case '{':
					close = '}'
				}
				brackets = append(brackets, opener{close: close, line: line, at: len(stmt.tokens)})
			case ')', ']', '}':
				if len(brackets) == 0 || brackets[len(brackets)-1].close != ch {
					d.Errorf("%s line %d: unexpected %c in %s", file, line, ch, pyText(stmt.tokens[max(0, len(stmt.tokens)-8):]))
					return
				}
				brackets = brackets[:len(brackets)-1]
			default:
				if pyWord(ch) {
					for n < len(s) && pyWord(s[n]) {
						n++
					}
				}
			}
			stmt.tokens = append(stmt.tokens, s[:n])
			s = s[n:]
		}
		if len(brackets) > 0 {
			open := brackets[len(brackets)-1]
			element := pyText(stmt.tokens[max(0, open.at-1):min(len(stmt.tokens), open.at+4)])
			d.Errorf("%s line %d: unclosed declaration near %s (expected %c)", file, open.line, element, open.close)
		} else if len(stmt.tokens) > 0 {
			yield(stmt)
		}
	}
}

func pyQuotedLen(s string) int {
	quote := s[:1]
	if len(s) >= 3 && s[0] == s[1] && s[0] == s[2] {
		quote = s[:3]
	}
	for i := len(quote); i < len(s); i++ {
		if strings.HasPrefix(s[i:], quote) {
			return i + len(quote)
		}
		if s[i] == '\\' {
			i++
		} else if s[i] == '\n' && len(quote) == 1 {
			break
		}
	}
	return 0
}

func pyStringToken(s string) bool {
	return s[0] == '\'' || s[0] == '"'
}

func pyDocstring(ts []string) bool {
	return len(ts) == 1 && pyStringToken(ts[0])
}

func pyString(ts []string) (string, bool) {
	if !pyDocstring(ts) {
		return "", false
	}
	s := ts[0]
	if strings.ContainsRune(s, '\\') || strings.HasPrefix(s, `"""`) || strings.HasPrefix(s, "'''") {
		return "", false
	}
	return s[1 : len(s)-1], true
}

func pyIdent(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return false
	}
	for i := range len(s) {
		if !pyWord(s[i]) {
			return false
		}
	}
	return true
}

func pyWord(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func pyText(tokens []string) string {
	if len(tokens) == 1 {
		return tokens[0]
	}
	var b strings.Builder
	for i, t := range tokens {
		if i > 0 && pyWord(tokens[i-1][len(tokens[i-1])-1]) && pyWord(t[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(t)
	}
	return b.String()
}

func pyClass(ts []string) (name, base string, ok bool) {
	if len(ts) < 6 || ts[0] != "class" || !pyIdent(ts[1]) || ts[2] != "(" ||
		ts[len(ts)-2] != ")" || ts[len(ts)-1] != ":" {
		return "", "", false
	}
	return ts[1], pyText(ts[3 : len(ts)-2]), true
}

func pyAssignment(ts []string) (lhs, rhs []string) {
	depth := 0
	for i, t := range ts {
		if depth == 0 && t == "=" {
			return ts[:i], ts[i+1:]
		}
		depth += pyBracket(t)
	}
	return ts, nil
}

func pyAssignmentList(ts []string) (parts [][]string, tuple, ok bool) {
	if parts, ok := pyTuple(ts); ok {
		return parts, true, true
	}
	parts, ok = pySplit(ts)
	return parts, len(parts) > 1 || len(ts) > 0 && ts[len(ts)-1] == ",", ok
}

func pyCall(ts []string, name string) ([][]string, bool) {
	return pyList(ts, name, "(", ")")
}

func pyTuple(ts []string) ([][]string, bool) {
	parts, ok := pyList(ts, "", "(", ")")
	return parts, ok && (len(parts) != 1 || ts[len(ts)-2] == ",")
}

func pyList(ts []string, prefix, open, close string) ([][]string, bool) {
	if prefix != "" {
		if len(ts) == 0 || ts[0] != prefix {
			return nil, false
		}
		ts = ts[1:]
	}
	if len(ts) < 2 || ts[0] != open || ts[len(ts)-1] != close {
		return nil, false
	}
	return pySplit(ts[1 : len(ts)-1])
}

// pySplit allows a trailing comma, never an empty argument between commas.
func pySplit(ts []string) ([][]string, bool) {
	var parts [][]string
	from, depth := 0, 0
	for i, t := range ts {
		if t == "," && depth == 0 {
			if from == i {
				return nil, false
			}
			parts = append(parts, ts[from:i])
			from = i + 1
		}
		depth += pyBracket(t)
		if depth < 0 {
			return nil, false
		}
	}
	if from < len(ts) {
		parts = append(parts, ts[from:])
	}
	return parts, depth == 0
}

func pyBracket(t string) int {
	switch t {
	case "(", "[", "{":
		return 1
	case ")", "]", "}":
		return -1
	default:
		return 0
	}
}
