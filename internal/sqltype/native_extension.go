package sqltype

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"stuntgres/internal/sqlstate"
)

func nativeInstalled(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	if c := d.installedCodec(); c != nil && c.native != nil {
		return c.native(ctx, d, view, state)
	}
	return Value{}, fmt.Errorf("stuntgres: missing native datum reader for %s", d.Name())
}

func nativeCitext(_ context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	v := Value{typ: d}
	if !view.complete() {
		return Value{}, nativeLayoutError()
	}
	v.text = view.payload
	return v, nil
}
func nativeISN(_ context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	if len(p) != 8 {
		return Value{}, nativeLayoutError()
	}
	n := native64(p)
	if n > 19999999999999 {
		return Value{}, sqlstate.New("22003", fmt.Sprintf("value \"%d\" is out of range for EAN13/UPC/ISxN type", n>>1))
	}
	v.integer = int64(n)
	return v, nil
}
func nativeCube(ctx context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	if len(p) < 4 {
		return Value{}, nativeLayoutError()
	}
	header := native32(p)
	n := int(header & 0x7fffffff)
	count := n
	if header&0x80000000 == 0 {
		count *= 2
	}
	if count > (len(p)-4)/8 {
		return Value{}, nativeLayoutError()
	}
	coords := make([]float64, count)
	for i := range coords {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		coords[i] = math.Float64frombits(native64(p[4+i*8:]))
	}
	v.payload = &cubePayload{dimension: n, point: header&0x80000000 != 0, coordinates: coords}
	return v, nil
}
func nativeHstore(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error) {
	v := Value{typ: d}
	h, err := nativeHstorePayload(ctx, view, state)
	if err != nil {
		return Value{}, err
	}
	v.payload = h
	return v, nil
}
func nativeSeg(_ context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	if len(p) != 12 {
		return Value{}, nativeLayoutError()
	}
	v.payload = SegDatum{LowerBits: native32(p), UpperBits: native32(p[4:]), LowerDigits: p[8], UpperDigits: p[9], LowerMarker: p[10], UpperMarker: p[11]}
	return v, nil
}
func nativeLtree(ctx context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	if len(p) < 4 {
		return Value{}, nativeLayoutError()
	}
	n := int(native16(p))
	at := 4
	var out strings.Builder
	for i := range n {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		if at > len(p)-2 {
			return Value{}, nativeLayoutError()
		}
		size := int(native16(p[at:]))
		if size > len(p)-at-2 {
			return Value{}, nativeLayoutError()
		}
		if i > 0 {
			out.WriteByte('.')
		}
		out.WriteString(p[at+2 : at+2+size])
		at += (2 + size + 7) & -8
	}
	v.payload = &ltreePayload{text: out.String()}
	return v, nil
}
func nativeLquery(ctx context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	text, err := nativeLqueryText(ctx, p)
	if err != nil {
		return Value{}, err
	}
	v.payload = &lqueryPayload{text: text}
	return v, nil
}
func nativeLtxtquery(ctx context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	text, err := nativeLtxtqueryText(ctx, p)
	if err != nil {
		return Value{}, err
	}
	v.payload = &ltxtqueryPayload{text: text}
	return v, nil
}
func nativeQueryInt(ctx context.Context, d *Descriptor, view nativeDatumView, _ nativeDatumState) (Value, error) {
	p := view.allocation
	v := Value{typ: d}
	if len(p) < 4 {
		return Value{}, nativeLayoutError()
	}
	n := int(int32(native32(p)))
	if n == 0 {
		return Value{}, sqlstate.New("22023", "empty query")
	}
	if n < 0 || n > (len(p)-4)/8 {
		return Value{}, nativeLayoutError()
	}
	nodes := make([]queryIntNode, n)
	stack := make([]int, 0, n)
	for i := range n {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		at := 4 + i*8
		kind := native16(p[at:])
		node := queryIntNode{op: 'v', value: int32(native32(p[at+4:]))}
		if kind == 3 {
			node.op = byte(node.value)
			if len(stack) < 1 {
				return Value{}, nativeLayoutError()
			}
			node.right = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if node.op != '!' {
				if (node.op != '&' && node.op != '|') || len(stack) < 1 {
					return Value{}, nativeLayoutError()
				}
				node.left = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		} else if kind != 2 {
			return Value{}, nativeLayoutError()
		}
		nodes[i] = node
		stack = append(stack, i)
	}
	if len(stack) != 1 {
		return Value{}, nativeLayoutError()
	}
	v.payload = &queryIntPayload{nodes: nodes, root: stack[0]}
	return v, nil
}
func nativeHstorePayload(ctx context.Context, view nativeDatumView, state nativeDatumState) (*hstorePayload, error) {
	p := view.allocation
	if len(p) < 4 {
		return nil, nativeLayoutError()
	}
	// Upgrade copies ordinary unflagged datums before compatibility inspection;
	// unlike the NEWVERSION fast path that copy cannot inherit page tail bytes.
	if native32(p)&0x80000000 == 0 {
		if !view.complete() {
			return nil, nativeLayoutError()
		}
		p = view.payload
	}
	if len(p) < 4 {
		return nil, nativeLayoutError()
	}
	size := native32(p)
	n := int(size & 0x0fffffff)
	if n > (len(p)-4)/8 {
		return nil, nativeLayoutError()
	}
	data := p[4+n*8:]
	modern := size&0x80000000 != 0 || n == 0 || len(p)+4 < 32768 && native32(p[4:])&0x80000000 != 0
	// Unflagged historical formats are selected with the released structural
	// checks. Ambiguous old/new payloads select old; no logical reordering occurs.
	if !modern {
		previous, lastKey := 0, -1
		newOK := native32(p[4:])&0x80000000 != 0
		for i := range n {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			key := native32(p[4+i*8:])
			value := native32(p[8+i*8:])
			end := int(key & 0x3fffffff)
			vend := int(value & 0x3fffffff)
			start := previous
			if key&0x80000000 != 0 {
				start = 0
			}
			if i > 0 && (key&0xc0000000 != 0 || value&0x80000000 != 0) || end < start || end-start < lastKey || vend < end || vend > len(data) {
				newOK = false
				break
			}
			lastKey = end - start
			previous = vend
		}
		previous, lastKey = 0, -1
		oldOK := size <= 0x0fffffff
		for i := range n {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			at := 4 + i*8
			k, l := int(native16(p[at:])), int(native16(p[at+2:]))
			word := native32(p[at+4:])
			start := int(word >> 1)
			if start != previous || k < lastKey || start > len(data) || k > len(data)-start {
				oldOK = false
				break
			}
			lastKey = k
			previous = start + k
			if word&1 == 0 {
				if l > len(data)-previous {
					oldOK = false
					break
				}
				previous += l
			}
		}
		if !oldOK && !newOK {
			return nil, sqlstate.New("XX000", "invalid hstore value found")
		}
		if oldOK && newOK && state.runtime != nil {
			state.runtime.PageinspectNotice(sqlstate.Error{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "01000", Message: "ambiguous hstore value resolved as hstore-old"})
		}
		modern = !oldOK
	}
	pairs := make([]hstorePair, n)
	previous := 0
	for i := range pairs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		at := 4 + i*8
		if modern {
			key, value := native32(p[at:]), native32(p[at+4:])
			start := previous
			if key&0x80000000 != 0 {
				start = 0
			}
			end, vend := int(key&0x3fffffff), int(value&0x3fffffff)
			if start > end || end > vend || vend > len(data) {
				return nil, nativeLayoutError()
			}
			pairs[i] = hstorePair{key: data[start:end], value: data[end:vend], null: value&0x40000000 != 0}
			previous = vend
		} else {
			k, l := int(native16(p[at:])), int(native16(p[at+2:]))
			word := native32(p[at+4:])
			start := int(word >> 1)
			if start > len(data) || k > len(data)-start {
				return nil, nativeLayoutError()
			}
			end := start + k
			null := word&1 != 0
			if null {
				l = 0
			}
			if l > len(data)-end {
				return nil, nativeLayoutError()
			}
			pairs[i] = hstorePair{key: data[start:end], value: data[end : end+l], null: null}
		}
	}
	return &hstorePayload{pairs: pairs}, nil
}
func nativeTreeModifiers(out *strings.Builder, flags byte) {
	for _, v := range []struct {
		bit  byte
		char byte
	}{{4, '%'}, {2, '@'}, {1, '*'}} {
		if flags&v.bit != 0 {
			out.WriteByte(v.char)
		}
	}
}
func nativeLqueryText(ctx context.Context, p string) (string, error) {
	if len(p) < 12 {
		return "", nativeLayoutError()
	}
	n := int(native16(p))
	at := 12
	var out strings.Builder
	for i := range n {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if at > len(p)-16 {
			return "", nativeLayoutError()
		}
		size := int(native16(p[at:]))
		flag := native16(p[at+2:])
		vars := int(native16(p[at+4:]))
		low, high := native16(p[at+6:]), native16(p[at+8:])
		if size < 16 || size > len(p)-at {
			return "", nativeLayoutError()
		}
		if i > 0 {
			out.WriteByte('.')
		}
		if flag&0x10 != 0 {
			out.WriteByte('!')
		}
		pos := at + 16
		if vars == 0 {
			out.WriteByte('*')
		}
		for j := range vars {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if pos > at+size-7 {
				return "", nativeLayoutError()
			}
			length := int(native16(p[pos+4:]))
			if length > at+size-pos-7 {
				return "", nativeLayoutError()
			}
			if j > 0 {
				out.WriteByte('|')
			}
			out.WriteString(p[pos+7 : pos+7+length])
			nativeTreeModifiers(&out, p[pos+6])
			pos += 8 + ((length + 7) & -8)
		}
		if flag&0x20 != 0 || vars == 0 {
			switch {
			case low == high:
				out.WriteString("{" + strconv.Itoa(int(low)) + "}")
			case low == 0 && high == 65535:
				if vars != 0 {
					out.WriteString("{,}")
				}
			case low == 0:
				out.WriteString("{," + strconv.Itoa(int(high)) + "}")
			case high == 65535:
				out.WriteString("{" + strconv.Itoa(int(low)) + ",}")
			default:
				out.WriteString("{" + strconv.Itoa(int(low)) + "," + strconv.Itoa(int(high)) + "}")
			}
		}
		at += (size + 7) & -8
	}
	return out.String(), nil
}
func nativeLtxtqueryText(ctx context.Context, p string) (string, error) {
	if len(p) < 4 {
		return "", nativeLayoutError()
	}
	count := int(int32(native32(p)))
	if count == 0 {
		return "", &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601", Message: "syntax error", Detail: "Empty query."}
	}
	if count < 0 || count > (len(p)-4)/12 {
		return "", nativeLayoutError()
	}
	data := p[4+count*12:]
	at := 0
	var render func() (string, byte, error)
	render = func() (string, byte, error) {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		if at >= count {
			return "", 0, nativeLayoutError()
		}
		pos := 4 + at*12
		at++
		kind := native16(p[pos:])
		if kind == 2 {
			offset := int(native16(p[pos+10:]))
			if offset >= len(data) {
				return "", 0, nativeLayoutError()
			}
			end := strings.IndexByte(data[offset:], 0)
			if end < 0 {
				return "", 0, nativeLayoutError()
			}
			var out strings.Builder
			out.WriteString(data[offset : offset+end])
			nativeTreeModifiers(&out, p[pos+8])
			return out.String(), 'v', nil
		}
		if kind != 3 {
			return "", 0, nativeLayoutError()
		}
		op := byte(native32(p[pos+4:]))
		right, rop, err := render()
		if err != nil {
			return "", 0, err
		}
		if op == '!' {
			if rop != 'v' {
				right = "( " + right + " )"
			}
			return "!" + right, op, nil
		}
		if op != '&' && op != '|' {
			return "", 0, nativeLayoutError()
		}
		left, lop, err := render()
		if err != nil {
			return "", 0, err
		}
		if lop == '|' {
			left = "( " + left + " )"
		}
		if rop == '|' {
			right = "( " + right + " )"
		}
		return left + " " + string(op) + " " + right, op, nil
	}
	text, _, err := render()
	if err == nil && at != count {
		err = nativeLayoutError()
	}
	return text, err
}
