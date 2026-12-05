package abiparity

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// cType is a C type as tokens ('*' and 'const' included), without a parameter name.
type cType []string

type prototype struct {
	ret    cType
	params []cType
}

type cStruct struct {
	names []string
	types []cType
}

// abi is what libspq-fe.h and libspq-ext.h declare.
type abi struct {
	funcs      map[string]prototype
	ext        map[string]bool // declared in libspq-ext.h
	consts     map[string]int  // enumerators and integer or character #defines
	enumTypes  map[string]bool
	scalars    map[string]cType // typedef of a scalar type
	structs    map[string]cStruct
	structTags map[string]string // struct tag -> typedef name
	callbacks  map[string]prototype
	names      map[string]bool // every public name of libspq-fe.h
}

func parseABI(d diagnostics, fe, ext []byte) *abi {
	const fePath = "libspq-fe.h"
	src := cSource(fe)
	types := parseCTypes(d, fePath, src)
	a := &abi{
		funcs: parseCFunctions(d, fePath, src), ext: map[string]bool{},
		consts: types.enumerators, enumTypes: types.enums, scalars: types.scalars,
		structs: types.structs, structTags: types.structTags, callbacks: types.callbacks,
		names: map[string]bool{},
	}
	for name := range a.funcs {
		a.names[name] = true
	}
	for name := range a.scalars {
		a.names[name] = true
	}
	for name := range a.enumTypes {
		a.names[name] = true
	}
	for name := range a.consts {
		a.names[name] = true
	}
	for tag, name := range a.structTags {
		a.names[tag], a.names[name] = true, true
	}
	for name, tag := range types.opaques {
		a.names[tag], a.names[name] = true, true
	}
	for name := range a.callbacks {
		a.names[name] = true
	}
	for def := range cDefines(d, fePath, src) {
		if def.name == "LIBSPQ_FE_H" || def.name == "SPQ_API" {
			continue
		}
		a.names[def.name] = true
		if def.functionLike {
			continue
		}
		if n, ok := cConst(def.replacement); ok {
			a.consts[def.name] = n
		} else if strings.HasPrefix(def.name, "SPG_DIAG_") {
			d.Errorf("%s %s: unsupported diagnostic field %q", fePath, def.name, def.replacement)
		}
	}
	for name, proto := range parseCFunctions(d, "libspq-ext.h", cSource(ext)) {
		if _, ok := a.funcs[name]; ok {
			d.Errorf("libspq-ext.h %s: also declared in libspq-fe.h", name)
			continue
		}
		a.funcs[name], a.ext[name] = proto, true
	}
	return a
}

func (a *abi) hasConst(name string) bool {
	_, ok := a.consts[name]
	return ok
}

// resolve spells a libspq type in base C: enum types become int (the bindings
// pass enums as int), scalar typedefs their underlying type, and "struct <tag>"
// the struct's typedef name.
func (a *abi) resolve(c cType) cType {
	var out cType
	for tok, tag := range cTypeTokens(c, a.structTags) {
		switch {
		case !tag && a.enumTypes[tok]:
			out = append(out, "int")
		case !tag && a.scalars[tok] != nil:
			out = append(out, a.resolve(a.scalars[tok])...)
		default:
			out = append(out, tok)
		}
	}
	return out
}

// cTypeTokens substitutes struct tags and distinguishes them from identifiers
// in the typedef namespace, even when both use the same spelling.
func cTypeTokens(c cType, structTags map[string]string) func(func(string, bool) bool) {
	return func(yield func(string, bool) bool) {
		for i := 0; i < len(c); i++ {
			tok := c[i]
			tag := tok == "struct" && i+1 < len(c)
			if tag {
				i++
				tok = c[i]
				if name, ok := structTags[tok]; ok {
					tok = name
				}
			}
			if !yield(tok, tag) {
				return
			}
		}
	}
}

// diff compares a prototype of a C copy, whose type names mapType translates to
// libspq names, with the header's prototype.
func (a *abi) diff(got, want prototype, mapType func(cType) cType) []string {
	var out []string
	if spell(a.resolve(mapType(got.ret))) != spell(a.resolve(want.ret)) {
		out = append(out, fmt.Sprintf("returns %s, the header %s", spell(got.ret), spell(want.ret)))
	}
	if len(got.params) != len(want.params) {
		return append(out, fmt.Sprintf("%d parameters, the header %d", len(got.params), len(want.params)))
	}
	for i := range got.params {
		if spell(a.resolve(mapType(got.params[i]))) != spell(a.resolve(want.params[i])) {
			out = append(out, fmt.Sprintf("parameter %d is %s, the header %s", i+1, spell(got.params[i]), spell(want.params[i])))
		}
	}
	return out
}

// group returns the constants with the prefix, keyed by the rest of the name.
func (a *abi) group(prefix string) map[string]int {
	out := map[string]int{}
	for name, v := range a.consts {
		rest, ok := strings.CutPrefix(name, prefix)
		if ok && !(prefix == "SPGRES_" && strings.HasPrefix(rest, "POLLING_")) {
			out[rest] = v
		}
	}
	return out
}

var upperConstRe = regexp.MustCompile(`^[A-Z0-9_]+$`)

// libspqName applies the naming rule of docs/LIBSPQ.md section 2 to a libpq name.
func libspqName(name string) string {
	rest, under := strings.CutPrefix(name, "_")
	switch {
	case strings.HasPrefix(rest, "PQ") || strings.HasPrefix(rest, "PG"):
		rest = "S" + rest
	case strings.HasPrefix(rest, "pq") || strings.HasPrefix(rest, "pg"):
		rest = "s" + rest
	case upperConstRe.MatchString(rest):
		rest = "SPQ_" + rest
	default:
		rest = "SPQ" + rest
	}
	if under {
		return "_" + rest
	}
	return rest
}

// ---- sjni.h ----

type jniFunc struct {
	member   string // the symbol is SPQ<member> (PQ<member> in libpq)
	proto    prototype
	required bool
}

type jniHeaderCopy struct {
	funcs       []jniFunc
	callbacks   map[string]prototype
	scalars     map[string]cType
	structs     map[string]cStruct
	enumerators map[string]int
	diagFields  map[string]int
}

func parseJNI(d diagnostics, input []byte) *jniHeaderCopy {
	const path = "sjni.h"
	src := cSource(input)
	types := parseCTypes(d, path, src)
	j := &jniHeaderCopy{
		callbacks: types.callbacks, scalars: types.scalars, structs: types.structs,
		enumerators: types.enumerators, diagFields: map[string]int{},
	}
	bodies := map[string]string{}
	for def := range cDefines(d, path, src) {
		switch def.name {
		case "SJNI_REQUIRED_FUNCTIONS", "SJNI_OPTIONAL_FUNCTIONS", "SJNI_DIAG_FIELDS":
		default:
			continue
		}
		if !def.functionLike {
			d.Errorf("%s %s: expected a function-like macro with parameter X", path, def.name)
			continue
		}
		args, body, ok := cCallArgs(def.replacement)
		if !ok || len(args) != 1 || args[0] != "X" {
			d.Errorf("%s %s: expected a function-like macro with parameter X", path, def.name)
			continue
		}
		if _, exists := bodies[def.name]; exists {
			d.Errorf("%s %s: duplicate macro definition", path, def.name)
			continue
		}
		bodies[def.name] = body
	}
	seen := map[string]string{}
	for _, list := range []string{"SJNI_REQUIRED_FUNCTIONS", "SJNI_OPTIONAL_FUNCTIONS", "SJNI_DIAG_FIELDS"} {
		body, ok := bodies[list]
		if !ok {
			d.Errorf("%s %s: missing supported macro definition", path, list)
			continue
		}
		for row := range jniRows(d, list, body) {
			member := row[0]
			if list == "SJNI_DIAG_FIELDS" {
				if len(row) == 2 && len(row[1]) != 0 && row[1][0] == '\'' {
					if n, ok := cConst(row[1]); ok {
						if _, exists := j.diagFields[member]; exists {
							d.Errorf("%s %s %s: duplicate row", path, list, member)
						}
						j.diagFields[member] = n
						continue
					}
				}
				d.Errorf("%s %s %s: unsupported diagnostic row", path, list, member)
				continue
			}
			if len(row) == 3 && strings.HasPrefix(row[2], "(") && strings.HasSuffix(row[2], ")") {
				if proto, ok := parsePrototype(row[1], row[2][1:len(row[2])-1]); ok {
					if first, exists := seen[member]; exists {
						d.Errorf("%s %s %s: duplicate row (first in %s)", path, list, member, first)
					} else {
						seen[member] = list
					}
					j.funcs = append(j.funcs, jniFunc{member, proto, list == "SJNI_REQUIRED_FUNCTIONS"})
					continue
				}
			}
			d.Errorf("%s %s %s: unsupported function row", path, list, member)
		}
	}
	return j
}

func jniRows(d diagnostics, list, body string) func(func([]string) bool) {
	return func(yield func([]string) bool) {
		for src := strings.TrimSpace(body); src != ""; {
			name := cIdentPrefix.FindString(src)
			if name == "" {
				d.Errorf("sjni.h %s: unsupported content %q", list, firstWords(src))
				return
			}
			args, tail, ok := cCallArgs(strings.TrimSpace(src[len(name):]))
			if !ok {
				d.Errorf("sjni.h %s: unparsed content starting %q", list, firstWords(src))
				return
			}
			if name != "X" || len(args) == 0 || !cIdentRe.MatchString(args[0]) {
				d.Errorf("sjni.h %s: unsupported row %q", list, collapse(src[:len(src)-len(tail)]))
			} else if !yield(args) {
				return
			}
			src = strings.TrimSpace(tail)
		}
	}
}

// jniType translates the type names of sjni.h (and its struct tags, which equal
// the typedef names) to libspq names.
func jniType(c cType) cType {
	out := make(cType, len(c))
	for i, tok := range c {
		if name, ok := jniTypes[tok]; ok {
			tok = name
		}
		out[i] = tok
	}
	return out
}

// ---- C parsing ----

const (
	cIdent  = `[A-Za-z_][A-Za-z_0-9]*`
	cQuoted = `"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'`
)

var (
	cIdentRe         = regexp.MustCompile(`^` + cIdent + `$`)
	cIdentPrefix     = regexp.MustCompile(`^` + cIdent)
	cQuotedPrefix    = regexp.MustCompile(`^(?:` + cQuoted + `)`)
	cCommentOrQuote  = regexp.MustCompile(`(?s:/\*.*?\*/)|//[^\n]*|` + cQuoted)
	cDefineHead      = regexp.MustCompile(`^[\t ]*#[\t ]*define\b`)
	cDirective       = regexp.MustCompile(`(?m)^[\t ]*#[^\n]*`)
	cTypeHead        = regexp.MustCompile(`\b(?:typedef|enum)\b`)
	cFuncHead        = regexp.MustCompile(`\bSPQ_API\b`)
	cFuncRe          = regexp.MustCompile(`(?s)^SPQ_API\s+extern\s+(.+?)\b(` + cIdent + `)\s*\((.*)\)\s*;$`)
	cEnumRe          = regexp.MustCompile(`(?s)^(typedef\s+)?enum\s*\{(.*?)\}\s*(` + cIdent + `)?\s*;$`)
	cStructRe        = regexp.MustCompile(`(?s)^typedef\s+struct\b\s*(?:(` + cIdent + `)\s*)?\{(.*)\}\s*(.*?)\s*;$`)
	cStructNames     = regexp.MustCompile(`\b` + cIdent + `\b`)
	cOpaqueRe        = regexp.MustCompile(`^typedef\s+struct\s+(` + cIdent + `)\s+(` + cIdent + `)\s*;$`)
	cCallbackRe      = regexp.MustCompile(`(?s)^typedef\s+(.+?)\s*\(\s*\*\s*(` + cIdent + `)\s*\)\s*\((.*)\)\s*;$`)
	cScalarRe        = regexp.MustCompile(`(?s)^typedef\s+(.+?)\b(` + cIdent + `)\s*;$`)
	jniFeaturePrefix = regexp.MustCompile(`^SJNI_OPTIONAL_FUNCTIONS\s*\(\s*X\s*\)\s*`)
)

// Splice continued lines before replacing comments with whitespace. Quoted
// literals are kept verbatim, as is the interior of a macro replacement.
func cSource(input []byte) string {
	src := strings.ReplaceAll(strings.ReplaceAll(string(input), "\\\r\n", ""), "\\\n", "")
	return cCommentOrQuote.ReplaceAllStringFunc(src, func(s string) string {
		if s[0] == '/' {
			return " "
		}
		return s
	})
}

func collapse(src string) string { return strings.Join(strings.Fields(src), " ") }

func firstWords(src string) string {
	if len(src) > 80 {
		src = src[:80]
	}
	return collapse(src)
}

type compatDefine struct {
	name, replacement string
}

type cDefine struct {
	compatDefine
	functionLike bool
}

func cDefines(d diagnostics, path, src string) func(func(cDefine) bool) {
	return func(yield func(cDefine) bool) {
		for line := range strings.SplitSeq(src, "\n") {
			head := cDefineHead.FindStringIndex(line)
			if head == nil {
				continue
			}
			rest := strings.TrimSpace(line[head[1]:])
			name := cIdentPrefix.FindString(rest)
			if name == "" {
				d.Errorf("%s: unsupported #define %q", path, rest)
				continue
			}
			tail := rest[len(name):]
			functionLike := strings.HasPrefix(tail, "(")
			if !functionLike && tail != "" && strings.TrimLeft(tail, " \t\v\f") == tail {
				d.Errorf("%s %s: unsupported #define %q", path, name, rest)
				continue
			}
			if !yield(cDefine{compatDefine{name, strings.TrimSpace(tail)}, functionLike}) {
				return
			}
		}
	}
}

func parseCompat(d diagnostics, src []byte) []compatDefine {
	const path = "libspq-compat.h"
	var defs []compatDefine
	seen := map[string]bool{}
	for def := range cDefines(d, path, cSource(src)) {
		if def.functionLike {
			d.Errorf("%s %s: unsupported function-like macro", path, def.name)
			continue
		}
		if seen[def.name] {
			d.Errorf("%s %s: duplicate macro definition", path, def.name)
		}
		seen[def.name] = true
		defs = append(defs, def.compatDefine)
	}
	return defs
}

// cCallArgs splits a parenthesized argument list at its top-level commas and
// returns the unconsumed suffix. Nested parentheses and quoted literals stay
// in their respective arguments.
func cCallArgs(src string) (args []string, tail string, ok bool) {
	if !strings.HasPrefix(src, "(") {
		return nil, src, false
	}
	start, depth := 1, 1
	for i := start; i < len(src); i++ {
		switch src[i] {
		case '\'', '"':
			literal := cQuotedPrefix.FindString(src[i:])
			if literal == "" {
				return nil, src, false
			}
			i += len(literal) - 1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return append(args, strings.TrimSpace(src[start:i])), src[i+1:], true
			}
		case ',':
			if depth == 1 {
				args = append(args, strings.TrimSpace(src[start:i]))
				start = i + 1
			}
		}
	}
	return nil, src, false
}

// cStatements finds the declarations the guard covers; a candidate that
// does not match the bounded declaration grammar is an error, not an omission.
func cStatements(d diagnostics, path, src string, head *regexp.Regexp) func(func(string) bool) {
	return func(yield func(string) bool) {
		src := cDirective.ReplaceAllString(src, "")
		for {
			loc := head.FindStringIndex(src)
			if loc == nil {
				return
			}
			stmt := cStatement(src[loc[0]:])
			if stmt == "" {
				d.Errorf("%s: unsupported declaration starting %q", path, firstWords(src[loc[0]:]))
				src = src[loc[1]:]
				continue
			}
			if !yield(stmt) {
				return
			}
			src = src[loc[0]+len(stmt):]
		}
	}
}

// Stop at the first semicolon outside a body. Private JNI structs can have
// nested aggregates even though the mirrored field grammar does not model them.
func cStatement(src string) string {
	depth := 0
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\'', '"':
			literal := cQuotedPrefix.FindString(src[i:])
			if literal == "" {
				return ""
			}
			i += len(literal) - 1
		case '{':
			depth++
		case '}':
			if depth == 0 {
				return ""
			}
			depth--
		case ';':
			if depth == 0 {
				return src[:i+1]
			}
		}
	}
	return ""
}

func parseCFunctions(d diagnostics, path, src string) map[string]prototype {
	out := map[string]prototype{}
	for stmt := range cStatements(d, path, src, cFuncHead) {
		if m := cFuncRe.FindStringSubmatch(stmt); m != nil {
			if proto, ok := parsePrototype(m[1], m[3]); ok {
				out[m[2]] = proto
				continue
			}
		}
		d.Errorf("%s: unsupported function declaration %q", path, collapse(stmt))
	}
	return out
}

type cHeaderTypes struct {
	scalars     map[string]cType
	structs     map[string]cStruct
	structTags  map[string]string
	opaques     map[string]string
	callbacks   map[string]prototype
	enums       map[string]bool
	enumerators map[string]int
}

func parseCTypes(d diagnostics, path, src string) cHeaderTypes {
	out := cHeaderTypes{
		scalars: map[string]cType{}, structs: map[string]cStruct{}, structTags: map[string]string{}, opaques: map[string]string{},
		callbacks: map[string]prototype{}, enums: map[string]bool{}, enumerators: map[string]int{},
	}
	for stmt := range cStatements(d, path, src, cTypeHead) {
		if m := cEnumRe.FindStringSubmatch(stmt); m != nil && (m[1] == "") == (m[3] == "") {
			if m[3] != "" {
				out.enums[m[3]] = true
			}
			parseCEnumerators(d, path, m[2], out.enumerators)
			continue
		}
		if m := cStructRe.FindStringSubmatch(stmt); m != nil {
			if path == "sjni.h" && !mirroredJNIStruct(m[3]) {
				continue
			}
			if m[1] != "" && cIdentRe.MatchString(m[3]) {
				out.structs[m[3]] = parseCFields(d, path, m[3], m[2])
				out.structTags[m[1]] = m[3]
				continue
			}
		}
		if m := cOpaqueRe.FindStringSubmatch(stmt); m != nil {
			out.opaques[m[2]] = m[1]
			continue
		}
		if m := cCallbackRe.FindStringSubmatch(stmt); m != nil {
			if proto, ok := parsePrototype(m[1], m[3]); ok {
				out.callbacks[m[2]] = proto
				continue
			}
		}
		if m := cScalarRe.FindStringSubmatch(stmt); m != nil {
			if typ, ok := parseCType(m[1]); ok && typ[0] != "struct" && typ[0] != "enum" {
				out.scalars[m[2]] = typ
				continue
			}
		}
		d.Errorf("%s: unsupported type declaration %q", path, collapse(stmt))
	}
	out.validateScalarAliases(d, path)
	return out
}

func mirroredJNIStruct(declarators string) bool {
	if cIdentRe.MatchString(declarators) {
		return jniTypes[declarators] != ""
	}
	for _, name := range cStructNames.FindAllString(declarators, -1) {
		if jniTypes[name] != "" {
			return true
		}
	}
	return false
}

func (h *cHeaderTypes) validateScalarAliases(d diagnostics, path string) {
	done := make(map[string]bool, len(h.scalars))
	var visit func(string)
	visit = func(name string) {
		if checked, seen := done[name]; seen {
			if !checked {
				d.Errorf("%s %s: cyclic scalar typedef", path, name)
				// Keep the declaration name but leave its base type unresolved.
				// Comparisons must not try to expand this alias again.
				h.scalars[name] = nil
			}
			return
		}
		done[name] = false
		for tok, tag := range cTypeTokens(h.scalars[name], h.structTags) {
			if !tag && !h.enums[tok] && h.scalars[tok] != nil {
				visit(tok)
			}
		}
		done[name] = true
	}
	for _, name := range sortedKeys(h.scalars) {
		visit(name)
	}
}

func parseCType(decl string) (cType, bool) {
	toks := strings.Fields(strings.ReplaceAll(decl, "*", " * "))
	if len(toks) == 0 || toks[0] == "*" {
		return nil, false
	}
	for _, tok := range toks {
		if tok != "*" && !cIdentRe.MatchString(tok) {
			return nil, false
		}
	}
	return toks, true
}

func parseCNamed(decl string) (cType, string, bool) {
	toks, ok := parseCType(decl)
	if !ok || len(toks) < 2 || toks[len(toks)-1] == "*" {
		return nil, "", false
	}
	return toks[:len(toks)-1], toks[len(toks)-1], true
}

func parsePrototype(ret, params string) (prototype, bool) {
	typ, ok := parseCType(ret)
	if !ok {
		return prototype{}, false
	}
	p := prototype{ret: typ}
	if strings.TrimSpace(params) != "void" {
		for arg := range strings.SplitSeq(params, ",") {
			t, _, ok := parseCNamed(arg)
			if !ok {
				return prototype{}, false
			}
			p.params = append(p.params, t)
		}
	}
	return p, true
}

func parseCFields(d diagnostics, path, name, body string) cStruct {
	var s cStruct
	for rest := strings.TrimSpace(body); rest != ""; rest = strings.TrimSpace(rest) {
		field, tail, found := strings.Cut(rest, ";")
		if !found {
			d.Errorf("%s %s: unterminated field %q", path, name, collapse(field))
			break
		}
		if typ, member, ok := parseCNamed(field); ok {
			s.names = append(s.names, member)
			s.types = append(s.types, typ)
		} else {
			d.Errorf("%s %s: unsupported field %q", path, name, collapse(field))
		}
		rest = tail
	}
	return s
}

func parseCEnumerators(d diagnostics, path, body string, out map[string]int) {
	body = strings.TrimSpace(body)
	featureEnum := path == "sjni.h" && jniFeaturePrefix.MatchString(body)
	if featureEnum {
		// The macro's expansion and sentinel are JNI-private feature bits.
		body = jniFeaturePrefix.ReplaceAllString(body, "")
	}
	next := 0
	for item := range strings.SplitSeq(body, ",") {
		item = strings.TrimSpace(item)
		if item == "" || featureEnum && item == "SJNI_FEATURE_COUNT" {
			continue
		}
		name, val, hasVal := strings.Cut(item, "=")
		name = strings.TrimSpace(name)
		if !cIdentRe.MatchString(name) {
			d.Errorf("%s: unsupported enumerator %q", path, item)
			continue
		}
		if hasVal {
			v, ok := cConst(strings.TrimSpace(val))
			if !ok {
				d.Errorf("%s %s: unsupported enumerator value %q", path, name, strings.TrimSpace(val))
				continue
			}
			next = v
		}
		out[name] = next
		next++
	}
}

func cConst(s string) (int, bool) {
	if len(s) == 3 && s[0] == '\'' && s[2] == '\'' {
		return int(s[1]), true
	}
	v, err := strconv.ParseInt(s, 0, 64)
	return int(v), err == nil
}

func spell(c cType) string { return strings.Join(c, " ") }

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
