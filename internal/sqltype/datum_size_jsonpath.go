package sqltype

import "context"

// flattenJsonPathParseItem appends the item byte BEFORE aligning its next
// pointer. In particular an item after a string need not itself start aligned.
func jsonpathDatumSize(ctx context.Context, item *jsonpathNode, at int) (int, error) {
	if item == nil {
		return at, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	at = datumAlign(at+1, 4) + 4
	var err error
	switch item.kind {
	case "string", "variable", "key":
		at += 4 + len(item.text) + 1
	case "number":
		w := nativeDatumWriter{ctx: ctx}
		if _, e := w.reserve(4); e != nil {
			return 0, e
		}
		if e := w.numeric(item.number); e != nil {
			return 0, e
		}
		at += w.at
	case "true", "false":
		at++
	case "+", "-", "*", "/", "%", "==", "!=", "<", ">", "<=", ">=", "&&", "||", "starts with":
		at += 8
		at, err = jsonpathDatumSize(ctx, item.left, at)
		if err == nil {
			at, err = jsonpathDatumSize(ctx, item.right, at)
		}
	case "filter", "exists", "!", "is unknown", "unary+", "unary-":
		at, err = jsonpathDatumSize(ctx, item.left, at+4)
	case "like_regex":
		at, err = jsonpathDatumSize(ctx, item.left, at+12+len(item.text)+1)
	case "index":
		at += 4 + 8*len(item.args)
		for _, arg := range item.args {
			at, err = jsonpathDatumSize(ctx, arg.from, at)
			if err == nil {
				at, err = jsonpathDatumSize(ctx, arg.to, at)
			}
			if err != nil {
				return 0, err
			}
		}
	case "recursive":
		at += 8
	case "method":
		switch item.text {
		case "decimal":
			at, err = jsonpathDatumSize(ctx, item.left, at+8)
			if err == nil {
				at, err = jsonpathDatumSize(ctx, item.right, at)
			}
		case "datetime", "time", "time_tz", "timestamp", "timestamp_tz":
			at, err = jsonpathDatumSize(ctx, item.left, at+4)
		case "type", "size", "abs", "floor", "ceiling", "double", "keyvalue", "bigint", "boolean", "date", "integer", "number", "string":
		default:
			return 0, nativeLayoutError()
		}
	case "$", "@", "last", "null", "anykey", "anyarray":
	default:
		return 0, nativeLayoutError()
	}
	if err != nil {
		return 0, err
	}
	return jsonpathDatumSize(ctx, item.next, at)
}
