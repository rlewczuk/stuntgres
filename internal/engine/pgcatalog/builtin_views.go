package pgcatalog

import (
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

// BuiltinViewName describes one released display reference, not an executable
// object or a descriptor. Missing upstream objects must never enter the catalog.
type BuiltinViewName struct {
	Class, Namespace ids.OID
	Name             string
	Signature        catalog.ProcedureSignature
	RoutineOID       ids.OID
	RegclassLiteral  bool
	IdentifierOnly   bool
}

type builtinViewPart struct {
	text         string
	name         BuiltinViewName
	listBoundary viewListBoundary
}
type builtinView struct {
	oid            ids.OID
	returnRule     ids.OID // Explicit native metadata identity; not an executable rule.
	parts          []builtinViewPart
	prettyParts    []builtinViewPart
	canonical      string
	rules          uint32
	delete         bool
	writable       []int32
	declaration    *builtinRewriteDeclaration
	declarationErr error
}

type viewListBoundary uint8

const (
	viewListNone viewListBoundary = iota
	viewListOpen
	viewListTargets
	viewListNext
	viewListClose
)

func viewListStart(prefix string) builtinViewPart {
	return builtinViewPart{text: prefix, listBoundary: viewListOpen}
}

func viewListSeparator(wrapped string) builtinViewPart {
	return builtinViewPart{text: wrapped, listBoundary: viewListNext}
}

func viewTargetsStart() builtinViewPart {
	return builtinViewPart{text: " SELECT ", listBoundary: viewListTargets}
}
func viewTargetSeparator() builtinViewPart { return viewListSeparator(",\n    ") }
func viewTargetsEnd() builtinViewPart      { return builtinViewPart{listBoundary: viewListClose} }

func viewText(text string) builtinViewPart { return builtinViewPart{text: text} }
func viewName(text string, class ids.OID) builtinViewPart {
	namespace, name := ids.PGCatalogNamespaceOID, text
	if strings.HasPrefix(text, "information_schema.") {
		namespace, name = 13229, strings.TrimPrefix(text, "information_schema.")
	}
	return builtinViewPart{text: text, name: BuiltinViewName{Class: class, Namespace: namespace, Name: name}}
}
func viewType(text string) builtinViewPart {
	p := viewName(strings.Trim(text, `"`), ids.TypeClassID)
	p.text = text
	return p
}
func viewIdentifier(name string) builtinViewPart {
	return builtinViewPart{text: name, name: BuiltinViewName{Name: name, IdentifierOnly: true}}
}
func viewClass(name string) builtinViewPart  { return viewName(name, ids.RelationClassID) }
func viewDomain(name string) builtinViewPart { return viewName(name, ids.TypeClassID) }
func viewRoutine(name string, signature catalog.ProcedureSignature) builtinViewPart {
	p := viewName(name, ids.ProcedureClassID)
	p.name.Signature = signature
	if identity, ok := catalog.BuiltinRoutineIdentityBySignature(p.name.Name, signature); ok && identity.Namespace == p.name.Namespace {
		p.name.RoutineOID = identity.ID
	}
	return p
}
func viewRegclass(name string) builtinViewPart {
	p := viewClass(name)
	p.text = "'" + name + "'"
	p.name.RegclassLiteral = true
	return p
}

// Both consumers share the same closed inventory. The canonical strings are
// assembled once; names are formatted only when a definition is disclosed.
var builtinViews = indexBuiltinViews()

func indexBuiltinViews() map[ids.OID]builtinView {
	result := make(map[ids.OID]builtinView, len(pgBuiltinViews)+len(infoBuiltinViews))
	add := func(record builtinView) {
		var text strings.Builder
		for _, part := range record.parts {
			text.WriteString(part.text)
		}
		record.canonical = text.String()
		if record.returnRule != 0 {
			statements, err := parser.ParseRoutineDeclarationBody(record.canonical)
			record.declarationErr = err
			if err == nil {
				record.declaration, record.declarationErr = newBuiltinRewriteDeclaration(record, statements)
			}
		}
		result[record.oid] = record
	}
	for _, record := range pgBuiltinViews {
		add(record)
	}
	for _, record := range infoBuiltinViews {
		add(record)
	}
	return result
}

// SummaryViewDefinition is canonical/default classification and display metadata.
// It grants neither execution nor virtual-source write authority.
func SummaryViewDefinition(oid ids.OID) string { return builtinViews[oid].canonical }

// BuiltinViewDefinition formats the inventory's explicit identity occurrences.
// A nonnil width lays out marked lists, including nested lists, without parsing
// the rendered SQL. Nil and zero preserve the recipe's explicit spacing.
// Missing layout metadata returns empty text for a wrapped form.
func BuiltinViewDefinition(oid ids.OID, pretty bool, wrap *int64, spelling func(BuiltinViewName) string) string {
	record, ok := builtinViews[oid]
	if !ok {
		return ""
	}
	parts := record.parts
	if pretty {
		parts = record.prettyParts
	}
	if len(parts) == 0 || (wrap != nil && parts[0].listBoundary != viewListTargets) {
		return ""
	}
	if wrap != nil && *wrap == 0 {
		wrap = nil
	}
	var text strings.Builder
	text.Grow(len(record.canonical))
	renderBuiltinViewParts(&text, parts, wrap, spelling)
	return text.String()
}

// A wrapped item ends at the first separator or close marker in its own list.
func renderBuiltinViewParts(out *strings.Builder, parts []builtinViewPart, wrap *int64, spelling func(BuiltinViewName) string) []builtinViewPart {
	for len(parts) != 0 {
		part := &parts[0]
		if wrap != nil {
			switch part.listBoundary {
			case viewListOpen, viewListTargets:
				out.WriteString(part.text)
				parts = renderBuiltinViewList(out, parts[1:], *wrap, part.listBoundary == viewListTargets, spelling)
				continue
			case viewListNext, viewListClose:
				return parts
			}
		}
		if part.name.Class == 0 && !part.name.IdentifierOnly {
			out.WriteString(part.text)
		} else {
			out.WriteString(spelling(part.name))
		}
		parts = parts[1:]
	}
	return nil
}

func renderBuiltinViewList(out *strings.Builder, parts []builtinViewPart, wrap int64, targets bool, spelling func(BuiltinViewName) string) []builtinViewPart {
	start := out.Len()
	parts = renderBuiltinViewParts(out, parts, &wrap, spelling)
	multiline := targets && wrap >= 0 && strings.Contains(out.String()[start:], "\n")
	for len(parts) != 0 && parts[0].listBoundary == viewListNext {
		separator := parts[0].text
		parts = parts[1:]
		if wrap < 0 {
			out.WriteString(", ")
			parts = renderBuiltinViewParts(out, parts, &wrap, spelling)
			continue
		}
		var item strings.Builder
		parts = renderBuiltinViewParts(&item, parts, &wrap, spelling)
		lineBytes := out.Len() - 1 - strings.LastIndexByte(out.String(), '\n')
		if multiline || int64(lineBytes+2+item.Len()) > wrap {
			out.WriteString(separator)
		} else {
			out.WriteString(", ")
		}
		out.WriteString(item.String())
		multiline = targets && strings.Contains(item.String(), "\n")
	}
	if len(parts) != 0 {
		return parts[1:] // close marker
	}
	return nil
}

// BuiltinViewEvents preserves nil=all versus empty=none. Unconditional rules
// are independent of the requested outputs; automatic I/U needs a direct output.
func BuiltinViewEvents(oid ids.OID, subset []int32) uint32 {
	record := builtinViews[oid]
	events := record.rules
	if record.delete {
		events |= 16
	}
	for _, attribute := range record.writable {
		if subset == nil {
			return events | 12
		}
		for _, selected := range subset {
			if selected == attribute {
				return events | 12
			}
		}
	}
	return events
}
