package sqltype

import (
	"context"
	"math"

	"stuntgres/internal/fts"
)

func nativeStructured(ctx context.Context, d *Descriptor, p string) (Value, error) {
	v := Value{typ: d}
	var err error
	switch d.ID() {
	case JSONB:
		var root jsonbNode
		root, err = nativeJSONB(ctx, p)
		if err == nil {
			v.payload = &jsonbPayload{root: root}
			v.text, err = jsonbOutput(ctx, &v.jsonbPayload().root)
		}
	case JSONPath:
		return nativeJSONPath(ctx, d, p)
	case TSVector:
		v.payload, err = fts.ReadNativeVector(ctx, p)
	case TSQuery:
		v.payload, err = fts.ReadNativeQuery(ctx, p)
	case PgSnapshot:
		if len(p) < 20 {
			return Value{}, nativeLayoutError()
		}
		count := int(native32(p))
		if count > (len(p)-20)/8 {
			return Value{}, nativeLayoutError()
		}
		members := make([]uint64, count)
		for i := range members {
			if err := ctx.Err(); err != nil {
				return Value{}, err
			}
			members[i] = native64(p[20+i*8:])
		}
		v.payload = &Snapshot{xmin: native64(p[4:]), xmax: native64(p[12:]), members: members}
	case Circle:
		if len(p) != 24 {
			return Value{}, nativeLayoutError()
		}
		v.payload = circleDatum{x: math.Float64frombits(native64(p)), y: math.Float64frombits(native64(p[8:])), radius: math.Float64frombits(native64(p[16:]))}
	case Path:
		if len(p) < 12 {
			return Value{}, nativeLayoutError()
		}
		n := int(int32(native32(p)))
		if n < 0 || n > (len(p)-12)/16 {
			return Value{}, nativeLayoutError()
		}
		points := make([][2]float64, n)
		for i := range points {
			if err := ctx.Err(); err != nil {
				return Value{}, err
			}
			points[i] = [2]float64{math.Float64frombits(native64(p[12+i*16:])), math.Float64frombits(native64(p[20+i*16:]))}
		}
		v.payload = &pathPayload{closed: native32(p[4:]) != 0, points: points}
	case Polygon:
		if len(p) < 36 {
			return Value{}, nativeLayoutError()
		}
		n := int(int32(native32(p)))
		if n < 0 || n > (len(p)-36)/16 {
			return Value{}, nativeLayoutError()
		}
		points := make([]polygonPoint, n)
		for i := range points {
			if err := ctx.Err(); err != nil {
				return Value{}, err
			}
			points[i] = polygonPoint{x: math.Float64frombits(native64(p[36+i*16:])), y: math.Float64frombits(native64(p[44+i*16:]))}
		}
		v.payload = &polygonPayload{points: points}
	default:
		return Value{}, nativeLayoutError()
	}
	return v, err
}
