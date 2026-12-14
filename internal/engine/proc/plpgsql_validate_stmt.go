package proc

import (
	"reflect"
	"slices"
	"strings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"unicode/utf8"
)

// checkStatements checks a statement list against its checked instructions in order.
func (c *plValidator) checkStatements(instructions []PLInstruction, statements []parser.PLStatement, scopes []*PLBlock) error {
	if len(instructions) != len(statements) {
		return invalidPLProgram()
	}
	for i, instruction := range instructions {
		raw := &statements[i]
		if err := c.checkInstructionShape(scopes, instruction, raw); err != nil {
			return err
		}
		switch {
		case raw.ReturnNext != nil:
			if err := c.checkReturnNext(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Transaction != nil:
			if !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Transaction = nil }) ||
				*instruction.Transaction != *raw.Transaction ||
				!parser.ValidPLTransaction(raw.Transaction, raw.Pos) {
				return invalidPLProgram()
			}
		case raw.Dynamic != nil:
			if !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Dynamic = nil }) ||
				!c.p.validDynamic(c.d, raw, instruction.Dynamic, scopes, c.diagnostics) {
				return invalidPLProgram()
			}
		case raw.Diagnostics != nil:
			if err := c.checkGetDiagnostics(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.SQL != nil:
			if err := c.checkSQL(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Into != nil:
			if err := c.checkInto(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Raise != nil || raw.Assert != nil:
			if err := c.checkRaiseOrAssert(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.IntegerFor != nil:
			if err := c.checkIntegerFor(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Foreach != nil:
			if err := c.checkForeach(scopes, instruction, raw); err != nil {
				return err
			}
		case instruction.QueryLoop != nil:
			if err := c.checkQueryLoop(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.While != nil:
			if err := c.checkWhile(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Loop != nil:
			if !raw.Loop.IsLoop ||
				!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Loop = nil }) ||
				c.checkBlock(instruction.Loop, raw.Loop, scopes) != nil {
				return invalidPLProgram()
			}
		case raw.Transfer != nil:
			target, err := resolvePLControl(raw.Transfer, raw.Pos, scopes)
			if err != nil ||
				target != instruction.Transfer ||
				instruction.Block != nil ||
				instruction.If != nil ||
				instruction.Case != nil ||
				instruction.Cursor != nil ||
				instruction.Target.Slot != 0 ||
				len(instruction.Target.Steps) != 0 ||
				!c.matchQuery(instruction.Query, raw.Expression, raw.Transfer.Alias) {
				return invalidPLProgram()
			}
		case raw.Cursor != nil:
			if err := c.checkCursor(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Block != nil:
			if raw.Block.IsLoop || !emptyPLInstructionPayload(instruction) || c.checkBlock(instruction.Block, raw.Block, scopes) != nil {
				return invalidPLProgram()
			}
		case raw.If != nil || raw.Case != nil:
			if err := c.checkConditionalStatement(scopes, instruction, raw); err != nil {
				return err
			}
		case raw.Rethrow:
			if !onlyPLInstructionPayload(instruction, raw, nil) {
				return invalidPLProgram()
			}
		default:
			if err := c.checkAssignmentOrReturn(scopes, instruction, raw); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkReturnNext checks a RETURN NEXT instruction.
func (c *plValidator) checkReturnNext(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	value := raw.ReturnNext
	if !c.d.ReturnsSet ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.ReturnNext = nil }) ||
		!plSourceSpan(c.d.Source, value.Expression, value.Start, value.End, value.Delimiter) {
		return invalidPLProgram()
	}
	if value.Expression == nil {
		end := value.BareTerminator
		if len(c.d.OutputFormals) == 0 || *instruction.ReturnNext != (plReturnNext{Outputs: true}) ||
			value.Alias != (parser.Identifier{}) ||
			end.Offset <= raw.Pos.Offset || end.Offset >= len(c.d.Source) || c.d.Source[end.Offset] != ';' ||
			end.Character != raw.Pos.Character+utf8.RuneCountInString(c.d.Source[raw.Pos.Offset:end.Offset]) {
			return invalidPLProgram()
		}
		return nil
	}
	if len(c.d.OutputFormals) != 0 || value.BareTerminator != (parser.Position{}) {
		return invalidPLProgram()
	}
	checked, err := c.p.compileReturnNext(value.Expression, scopes)
	if err != nil || *checked != *instruction.ReturnNext {
		return invalidPLProgram()
	}
	return nil
}

// checkGetDiagnostics checks a GET DIAGNOSTICS instruction.
func (c *plValidator) checkGetDiagnostics(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if !validPLDiagnosticsSource(c.d.Source, raw.Pos, raw.Diagnostics) {
		return invalidPLProgram()
	}
	expected, err := c.p.compileDiagnostics(raw.Diagnostics, scopes)
	if err != nil ||
		raw.Diagnostics.Pos != raw.Pos ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Diagnostics = nil }) ||
		!reflect.DeepEqual(expected, instruction.Diagnostics) {
		return invalidPLProgram()
	}
	if c.diagnostics.diagnostics(c.p, c.d.Source, raw.Diagnostics, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkSQL checks a static SQL instruction.
func (c *plValidator) checkSQL(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.SQL, instruction.SQL
	if checked == nil ||
		checked.Query != q.Query ||
		checked.Kind != q.Kind ||
		q.Kind == parser.PLReturnQuerySQL && !c.d.ReturnsSet ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.SQL = nil }) ||
		!validPLSQLSource(c.d.Source, raw.Pos, q) {
		return invalidPLProgram()
	}
	if c.diagnostics.expression(c.p, c.d.Source, q.Start, q.End, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkInto checks a SELECT INTO instruction and its targets.
func (c *plValidator) checkInto(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.Into, instruction.Into
	position, supported := plQueryLoopPosition(q.Query)
	if !supported ||
		checked == nil ||
		checked.Query != q.Query ||
		checked.Strict != q.Strict ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Into = nil }) ||
		!validPLIntoSource(c.d.Source, q, position) {
		return invalidPLProgram()
	}
	expected, err := c.p.compileInto(q, scopes)
	if err != nil || len(expected.Targets) != len(checked.Targets) {
		return invalidPLProgram()
	}
	for j, target := range expected.Targets {
		if !reflect.DeepEqual(target, checked.Targets[j]) {
			return invalidPLProgram()
		}
	}
	if c.diagnostics.into(c.p, c.d.Source, q, checked, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkRaiseOrAssert checks a RAISE or ASSERT instruction and its operand queries.
func (c *plValidator) checkRaiseOrAssert(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Raise, in.Assert = nil, nil }) {
		return invalidPLProgram()
	}
	operand := func(value parser.PLExpression, checked *parser.Select, required bool) bool {
		return (!required || value.Expression != nil) &&
			value.Alias == (parser.Identifier{}) &&
			plSourceSpan(c.d.Source, value.Expression, value.Start, value.End, value.Delimiter) &&
			c.matchQuery(checked, value.Expression) &&
			c.diagnostics.expression(c.p, c.d.Source, value.Start, value.End, scopes) == nil
	}
	if raw.Raise != nil {
		if !c.p.validRaise(raw.Raise, instruction.Raise, raw.Pos) {
			return invalidPLProgram()
		}
		for i, value := range raw.Raise.Arguments {
			if !operand(value, instruction.Raise.Arguments[i], true) {
				return invalidPLProgram()
			}
		}
		for i, option := range raw.Raise.Options {
			if !operand(option.Value, instruction.Raise.Options[i].Query, true) {
				return invalidPLProgram()
			}
		}
	} else if !operand(raw.Assert.Condition, instruction.Assert.Condition, true) || !operand(raw.Assert.Message, instruction.Assert.Message, false) {
		return invalidPLProgram()
	}
	return nil
}

// checkIntegerFor checks an integer FOR loop, its counter slot and its body.
func (c *plValidator) checkIntegerFor(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.IntegerFor, instruction.IntegerFor
	if checked == nil ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.IntegerFor = nil }) ||
		len(q.Targets) != 1 ||
		q.Targets[0] == nil ||
		len(q.TargetCommas) != 0 ||
		q.Body == nil ||
		!q.Body.IsLoop ||
		checked.Reverse != q.Reverse ||
		c.slot >= len(c.p.Variables) ||
		checked.Counter != c.slot {
		return invalidPLProgram()
	}
	name, err := c.p.integerForName(q.Targets[0], q.Lower.Start, scopes)
	if err != nil || checked.Name != name || c.diagnostics.integerFor(c.p, c.d.Source, q, scopes) != nil {
		return invalidPLProgram()
	}
	for i, operand := range []parser.PLExpression{q.Lower, q.Upper, q.Step} {
		checkedQuery := []*parser.Select{checked.Lower, checked.Upper, checked.Step}[i]
		if i < 2 && operand.Expression == nil ||
			!plSourceSpan(c.d.Source, operand.Expression, operand.Start, operand.End, operand.Delimiter) ||
			!c.matchQuery(checkedQuery, operand.Expression, operand.Alias) {
			return invalidPLProgram()
		}
	}
	if !plIntegerForDelimiters(c.d.Source, q) {
		return invalidPLProgram()
	}
	v := c.p.Variables[c.slot]
	if v.Name != name ||
		v.Role != PLIntegerForSlot ||
		v.Record ||
		v.Constant ||
		v.NotNull ||
		v.Cursor != nil ||
		v.InheritInputCollation ||
		!v.Usage.Valid() ||
		v.Usage.Type.ID() != sqltype.Int4 ||
		v.Usage != v.Usage.Type.Usage() {
		return invalidPLProgram()
	}
	counter := c.slot
	c.slot++
	if c.checkBlock(checked.Body, q.Body, scopes, map[string]int{name: counter}) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkForeach checks a FOREACH loop, its targets and its body.
func (c *plValidator) checkForeach(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.Foreach, instruction.Foreach
	if checked == nil || !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Foreach = nil }) ||
		len(q.Targets) == 0 || q.Source.Expression == nil || q.Source.Alias != (parser.Identifier{}) ||
		!plSourceSpan(c.d.Source, q.Source.Expression, q.Source.Start, q.Source.End, q.Source.Delimiter) ||
		q.Source.Delimiter.Offset+4 > len(c.d.Source) || !strings.EqualFold(c.d.Source[q.Source.Delimiter.Offset:q.Source.Delimiter.Offset+4], "loop") ||
		q.Body == nil || !q.Body.IsLoop || checked.Slice != q.Slice || checked.SliceSpecified != q.SliceSpecified || checked.SlicePos != q.SlicePos ||
		!q.SliceSpecified && (q.Slice != 0 || q.SlicePos != (parser.Position{})) || !c.matchQuery(checked.Query, q.Source.Expression) {
		return invalidPLProgram()
	}
	targets, err := c.p.foreachTargets(q, scopes)
	if err != nil ||
		!reflect.DeepEqual(targets, checked.Targets) ||
		c.diagnostics.foreach(c.p, q, scopes) != nil ||
		c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkQueryLoop checks a FOR-over-query loop, its destinations and its body.
func (c *plValidator) checkQueryLoop(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q := raw.QueryLoop
	checked := instruction.QueryLoop
	position, supported := plQueryLoopPosition(q.Query)
	if checked == nil ||
		!supported ||
		c.p.queryForSourceError(q, scopes) != nil ||
		q.TrailingComma != (parser.Position{}) ||
		!plSourceRange(c.d.Source, position, q.Start, q.End, q.Delimiter) ||
		q.Delimiter.Offset+4 > len(c.d.Source) ||
		!strings.EqualFold(c.d.Source[q.Delimiter.Offset:q.Delimiter.Offset+4], "loop") ||
		q.Body == nil ||
		!q.Body.IsLoop ||
		q.Body.Pos != q.Delimiter ||
		checked.Query != q.Query ||
		!onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.QueryLoop = nil }) ||
		!c.advanceQueryLoopStart(raw.Pos) {
		return invalidPLProgram()
	}
	expected, err := c.diagnostics.queryLoop(c.p, raw.Pos, q, scopes)
	if err != nil || expected.WholeRow != checked.WholeRow ||
		!slices.EqualFunc(expected.Targets, checked.Targets, func(a, b PLTarget) bool {
			return a.Slot == b.Slot && slices.EqualFunc(a.Steps, b.Steps, samePLTargetStep)
		}) ||
		c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// Statement lists, nested bodies, conditional arms and exception handlers
// are visited in source order. Count only the gap from the last FOR anchor.
func (c *plValidator) advanceQueryLoopStart(pos parser.Position) bool {
	prev := c.queryLoopStart
	source := c.d.Source
	if pos.Offset <= prev.Offset || !utf8.RuneStart(source[pos.Offset]) ||
		pos.Character != prev.Character+utf8.RuneCountInString(source[prev.Offset:pos.Offset]) {
		return false
	}
	c.queryLoopStart = pos
	return true
}

// checkWhile checks a WHILE loop and its body.
func (c *plValidator) checkWhile(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	q, checked := raw.While, instruction.While
	condition := q.Condition
	if checked == nil || !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.While = nil }) ||
		condition.Expression == nil || !plSourceSpan(c.d.Source, condition.Expression, condition.Start, condition.End, condition.Delimiter) ||
		condition.Delimiter.Offset+4 > len(c.d.Source) || !strings.EqualFold(c.d.Source[condition.Delimiter.Offset:condition.Delimiter.Offset+4], "loop") ||
		q.Body == nil || !q.Body.IsLoop || q.Body.Pos != condition.Delimiter ||
		!c.matchQuery(checked.Condition, condition.Expression, condition.Alias) {
		return invalidPLProgram()
	}
	if c.diagnostics.expression(c.p, c.d.Source, condition.Start, condition.End, scopes) != nil || c.checkBlock(checked.Body, q.Body, scopes) != nil {
		return invalidPLProgram()
	}
	return nil
}

// checkCursor checks a cursor instruction and, for a cursor FOR loop, its record slot and body.
func (c *plValidator) checkCursor(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Cursor == nil || !onlyPLInstructionPayload(instruction, raw, func(in *PLInstruction) { in.Cursor = nil }) {
		return invalidPLProgram()
	}
	if !c.p.validCursorInstruction(raw.Cursor, instruction.Cursor, scopes) {
		return invalidPLProgram()
	}
	if err := c.diagnostics.cursor(c.p, c.d.Source, raw.Cursor, instruction.Cursor, scopes); err != nil {
		return invalidPLProgram()
	}
	if query := instruction.Cursor.ArgumentQuery; query != nil {
		if c.queries[query] {
			return invalidPLProgram()
		}
		c.queries[query] = true
	}
	if raw.Cursor.Loop != nil {
		if !raw.Cursor.Loop.IsLoop || instruction.Cursor.Loop == nil || instruction.Cursor.Loop.Control != nil {
			return invalidPLProgram()
		}
		loop := instruction.Cursor.Loop
		if c.slot >= len(c.p.Variables) ||
			instruction.Cursor.LoopSlot != c.slot ||
			loop == nil ||
			loop.FunctionScope ||
			loop.Syntax != nil ||
			loop.Label != "" ||
			len(loop.Declarations) != 0 ||
			len(loop.Statements) != 1 ||
			loop.Statements[0].Syntax != nil ||
			!emptyPLInstructionPayload(loop.Statements[0]) ||
			len(loop.Bindings) != 1 ||
			loop.Bindings[raw.Cursor.LoopName.Text] != c.slot ||
			loop.HandlerScope != nil ||
			len(loop.Handlers) != 0 {
			return invalidPLProgram()
		}
		v := c.p.Variables[c.slot]
		if v.Name != raw.Cursor.LoopName.Text ||
			!v.Record ||
			v.Role != plLoopRecordSlot ||
			v.Usage != (sqltype.Usage{}) ||
			v.Constant ||
			v.NotNull ||
			v.Cursor != nil ||
			v.InheritInputCollation {
			return invalidPLProgram()
		}
		c.slot++
		if err := c.checkBlock(loop.Statements[0].Block, raw.Cursor.Loop, append(scopes, loop)); err != nil {
			return err
		}
	} else if instruction.Cursor.Loop != nil || instruction.Cursor.LoopSlot != -1 {
		return invalidPLProgram()
	}
	return nil
}

// checkAssignmentOrReturn checks an assignment target or a RETURN against the result policy.
func (c *plValidator) checkAssignmentOrReturn(scopes []*PLBlock, instruction PLInstruction, raw *parser.PLStatement) error {
	if instruction.Block != nil ||
		instruction.If != nil ||
		instruction.Case != nil ||
		instruction.Cursor != nil ||
		!c.matchQuery(instruction.Query, raw.Expression) {
		return invalidPLProgram()
	}
	if !raw.Return {
		target, err := c.p.ResolveTarget(raw.Target, scopes)
		if err != nil ||
			raw.InvalidAssignmentHead() != "" ||
			target.Slot < 0 ||
			target.Slot >= len(c.p.Variables) ||
			target.Slot != instruction.Target.Slot ||
			!slices.EqualFunc(target.Steps, instruction.Target.Steps, samePLTargetStep) ||
			c.p.Variables[target.Slot].Constant {
			return invalidPLProgram()
		}
	}
	if raw.Return {
		if instruction.Target.Slot != 0 || len(instruction.Target.Steps) != 0 {
			return invalidPLProgram()
		}
		policy := PLReturnPolicy(c.d.Result, len(c.d.OutputFormals), c.p.Procedure)
		if raw.Expression != nil && (policy.Code != "" || c.d.ReturnsSet) ||
			raw.Expression == nil && !c.d.ReturnsSet && !c.p.Procedure && !c.d.Void() && c.d.Invocation != EventTriggerInvocation && len(c.d.OutputFormals) == 0 {
			return invalidPLProgram()
		}
	}
	return nil
}

func (p *PLProgram) validCursorInstruction(raw *parser.PLCursorStatement, in *PLCursorInstruction, scopes []*PLBlock) bool {
	if (raw.Action == parser.PLForCursor) != (raw.Loop != nil) {
		return false
	}
	if !plQuerySpan(p.Source, raw.Query, raw.QueryStart, raw.QueryEnd, raw.QueryDelimiter) ||
		!plSourceSpan(p.Source, raw.Command, raw.CommandStart, raw.CommandEnd, raw.CommandDelimiter) ||
		!plSourceSpan(p.Source, raw.Motion.Count, raw.Motion.CountStart, raw.Motion.CountEnd, raw.Motion.CountDelimiter) {
		return false
	}
	for _, value := range raw.Using {
		if value.Expression == nil || !plSourceSpan(p.Source, value.Expression, value.Start, value.End, value.Delimiter) {
			return false
		}
	}
	for _, actual := range raw.Arguments {
		if actual.Expression == nil || !plSourceSpan(p.Source, actual.Expression, actual.Start, actual.End, actual.Delimiter) {
			return false
		}
	}
	var targetSource parser.Expr
	if len(raw.Targets) != 0 {
		targetSource = raw.Targets[0]
	}
	if !plSourceSpan(p.Source, targetSource, raw.TargetsStart, raw.TargetsEnd, raw.TargetsDelimiter) {
		return false
	}
	target, err := p.ResolveTarget(raw.Variable, scopes)
	if err != nil || len(target.Steps) != 0 || target.Slot != in.Slot || in.Slot < 0 || in.Slot >= len(p.Variables) {
		return false
	}
	v := p.Variables[in.Slot]
	if v.Record || !v.Usage.Valid() || v.Usage.Type.ID() != sqltype.Refcursor || raw.Action < parser.PLOpenCursor || raw.Action > parser.PLForCursor {
		return false
	}
	if raw.Action == parser.PLFetchCursor && raw.Motion.Counted {
		return false
	}
	if len(raw.Targets) != len(in.Targets) {
		return false
	}
	for i, source := range raw.Targets {
		target, err := p.ResolveTarget(source, scopes)
		if err != nil || !reflect.DeepEqual(target, in.Targets[i]) || p.Variables[target.Slot].Constant {
			return false
		}
	}
	if raw.Action != parser.PLOpenCursor && raw.Action != parser.PLForCursor {
		return len(in.Arguments) == 0 && in.ArgumentQuery == nil
	}
	if v.Cursor == nil {
		return raw.Action != parser.PLForCursor && !raw.HasArguments && len(in.Arguments) == 0 && in.ArgumentQuery == nil && (raw.Query != nil || raw.Command != nil)
	}
	recipe := v.Cursor
	if raw.Query != nil ||
		raw.Command != nil ||
		len(in.Arguments) != len(recipe.Arguments) ||
		len(raw.Arguments) != len(recipe.Arguments) ||
		raw.HasArguments != (len(recipe.Arguments) > 0) {
		return false
	}
	for j, slot := range recipe.Arguments {
		found := false
		for i, actual := range raw.Arguments {
			matches := actual.Name.Text == p.Variables[slot].Name
			if actual.Name.Text == "" {
				matches = i == j
			}
			if !matches {
				continue
			}
			if found ||
				in.Arguments[j].Slot != slot ||
				in.Arguments[j].Scope != nil ||
				in.Arguments[j].Query != nil ||
				in.Arguments[j].Start != actual.Start ||
				in.Arguments[j].End != actual.End ||
				in.Arguments[j].Delimiter != actual.Delimiter ||
				!reflect.DeepEqual(in.Arguments[j].Expression, actual.Expression) {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return reflect.DeepEqual(in.ArgumentQuery, p.cursorArgumentQuery(in.Arguments, raw.Arguments)) &&
		(in.ArgumentQuery == nil || plPrivateReferences(in.ArgumentQuery, ""))
}
