package sqltype

import (
	"context"
	"errors"
	"math"
)

var errNodeTreeOverflow = errors.New("PostgreSQL node-tree payload size overflow")

type nodeTreeWriter struct {
	ctx   context.Context
	count uint64
	bytes []byte
	emit  bool
}

func (w *nodeTreeWriter) text(text string) error {
	if uint64(len(text)) > math.MaxUint64-w.count {
		return errNodeTreeOverflow
	}
	for start := 0; start < len(text); start += 1024 {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		end := min(start+1024, len(text))
		if w.emit {
			w.bytes = append(w.bytes, text[start:end]...)
		}
	}
	w.count += uint64(len(text))
	return nil
}
func (w *nodeTreeWriter) character(c byte) error {
	if w.count == math.MaxUint64 {
		return errNodeTreeOverflow
	}
	w.count++
	if w.emit {
		w.bytes = append(w.bytes, c)
	}
	return nil
}
func (w *nodeTreeWriter) unsigned(n uint64) error {
	var scratch [20]byte
	i := len(scratch)
	for {
		i--
		scratch[i] = '0' + byte(n%10)
		n /= 10
		if n == 0 {
			break
		}
	}
	if uint64(len(scratch)-i) > math.MaxUint64-w.count {
		return errNodeTreeOverflow
	}
	w.count += uint64(len(scratch) - i)
	if w.emit {
		w.bytes = append(w.bytes, scratch[i:]...)
	}
	return nil
}
func (w *nodeTreeWriter) integer(n int64) error {
	if n < 0 {
		if err := w.character('-'); err != nil {
			return err
		}
		return w.unsigned(uint64(-(n + 1)) + 1)
	}
	return w.unsigned(uint64(n))
}
func (w *nodeTreeWriter) boolean(b bool) error {
	if b {
		return w.text("true")
	}
	return w.text("false")
}
func (w *nodeTreeWriter) token(text string, present bool) error {
	if !present {
		return w.text("<>")
	}
	if len(text) == 0 {
		return w.text("\"\"")
	}
	first := text[0]
	if first == '<' || first == '"' || first >= '0' && first <= '9' || (first == '+' || first == '-') && len(text) > 1 && (text[1] >= '0' && text[1] <= '9' || text[1] == '.') {
		if err := w.character('\\'); err != nil {
			return err
		}
	}
	start := 0
	for i := range len(text) {
		if i%1024 == 0 {
			if err := w.ctx.Err(); err != nil {
				return err
			}
		}
		switch text[i] {
		case ' ', '\n', '\t', '(', ')', '{', '}', '\\':
			if err := w.text(text[start:i]); err != nil {
				return err
			}
			if err := w.character('\\'); err != nil {
				return err
			}
			if err := w.character(text[i]); err != nil {
				return err
			}
			start = i + 1
		}
	}
	return w.text(text[start:])
}
func (w *nodeTreeWriter) node(p *NodeTreePayload) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if p == nil {
		return w.text("<>")
	}
	switch p.form {
	case nodeTreeAbsent:
		return w.text("<>")
	case nodeTreeRecord:
		schema := &nodeTreeSchemas[p.kind]
		if err := w.character('{'); err != nil {
			return err
		}
		if err := w.text(schema.tag); err != nil {
			return err
		}
		for i, field := range p.fields {
			if err := w.text(" :"); err != nil {
				return err
			}
			if err := w.text(schema.fields[i]); err != nil {
				return err
			}
			if err := w.character(' '); err != nil {
				return err
			}
			if err := w.field(field); err != nil {
				return err
			}
		}
		return w.character('}')
	case nodeTreeList:
		if err := w.character('('); err != nil {
			return err
		}
		for i, child := range p.children {
			if i != 0 {
				if err := w.character(' '); err != nil {
					return err
				}
			}
			if err := w.node(child); err != nil {
				return err
			}
		}
		return w.character(')')
	case nodeTreeIntList, nodeTreeOidList, nodeTreeBitmap:
		if err := w.character('('); err != nil {
			return err
		}
		prefix := byte('i')
		if p.form == nodeTreeOidList {
			prefix = 'o'
		}
		if p.form == nodeTreeBitmap {
			prefix = 'b'
		}
		if err := w.character(prefix); err != nil {
			return err
		}
		for _, n := range p.numbers {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			if err := w.character(' '); err != nil {
				return err
			}
			if err := w.integer(n); err != nil {
				return err
			}
		}
		return w.character(')')
	case nodeTreeString:
		if err := w.character('"'); err != nil {
			return err
		}
		if p.text != "" {
			if err := w.token(p.text, true); err != nil {
				return err
			}
		}
		return w.character('"')
	case nodeTreeConst:
		return w.constant(p.constant)
	default:
		return errNodeTreeShape
	}
}
func (w *nodeTreeWriter) field(f NodeTreeField) error {
	switch f.kind {
	case nodeTreeInteger:
		return w.integer(int64(f.number))
	case nodeTreeUnsigned:
		return w.unsigned(f.number)
	case nodeTreeBoolean:
		return w.boolean(f.number != 0)
	case nodeTreeToken:
		return w.token(f.text, f.number != 0)
	case nodeTreeCharacter:
		c := byte(f.number)
		if c == 0 {
			return w.text("<>")
		}
		if c == '<' || c == '"' || c >= '0' && c <= '9' || c == ' ' || c == '\n' || c == '\t' || c == '(' || c == ')' || c == '{' || c == '}' || c == '\\' {
			if err := w.character('\\'); err != nil {
				return err
			}
		}
		return w.character(c)
	case nodeTreeChild:
		return w.node(f.node)
	case nodeTreeLocation:
		return w.text("-1")
	case nodeTreeBoolOp:
		switch f.number {
		case 0:
			return w.text("and")
		case 1:
			return w.text("or")
		case 2:
			return w.text("not")
		}
	}
	return errNodeTreeShape
}

func (w *nodeTreeWriter) constant(c *nodeTreeConstant) error {
	if c == nil {
		return errNodeTreeShape
	}
	if err := w.text("{CONST :consttype "); err != nil {
		return err
	}
	if err := w.unsigned(uint64(c.usage.Type.ID())); err != nil {
		return err
	}
	if err := w.text(" :consttypmod "); err != nil {
		return err
	}
	if err := w.integer(int64(c.usage.Typmod)); err != nil {
		return err
	}
	if err := w.text(" :constcollid "); err != nil {
		return err
	}
	if err := w.unsigned(uint64(c.usage.Collation.ID)); err != nil {
		return err
	}
	if err := w.text(" :constlen "); err != nil {
		return err
	}
	if err := w.integer(int64(c.length)); err != nil {
		return err
	}
	if err := w.text(" :constbyval "); err != nil {
		return err
	}
	if err := w.boolean(c.byval); err != nil {
		return err
	}
	if err := w.text(" :constisnull "); err != nil {
		return err
	}
	if err := w.boolean(c.value.IsNull()); err != nil {
		return err
	}
	if err := w.text(" :location -1 :constvalue "); err != nil {
		return err
	}
	if c.value.IsNull() {
		if err := w.text("<>"); err != nil {
			return err
		}
	} else {
		n := len(c.image)
		if c.byval {
			n = c.length
		}
		if err := w.unsigned(uint64(n)); err != nil {
			return err
		}
		if err := w.text(" [ "); err != nil {
			return err
		}
		for i, b := range c.image {
			if i%256 == 0 {
				if err := w.ctx.Err(); err != nil {
					return err
				}
			}
			if err := w.integer(int64(int8(b))); err != nil {
				return err
			}
			if err := w.character(' '); err != nil {
				return err
			}
		}
		if err := w.character(']'); err != nil {
			return err
		}
	}
	return w.character('}')
}
