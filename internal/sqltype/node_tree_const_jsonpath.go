package sqltype

import "fmt"

var releaseJSONPathKinds = map[string]byte{
	"null": 0, "string": 1, "number": 2, "false": 3, "true": 3,
	"&&": 4, "||": 5, "!": 6, "is unknown": 7, "==": 8, "!=": 9,
	"<": 10, ">": 11, "<=": 12, ">=": 13, "+": 14, "-": 15,
	"*": 16, "/": 17, "%": 18, "unary+": 19, "unary-": 20,
	"anyarray": 21, "anykey": 22, "index": 23, "recursive": 24,
	"key": 25, "@": 26, "$": 27, "variable": 28, "filter": 29,
	"exists": 30, "type": 31, "size": 32, "abs": 33, "floor": 34,
	"ceiling": 35, "double": 36, "datetime": 37, "keyvalue": 38,
	"last": 40, "starts with": 41, "like_regex": 42, "bigint": 43,
	"boolean": 44, "date": 45, "decimal": 46, "integer": 47,
	"number_method": 48, "string_method": 49, "time": 50, "time_tz": 51,
	"timestamp": 52, "timestamp_tz": 53,
}

func (w *releaseDatumWriter) jsonpath(v Value) error {
	if v.jsonpathPayload() == nil || v.jsonpathPayload().root == nil {
		return fmt.Errorf("invalid PostgreSQL JSONPath Const")
	}
	header := uint64(1)
	if !v.jsonpathPayload().strict {
		header |= 0x80000000
	}
	if err := w.word(4, header); err != nil {
		return err
	}
	_, err := w.jsonpathNode(v.jsonpathPayload().root, w.at)
	return err
}
func (w *releaseDatumWriter) jsonpathNode(n *jsonpathNode, origin int) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if n == nil {
		return 0, fmt.Errorf("missing PostgreSQL JSONPath node")
	}
	kindName := n.kind
	if kindName == "method" {
		kindName = n.text
		if kindName == "number" || kindName == "string" {
			kindName += "_method"
		}
	}
	kind, ok := releaseJSONPathKinds[kindName]
	if !ok {
		return 0, fmt.Errorf("invalid PostgreSQL JSONPath kind %q", kindName)
	}
	start := w.at
	if err := w.word(1, uint64(kind)); err != nil {
		return 0, err
	}
	if err := w.align(origin, 4); err != nil {
		return 0, err
	}
	next, err := w.reserve(4)
	if err != nil {
		return 0, err
	}
	child := func(n *jsonpathNode, slot int) error {
		if n == nil {
			return nil
		}
		at, err := w.jsonpathNode(n, origin)
		if err != nil {
			return err
		}
		w.patch32(slot, uint32(at-start))
		return nil
	}
	switch kind {
	case 1, 25, 28:
		if err := w.word(4, uint64(len(n.text))); err != nil {
			return 0, err
		}
		if err := w.text(n.text); err != nil {
			return 0, err
		}
		if err := w.word(1, 0); err != nil {
			return 0, err
		}
	case 2:
		// A path number is an untyped numeric; the released item holds its varlena.
		header, err := w.reserve(4)
		if err != nil {
			return 0, err
		}
		if err := w.numeric(n.number); err != nil {
			return 0, err
		}
		w.patch32(header, uint32(w.at-header)<<2)
	case 3:
		value := uint64(0)
		if n.kind == "true" {
			value = 1
		}
		if err := w.word(1, value); err != nil {
			return 0, err
		}
	case 4, 5, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 41, 46:
		slots, err := w.reserve(8)
		if err != nil {
			return 0, err
		}
		if err := child(n.left, slots); err != nil {
			return 0, err
		}
		if err := child(n.right, slots+4); err != nil {
			return 0, err
		}
	case 6, 7, 19, 20, 29, 30, 37, 50, 51, 52, 53:
		slot, err := w.reserve(4)
		if err != nil {
			return 0, err
		}
		if err := child(n.left, slot); err != nil {
			return 0, err
		}
	case 23:
		if err := w.word(4, uint64(len(n.args))); err != nil {
			return 0, err
		}
		slots, err := w.reserve(8 * len(n.args))
		if err != nil {
			return 0, err
		}
		// The released parser initializes absent upper offsets to zero.
		for i, arg := range n.args {
			if err := child(arg.from, slots+8*i); err != nil {
				return 0, err
			}
			if err := child(arg.to, slots+8*i+4); err != nil {
				return 0, err
			}
		}
	case 24:
		if err := w.word(4, uint64(uint32(n.first))); err != nil {
			return 0, err
		}
		if err := w.word(4, uint64(uint32(n.last))); err != nil {
			return 0, err
		}
	case 42:
		if err := w.word(4, uint64(n.flags)); err != nil {
			return 0, err
		}
		slot, err := w.reserve(4)
		if err != nil {
			return 0, err
		}
		if err := w.word(4, uint64(len(n.text))); err != nil {
			return 0, err
		}
		if err := w.text(n.text); err != nil {
			return 0, err
		}
		if err := w.word(1, 0); err != nil {
			return 0, err
		}
		if err := child(n.left, slot); err != nil {
			return 0, err
		}
	}
	if err := child(n.next, next); err != nil {
		return 0, err
	}
	return start, nil
}
