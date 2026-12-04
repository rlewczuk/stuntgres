package proc

import (
	"fmt"

	"stuntgres/internal/parser"
)

const plQueryLoopTargetLimit = 1024

func (d *plDiagnosticDatums) queryLoop(p *PLProgram, start parser.Position, raw *parser.PLQueryLoop, scopes []*PLBlock) (*plQueryLoop, error) {
	checked := &plQueryLoop{Query: raw.Query, Targets: make([]PLTarget, min(len(raw.Targets), plQueryLoopTargetLimit))}
	err := parser.VisitPLQueryLoopTargets(p.Source, start, raw, &d.names, func(i int, parts []parser.Identifier, bareWord string, next byte, nextPos parser.Position) error {
		target, whole, err := p.queryLoopTarget(parts, bareWord, i == 0, next, nextPos, scopes)
		if err != nil {
			return err
		}
		if i+1 == plQueryLoopTargetLimit && next == ',' {
			return parser.PLPositionError("54000", "too many INTO variables specified", nextPos)
		}
		checked.Targets[i] = target
		checked.WholeRow = checked.WholeRow || whole
		if len(target.Steps) != 0 {
			d.field(target.Slot, target.Steps[0].Field.Text)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !checked.WholeRow {
		// PostgreSQL allocates one parser-private ROW for either scalar shape.
		d.extra++
	}
	if err := d.expression(p, p.Source, raw.Start, raw.End, scopes); err != nil {
		return nil, err
	}
	return checked, nil
}

func (p *PLProgram) queryLoopTarget(parts []parser.Identifier, bareWord string, first bool, next byte, nextPos parser.Position, scopes []*PLBlock) (PLTarget, bool, error) {
	count := len(parts)
	suffix := next == '.' || next == '['
	name := func() string {
		text := parts[0].Text
		for i := 1; i < count; i++ {
			text += "." + parts[i].Text
		}
		return text
	}
	pos := parts[0].Pos
	slot, used, found, err := plDiagnosticParent(p, parts, scopes)
	if err != nil {
		return PLTarget{}, false, err
	}
	if !found && bareWord != "" && parser.IsPLUnreservedKeyword(parts[0].Text) {
		return PLTarget{}, false, plQueryLoopUnexpected(bareWord, pos)
	}
	if !found && (count > 1 || !first || next == ',') {
		return PLTarget{}, false, parser.PLPositionError("42601", fmt.Sprintf(`"%s" is not a known variable`, name()), pos)
	}
	// The initial datum is followed by grammar lookahead. The scalar-list
	// reader, on the other hand, checks later datums before reading a suffix.
	if first && suffix {
		return PLTarget{}, false, plQueryLoopUnexpected(string(next), nextPos)
	}
	if !found {
		return PLTarget{}, false, parser.PLPositionError("42601", "loop variable of loop over rows must be a record variable or list of scalar variables", pos)
	}
	variable := p.Variables[slot]
	whole := used == count && plRowVariable(variable)
	if first && whole && next == ',' {
		return PLTarget{}, false, plQueryLoopUnexpected(",", nextPos)
	}
	if variable.Constant {
		return PLTarget{}, false, parser.PLPositionError("22005", fmt.Sprintf(`variable "%s" is declared CONSTANT`, variable.Name), pos)
	}
	if !first && whole {
		return PLTarget{}, false, parser.PLPositionError("42601", fmt.Sprintf(`"%s" is not a scalar variable`, name()), pos)
	}
	if suffix {
		return PLTarget{}, false, plQueryLoopUnexpected(string(next), nextPos)
	}
	target := PLTarget{Slot: slot}
	if used < count {
		// An unqualified record can consume three components, but only its
		// first field is a datum. This is not nested field assignment.
		field := parts[used]
		target.Steps = []parser.TargetStep{{Field: &field}}
	}
	return target, whole, nil
}

func plQueryLoopUnexpected(token string, pos parser.Position) error {
	return parser.PLPositionError("42601", fmt.Sprintf(`syntax error at or near "%s"`, token), pos)
}

func plQueryLoopPosition(statement parser.Statement) (parser.Position, bool) {
	switch q := statement.(type) {
	case *parser.Select:
		if q != nil {
			return q.Pos, true
		}
	case *parser.Insert:
		if q != nil {
			return q.Pos, true
		}
	case *parser.Update:
		if q != nil {
			return q.Pos, true
		}
	case *parser.Delete:
		if q != nil {
			return q.Pos, true
		}
	case *parser.Merge:
		if q != nil {
			return q.Pos, true
		}
	}
	return parser.Position{}, false
}
