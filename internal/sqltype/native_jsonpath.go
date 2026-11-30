package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

type nativePathEntry struct {
	node   *jsonpathNode
	active bool
}

var nativePathNames = [54]string{
	4: "&&", 5: "||", 6: "!", 7: "is unknown", 8: "==", 9: "!=", 10: "<", 11: ">", 12: "<=", 13: ">=", 14: "+", 15: "-", 16: "*", 17: "/", 18: "%", 19: "unary+", 20: "unary-", 29: "filter", 30: "exists", 31: "type", 32: "size", 33: "abs", 34: "floor", 35: "ceiling", 36: "double", 37: "datetime", 38: "keyvalue", 41: "starts with", 43: "bigint", 44: "boolean", 45: "date", 46: "decimal", 47: "integer", 48: "number", 49: "string", 50: "time", 51: "time_tz", 52: "timestamp", 53: "timestamp_tz",
}

// Stored JSONPath item offsets are relative to each item's first byte; only the
// next-field is globally aligned. A variable-width next item may be unaligned.
func nativeJSONPath(ctx context.Context, d *Descriptor, p string) (Value, error) {
	if len(p) < 5 {
		return Value{}, nativeLayoutError()
	}
	data := p[4:]
	nodes := make(map[int]nativePathEntry)
	var decode func(int) (*jsonpathNode, error)
	decode = func(at int) (*jsonpathNode, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if at < 0 || at >= len(data) {
			return nil, nativeLayoutError()
		}
		if entry, ok := nodes[at]; ok {
			if entry.active {
				return nil, nativeLayoutError()
			}
			return entry.node, nil
		}
		pos := (at + 1 + 3) & -4
		if pos > len(data)-4 {
			return nil, nativeLayoutError()
		}
		next := int(int32(native32(data[pos:])))
		pos += 4
		n := &jsonpathNode{}
		nodes[at] = nativePathEntry{node: n, active: true}
		need := func(size int) bool { return size >= 0 && pos <= len(data)-size }
		child := func(offset int, optional bool) (*jsonpathNode, error) {
			if offset == 0 && optional {
				return nil, nil
			}
			target := at + offset
			if offset == 0 || target < 0 || target >= len(data) {
				return nil, nativeLayoutError()
			}
			return decode(target)
		}
		unary := func(optional bool) error {
			if !need(4) {
				return nativeLayoutError()
			}
			var err error
			n.left, err = child(int(int32(native32(data[pos:]))), optional)
			return err
		}
		binary := func(optional bool) error {
			if !need(8) {
				return nativeLayoutError()
			}
			var err error
			n.left, err = child(int(int32(native32(data[pos:]))), optional)
			if err != nil {
				return err
			}
			n.right, err = child(int(int32(native32(data[pos+4:]))), optional)
			return err
		}
		typ := data[at]
		var err error
		switch typ {
		case 0:
			n.kind = "null"
		case 1, 25, 28:
			if !need(4) {
				return nil, nativeLayoutError()
			}
			length := int(int32(native32(data[pos:])))
			pos += 4
			if !need(length+1) || length < 0 {
				return nil, nativeLayoutError()
			}
			n.text = data[pos : pos+length]
			n.kind = "string"
			if typ == 25 {
				n.kind = "key"
			}
			if typ == 28 {
				n.kind = "variable"
			}
		case 2:
			n.kind = "number"
			if !need(1) {
				return nil, nativeLayoutError()
			}
			var payload string
			payload, _, err = nativeVarlena(data, pos)
			if err == nil {
				n.number, err = nativeNumeric(nil, payload)
			}
		case 3:
			if !need(1) {
				return nil, nativeLayoutError()
			}
			n.kind = "false"
			if data[pos] != 0 {
				n.kind = "true"
			}
		case 4, 5, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 41:
			n.kind = nativePathNames[typ]
			err = binary(false)
		case 6, 7, 19, 20, 29, 30:
			n.kind = nativePathNames[typ]
			err = unary(false)
		case 21:
			n.kind = "anyarray"
		case 22:
			n.kind = "anykey"
		case 23:
			n.kind = "index"
			if !need(4) {
				return nil, nativeLayoutError()
			}
			count := int(int32(native32(data[pos:])))
			pos += 4
			if count < 0 || count > (len(data)-pos)/8 {
				return nil, nativeLayoutError()
			}
			n.args = make([]jsonpathIndex, count)
			for i := range count {
				from, to := int(int32(native32(data[pos+i*8:]))), int(int32(native32(data[pos+i*8+4:])))
				n.args[i].from, err = child(from, false)
				if err != nil {
					return nil, err
				}
				n.args[i].to, err = child(to, true)
				if err != nil {
					return nil, err
				}
			}
		case 24:
			if !need(8) {
				return nil, nativeLayoutError()
			}
			n.kind = "recursive"
			n.first = int32(native32(data[pos:]))
			n.last = int32(native32(data[pos+4:]))
		case 26:
			n.kind = "@"
		case 27:
			n.kind = "$"
		case 40:
			n.kind = "last"
		case 31, 32, 33, 34, 35, 36, 37, 38, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53:
			n.kind = "method"
			n.text = nativePathNames[typ]
			if typ == 46 {
				err = binary(true)
			} else if typ == 37 || typ >= 50 {
				err = unary(true)
			}
		case 42:
			n.kind = "like_regex"
			if !need(12) {
				return nil, nativeLayoutError()
			}
			n.flags = byte(native32(data[pos:]))
			offset := int(int32(native32(data[pos+4:])))
			length := int(int32(native32(data[pos+8:])))
			pos += 12
			if length < 0 || !need(length+1) {
				return nil, nativeLayoutError()
			}
			n.text = data[pos : pos+length]
			n.left, err = child(offset, false)
		default:
			return nil, sqlstate.New("XX000", fmt.Sprintf("unrecognized jsonpath item type: %d", typ))
		}
		if err != nil {
			return nil, err
		}
		if next > 0 {
			n.next, err = child(next, false)
			if err != nil {
				return nil, err
			}
		}
		nodes[at] = nativePathEntry{node: n}
		return n, nil
	}
	root, err := decode(0)
	if err != nil {
		return Value{}, err
	}
	payload := &jsonpathPayload{strict: native32(p)&0x80000000 == 0, root: root}
	text, err := printJSONPath(ctx, payload)
	if err != nil {
		return Value{}, err
	}
	return Value{typ: d, jsonpath: payload, text: text}, nil
}
