package sqltype

import (
	"context"

	"stuntgres/internal/sqlstate"
)

// Native JSONB is the container/JEntry tree, never its version+JSON wire form.
// Stored object order is preserved; no input builder sorting/deduplication runs.
func nativeJSONB(ctx context.Context, p string) (jsonbNode, error) {
	if err := ctx.Err(); err != nil {
		return jsonbNode{}, err
	}
	if len(p) < 4 {
		return jsonbNode{}, nativeLayoutError()
	}
	header := native32(p)
	kind := header & 0x60000000
	if kind != 0x20000000 && kind != 0x40000000 {
		return jsonbNode{}, sqlstate.New("XX000", "unknown type of jsonb container")
	}
	count := int(header & 0x0fffffff)
	object := kind == 0x20000000
	entries := count
	if object {
		entries *= 2
	}
	if entries > (len(p)-4)/4 {
		return jsonbNode{}, nativeLayoutError()
	}
	dataAt := 4 + entries*4
	offset := 0
	node := jsonbNode{kind: jsonbArray}
	if object {
		node.kind = jsonbObject
		node.fields = make([]jsonbEntry, count)
	} else {
		node.items = make([]jsonbNode, count)
	}
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return jsonbNode{}, err
		}
		entry := native32(p[4+i*4:])
		size := int(entry & 0x0fffffff)
		end := offset + size
		if entry&0x80000000 != 0 {
			end = size
		}
		if end < offset || end > len(p)-dataAt {
			return jsonbNode{}, nativeLayoutError()
		}
		if object && i < count && entry&0x70000000 != 0 {
			return jsonbNode{}, sqlstate.New("XX000", "unexpected jsonb type as object key")
		}
		at, limit := dataAt+offset, dataAt+end
		var child jsonbNode
		switch entry & 0x70000000 {
		case 0:
			child = jsonbNode{kind: jsonbString, text: p[at:limit]}
		case 0x10000000:
			at = (at + 3) & -4
			if at > len(p) {
				return jsonbNode{}, nativeLayoutError()
			}
			payload, _, err := nativeVarlena(p, at)
			if err != nil {
				return jsonbNode{}, err
			}
			v, err := nativeNumeric(nil, payload)
			if err != nil {
				return jsonbNode{}, err
			}
			child = jsonbNode{kind: jsonbNumber, number: jsonbDecimal{digits: v.text, exponent: v.exponent, scale: v.scale, negative: v.negative, special: v.special}}
		case 0x20000000:
			child = jsonbNode{kind: jsonbBoolean}
		case 0x30000000:
			child = jsonbNode{kind: jsonbBoolean, boolean: true}
		case 0x40000000:
			child = jsonbNode{kind: jsonbNull}
		default:
			// Released fillJsonbValue treats all remaining kinds as a container; its
			// JBE_ISCONTAINER test is an Assert, not runtime SQL validation.
			at = (at + 3) & -4
			if at > len(p) {
				return jsonbNode{}, nativeLayoutError()
			}
			var err error
			child, err = nativeJSONB(ctx, p[at:])
			if err != nil {
				return jsonbNode{}, err
			}
		}
		if object {
			if i < count {
				node.fields[i].key = child.text
				node.fields[i].ordinal = i
			} else {
				node.fields[i-count].value = child
			}
		} else {
			node.items[i] = child
		}
		offset = end
	}
	if header&0x10000000 != 0 && !object {
		if count != 1 {
			return jsonbNode{}, nativeLayoutError()
		}
		return node.items[0], nil
	}
	return node, nil
}
