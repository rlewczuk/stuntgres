package proc

import (
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"unicode/utf8"
)

// plValidator is one ValidateDefinition walk: the checked program and its definition, the
// diagnostic datums replayed in compile order, the next variable slot, CASE search slot and
// control number the walk expects, and the queries and controls already matched.
type plValidator struct {
	p              *PLProgram
	d              *Definition
	diagnostics    *plDiagnosticDatums
	slot           int
	searches       int
	queries        map[*parser.Select]bool
	controls       map[*plControl]bool
	nextControl    int
	queryLoopStart parser.Position
}

// ValidateDefinition validates the complete immutable checked layout. Typed
// descriptor ownership is checked separately by the catalog procedure provider.
func (p *PLProgram) ValidateDefinition(d *Definition) error {
	if p == nil ||
		d == nil ||
		d.Kind != PLpgSQLBody ||
		d.PL != p ||
		p.Syntax == nil ||
		p.Syntax != d.PLSyntax ||
		p.Root == nil ||
		!p.Root.FunctionScope ||
		p.Root.Syntax != nil ||
		len(p.Root.Statements) != 1 ||
		p.Root.Statements[0].Block == nil ||
		p.FormalCount != len(d.Formals) ||
		p.Function != d.Name ||
		p.Source != d.Source ||
		p.SearchCount < 0 {
		return invalidPLProgram()
	}
	if p.Root.Label != p.Function ||
		len(p.Root.Declarations) != 0 ||
		len(p.Root.Handlers) != 0 ||
		p.Root.HandlerScope != nil ||
		p.Root.Statements[0].Syntax != nil ||
		!emptyPLInstructionPayload(p.Root.Statements[0]) {
		return invalidPLProgram()
	}
	if p.Root.Control == nil || p.Root.Control.ID != 1 || p.Root.Control.Loop || p.Syntax.IsLoop {
		return invalidPLProgram()
	}
	nextControl := 2
	controls := map[*plControl]bool{p.Root.Control: true}
	bindings := p.FormalCount
	formalBindings := make(map[string]int)
	if p.Invocation != d.Invocation || d.Invocation > EventTriggerInvocation {
		return invalidPLProgram()
	}
	if d.Invocation != OrdinaryInvocation && (p.Procedure || len(d.Formals) != 0 || d.Result.Type == nil) {
		return invalidPLProgram()
	}
	if d.Invocation == EventTriggerInvocation {
		if d.Result.Type.ID() != sqltype.EventTrigger || len(p.Variables) < len(eventTriggerNames) {
			return invalidPLProgram()
		}
		bindings = len(eventTriggerNames)
		for i, name := range eventTriggerNames {
			v := p.Variables[i]
			if v.Name != name ||
				v.Record ||
				v.Constant ||
				v.NotNull ||
				v.InheritInputCollation ||
				v.Role != PLOrdinarySlot ||
				v.Cursor != nil ||
				v.Usage.Type == nil ||
				v.Usage.Type.ID() != sqltype.Text ||
				v.Usage != v.Usage.Type.Usage() {
				return invalidPLProgram()
			}
			formalBindings[name] = i
		}
	}
	if d.Invocation == DMLTriggerInvocation {
		if d.Result.Type.ID() != sqltype.Trigger || len(p.Variables) < TriggerSlotCount {
			return invalidPLProgram()
		}
		bindings = TriggerSlotCount
		for i, name := range triggerNames {
			v := p.Variables[i]
			if v.Name != name || v.Record != (i < 2) || v.Constant || v.NotNull || v.InheritInputCollation || v.Role != PLOrdinarySlot || v.Cursor != nil {
				return invalidPLProgram()
			}
			formalBindings[name] = i
			if i >= 2 {
				if v.Usage.Type == nil || uint32(v.Usage.Type.ID()) != triggerTypes[i] || v.Usage != v.Usage.Type.Usage() {
					return invalidPLProgram()
				}
			}
		}
	}
	if len(d.OutputFormals) == 0 && (d.PolymorphicResult || sqltype.PolymorphicFamily(d.Result.Type.ID()) != 0) {
		if len(p.Variables) <= bindings {
			return invalidPLProgram()
		}
		v := p.Variables[bindings]
		if v.Name != "$0" || v.Usage != d.Result || v.Record || v.Constant || v.NotNull || !v.InheritInputCollation || v.Role != PLOrdinarySlot || v.Cursor != nil {
			return invalidPLProgram()
		}
		formalBindings["$0"] = bindings
		bindings++
	}
	if p.FoundSlot != bindings || len(p.Variables) <= bindings {
		return invalidPLProgram()
	}
	for i, formal := range d.Formals {
		v := p.Variables[i]
		if v.Name != formal.Name ||
			v.Usage != formal.Usage ||
			v.Record != (formal.Usage.Type.ID() == sqltype.Record) ||
			v.Constant ||
			v.NotNull ||
			v.Role != PLOrdinarySlot ||
			v.Cursor != nil ||
			v.InheritInputCollation != (formal.Usage.Collation.ID != 0 || sqltype.PolymorphicFamily(formal.Usage.Type.ID()) != 0) {
			return invalidPLProgram()
		}
		positional := "$" + strconv.Itoa(i+1)
		if _, exists := formalBindings[positional]; exists {
			return invalidPLProgram()
		}
		formalBindings[positional] = i
		if formal.Name != "" {
			if _, exists := formalBindings[formal.Name]; exists {
				return invalidPLProgram()
			}
			formalBindings[formal.Name] = i
		}
	}
	if !maps.Equal(formalBindings, p.Root.Bindings) || p.Root.Label != p.Function || len(p.Root.Declarations) != 0 {
		return invalidPLProgram()
	}
	var diagnostics plDiagnosticDatums
	found := p.Variables[p.FoundSlot]
	if found.Name != "found" ||
		found.Role != PLFoundSlot ||
		found.Record ||
		found.Constant ||
		found.NotNull ||
		found.Cursor != nil ||
		found.InheritInputCollation ||
		!found.Usage.Valid() ||
		found.Usage.Type.ID() != sqltype.Bool {
		return invalidPLProgram()
	}
	slot := bindings + 1
	queries := make(map[*parser.Select]bool)
	c := plValidator{
		p:              p,
		d:              d,
		diagnostics:    &diagnostics,
		slot:           slot,
		queries:        queries,
		controls:       controls,
		queryLoopStart: parser.Position{Character: 1},
		nextControl:    nextControl,
	}
	if err := c.checkBlock(p.Root.Statements[0].Block, p.Syntax, []*PLBlock{p.Root}); err != nil {
		return err
	}
	if c.slot != len(p.Variables) || c.searches != p.SearchCount {
		return invalidPLProgram()
	}
	return nil
}

// invalidPLProgram is the error of every ValidateDefinition check.
func invalidPLProgram() error { return fmt.Errorf("stuntgres: invalid checked PL program") }

// matchQuery reports whether checked is the private query of the raw expression and was not matched before.
func (c *plValidator) matchQuery(checked *parser.Select, raw parser.Expr, alias ...parser.Identifier) bool {
	if raw == nil {
		return checked == nil && (len(alias) == 0 || alias[0] == (parser.Identifier{}))
	}
	if checked == nil ||
		c.queries[checked] ||
		!plQueryShape(checked, raw.SourcePosition(), alias...) ||
		!reflect.DeepEqual(checked.Targets[0], raw) ||
		!plPrivateReferences(checked, "") {
		return false
	}
	c.queries[checked] = true
	return true
}

// checkInstructionShape checks that the instruction belongs to the statement, has the same
// payload kinds, matches its target and expression diagnostics, and has exactly one variant.
func (c *plValidator) checkInstructionShape(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Syntax != raw ||
		raw.Pos.Offset < 0 ||
		raw.Pos.Offset >= len(c.d.Source) ||
		raw.Pos.Character <= 0 ||
		!plSourceSpan(c.d.Source, raw.Expression, raw.ExpressionStart, raw.ExpressionEnd, raw.ExpressionDelimiter) {
		return invalidPLProgram()
	}
	if (instruction.ReturnNext != nil) != (raw.ReturnNext != nil) {
		return invalidPLProgram()
	}
	if (instruction.Transaction != nil) != (raw.Transaction != nil) {
		return invalidPLProgram()
	}
	if (instruction.Dynamic != nil) != (raw.Dynamic != nil) {
		return invalidPLProgram()
	}
	if (instruction.Diagnostics != nil) != (raw.Diagnostics != nil) {
		return invalidPLProgram()
	}
	if (instruction.SQL != nil) != (raw.SQL != nil) {
		return invalidPLProgram()
	}
	if (instruction.Into != nil) != (raw.Into != nil) {
		return invalidPLProgram()
	}
	if (instruction.IntegerFor != nil) != (raw.IntegerFor != nil) {
		return invalidPLProgram()
	}
	if (instruction.While != nil) != (raw.While != nil) {
		return invalidPLProgram()
	}
	if raw.Cursor != nil && raw.QueryLoop != nil && !raw.QueryLoop.HasCursorAlternative(raw.Cursor) {
		return invalidPLProgram()
	}
	cursor := c.p.useCursorStatement(raw, scopes)
	queryLoop := raw.QueryLoop != nil && !cursor
	if (instruction.Foreach != nil) != (raw.Foreach != nil) ||
		(instruction.QueryLoop != nil) != queryLoop ||
		(instruction.Cursor != nil) != cursor ||
		(instruction.Loop != nil) != (raw.Loop != nil) ||
		(instruction.Transfer != nil) != (raw.Transfer != nil) {
		return invalidPLProgram()
	}
	if (instruction.Raise != nil) != (raw.Raise != nil) || (instruction.Assert != nil) != (raw.Assert != nil) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.target(c.p, c.d.Source, raw, scopes); err != nil {
		return invalidPLProgram()
	}
	if err := c.diagnostics.expression(c.p, c.d.Source, raw.ExpressionStart, raw.ExpressionEnd, scopes); err != nil {
		return invalidPLProgram()
	}
	variants := 0
	for _, present := range []bool{
		raw.Transaction != nil,
		raw.Dynamic != nil,
		raw.Diagnostics != nil,
		raw.SQL != nil,
		raw.Into != nil,
		raw.IntegerFor != nil,
		raw.Foreach != nil,
		raw.Raise != nil,
		raw.Assert != nil,
		queryLoop,
		raw.Block != nil,
		raw.Loop != nil,
		raw.While != nil,
		raw.Transfer != nil,
		raw.If != nil,
		raw.Case != nil,
		cursor,
		raw.Return,
		raw.ReturnNext != nil,
		raw.Rethrow,
		raw.Target != nil,
	} {
		if present {
			variants++
		}
	}
	if variants != 1 {
		return invalidPLProgram()
	}
	return nil
}

func plQueryShape(query *parser.Select, pos parser.Position, alias ...parser.Identifier) bool {
	if query == nil || len(query.Targets) != 1 {
		return false
	}
	expected := parser.Select{Targets: query.Targets, Pos: pos}
	if len(alias) != 0 && alias[0].Text != "" {
		expected.Labels = alias
	}
	return reflect.DeepEqual(query, &expected)
}

func plPrivateReferences(query *parser.Select, allowed string) bool {
	count := 0
	err := parser.VisitQueryExpressions(query, func(raw parser.Expr) error {
		column, ok := raw.(parser.ColumnExpr)
		if !ok {
			return nil
		}
		for _, part := range column.Name.Parts {
			if strings.ContainsRune(part.Text, 0) {
				if allowed == "" || len(column.Name.Parts) != 1 || part.Text != allowed {
					return fmt.Errorf("stuntgres: foreign PL search reference")
				}
				count++
			}
		}
		return nil
	})
	if allowed != "" {
		return err == nil && count == 1
	}
	return err == nil && count == 0
}

func plSourceSpan(source string, raw parser.Expr, start, end, delimiter parser.Position) bool {
	if raw == nil {
		return start == (parser.Position{}) && end == (parser.Position{}) && delimiter == (parser.Position{})
	}
	return plSourceRange(source, raw.SourcePosition(), start, end, delimiter)
}

func plSourceRange(source string, position, start, end, delimiter parser.Position) bool {
	if start.Character <= 0 ||
		end.Character < start.Character ||
		delimiter.Character < end.Character ||
		start.Offset < 0 ||
		start.Offset >= end.Offset ||
		end.Offset > delimiter.Offset ||
		delimiter.Offset > len(source) {
		return false
	}
	if position.Offset < start.Offset || position.Offset >= end.Offset {
		return false
	}
	// Check local character deltas without recounting the preceding body.
	// The positioned raw node anchors the immutable grammar-owned span.
	return position.Character == start.Character+utf8.RuneCountInString(source[start.Offset:position.Offset]) &&
		end.Character == position.Character+utf8.RuneCountInString(source[position.Offset:end.Offset]) &&
		delimiter.Character == end.Character+utf8.RuneCountInString(source[end.Offset:delimiter.Offset])
}

func plQuerySpan(source string, raw *parser.Select, start, end, delimiter parser.Position) bool {
	if raw == nil {
		return plSourceSpan(source, nil, start, end, delimiter)
	}
	return plSourceRange(source, raw.Pos, start, end, delimiter)
}

func samePLTargetStep(a, b parser.TargetStep) bool {
	if (a.Field == nil) != (b.Field == nil) || a.Subscript != b.Subscript {
		return false
	}
	return a.Field == nil || *a.Field == *b.Field
}

// SameLayout excludes typed Usage, which the caller compares through its mapping
// authority; every cursor recipe, target and implicit namespace remains semantic.
func (p *PLProgram) SameLayout(other *PLProgram) bool {
	if p == nil || other == nil {
		return p == other
	}
	if p.FormalCount != other.FormalCount ||
		p.FoundSlot != other.FoundSlot ||
		p.SearchCount != other.SearchCount ||
		p.Invocation != other.Invocation ||
		p.Function != other.Function ||
		p.Procedure != other.Procedure ||
		p.Source != other.Source ||
		len(p.Variables) != len(other.Variables) ||
		!reflect.DeepEqual(p.Root, other.Root) {
		return false
	}
	for i, v := range p.Variables {
		if v.Role != other.Variables[i].Role || !reflect.DeepEqual(v.Cursor, other.Variables[i].Cursor) {
			return false
		}
	}
	return true
}

func onlyPLInstructionPayload(in PLInstruction, raw *parser.PLStatement, clear func(*PLInstruction)) bool {
	if clear != nil {
		clear(&in)
	}
	return in.Block == nil && raw.Expression == nil && emptyPLInstructionPayload(in)
}

func emptyPLInstructionPayload(in PLInstruction) bool {
	return in.ReturnNext == nil &&
		in.Transaction == nil &&
		in.Dynamic == nil &&
		in.Diagnostics == nil &&
		in.SQL == nil &&
		in.Into == nil &&
		in.IntegerFor == nil &&
		in.Foreach == nil &&
		in.Raise == nil &&
		in.Assert == nil &&
		in.QueryLoop == nil &&
		in.Query == nil &&
		in.Cursor == nil &&
		in.If == nil &&
		in.Case == nil &&
		in.Loop == nil &&
		in.While == nil &&
		in.Transfer == nil &&
		in.Target.Slot == 0 &&
		len(in.Target.Steps) == 0
}
