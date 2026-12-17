package sqltype

import (
	"fmt"
	"math"
	"strings"

	"stuntgres/internal/sqlstate"
)

// BOX and LSEG payloads are immutable ordered pairs. BOX input alone normalizes
// corners. POINT is inline: x is floating and y's unmodified binary64 bits
// occupy integer, avoiding allocation on fetch.
type geometryPayload struct{ coordinates [4]float64 }

func pointValue(d *Descriptor, x, y float64) Value {
	return Value{typ: d, floating: x, integer: int64(math.Float64bits(y))}
}

func pointCoordinates(v Value) (float64, float64) {
	return v.floating, math.Float64frombits(uint64(v.integer))
}

func (d *Descriptor) SubscriptElement() *Descriptor {
	if d.id == Box || d.id == Lseg {
		return d.geometryPeers().point
	}
	if d.id == Point {
		return d.geometryPeers().pointFloat
	}
	return d.element
}

func (v Value) sameGeometry(other Value) bool {
	if v.geometryPayload() == nil || other.geometryPayload() == nil {
		return v.geometryPayload() == other.geometryPayload()
	}
	for i, n := range v.geometryPayload().coordinates {
		if math.Float64bits(n) != math.Float64bits(other.geometryPayload().coordinates[i]) {
			return false
		}
	}
	return true
}

func (d *Descriptor) geometryInput(text string, env InputEnvironment) (Value, error) {
	s := cubeScanner{text: text}
	invalid := func() error {
		return sqlstate.New("22P02", fmt.Sprintf("invalid input syntax for type %s: \"%s\"", d.name, text))
	}
	var coordinates [4]float64
	number := func() (float64, error) {
		token := s.token()
		f := Descriptor{id: Float8}
		v, err := f.floatInput(token)
		if err != nil {
			if e, ok := err.(*sqlstate.Error); ok && e.Code == "22P02" {
				return 0, invalid()
			}
			return 0, err
		}
		s.whitespace()
		return v.floating, nil
	}
	pair := func(offset int) error {
		paren := s.take('(')
		var err error
		coordinates[offset], err = number()
		if err != nil {
			return err
		}
		if !s.take(',') {
			return invalid()
		}
		coordinates[offset+1], err = number()
		if err != nil {
			return err
		}
		if paren && !s.take(')') {
			return invalid()
		}
		s.whitespace()
		return nil
	}
	outer := false
	open := false
	if d.id == Box || d.id == Line {
		s.whitespace()
		if d.id == Line && s.take('[') {
			outer, open = true, true
		} else if s.pos < len(text) && text[s.pos] == '(' {
			next := s.pos + 1
			for next < len(text) && space(text[next]) {
				next++
			}
			if next < len(text) && text[next] == '(' || strings.LastIndexByte(text, '(') == s.pos {
				outer, s.pos = true, next
			}
		}
	}
	if err := pair(0); err != nil {
		return Value{}, err
	}
	if d.id == Box || d.id == Line {
		s.take(',')
		if err := pair(2); err != nil {
			return Value{}, err
		}
		s.take(',')
		// Released path_decode accepts ')' at any outer depth, including
		// an open '[' path; ']' is admitted only for that open path.
		if outer && !s.take(')') && !(open && s.take(']')) {
			return Value{}, invalid()
		}
	}
	s.whitespace()
	if s.pos != len(text) {
		return Value{}, invalid()
	}
	if d.id == Line {
		return d.lineFromPoints(coordinates)
	}
	if d.id == Box && !env.RawBoxReplay && !env.ExactSnapshot {
		for i := range 2 {
			if compareFloats(coordinates[i], coordinates[i+2]) < 0 {
				coordinates[i], coordinates[i+2] = coordinates[i+2], coordinates[i]
			}
		}
	}
	return Value{typ: d, payload: &geometryPayload{coordinates: coordinates}}, nil
}

func (d *Descriptor) geometryOutput(v Value, env OutputEnvironment) (string, error) {
	return d.formatGeometry(v, env, false)
}

// formatGeometry's exact mode applies only to POINT and LSEG, whose text input
// retains signed NaNs; BOX and LINE input accepts only unsigned NaN.
func (d *Descriptor) formatGeometry(v Value, env OutputEnvironment, exact bool) (string, error) {
	if d.id == Point {
		x, y := pointCoordinates(v)
		return "(" + geometryCoordinateOutput(x, env, exact) + "," + geometryCoordinateOutput(y, env, exact) + ")", nil
	}
	if v.geometryPayload() == nil {
		return "", fmt.Errorf("missing geometry payload")
	}
	c := v.geometryPayload().coordinates
	if d.id == Line {
		return "{" + floatOutputWithEnvironment(c[0], Float8, env) + "," + floatOutputWithEnvironment(c[1], Float8, env) + "," + floatOutputWithEnvironment(
			c[2],
			Float8,
			env,
		) + "}", nil
	}
	exact = exact && d.id == Lseg
	pair := func(i int) string {
		return "(" + geometryCoordinateOutput(c[i], env, exact) + "," + geometryCoordinateOutput(c[i+1], env, exact) + ")"
	}
	out := pair(0)
	out += "," + pair(2)
	if d.id == Lseg {
		out = "[" + out + "]"
	}
	return out, nil
}

func boxFuzzyEqual(a, b float64) bool { return a == b || math.Abs(a-b) <= 1e-6 }

func boxArea(v Value) (float64, error) {
	if v.geometryPayload() == nil {
		return 0, fmt.Errorf("missing BOX payload")
	}
	c := v.geometryPayload().coordinates
	width, height := c[0]-c[2], c[1]-c[3]
	if math.IsInf(width, 0) && !math.IsInf(c[0], 0) && !math.IsInf(c[2], 0) || math.IsInf(height, 0) && !math.IsInf(c[1], 0) && !math.IsInf(c[3], 0) {
		return 0, sqlstate.New("22003", "value out of range: overflow")
	}
	area := width * height
	if math.IsInf(area, 0) && !math.IsInf(width, 0) && !math.IsInf(height, 0) {
		return 0, sqlstate.New("22003", "value out of range: overflow")
	}
	if area == 0 && width != 0 && height != 0 {
		return 0, sqlstate.New("22003", "value out of range: underflow")
	}
	return area, nil
}

func boxPredicate(op ComparisonOperator, a, b Value) (bool, error) {
	x, err := boxArea(a)
	if err != nil {
		return false, err
	}
	y, err := boxArea(b)
	if err != nil {
		return false, err
	}
	switch op {
	case CompareEqual:
		return boxFuzzyEqual(x, y), nil
	case CompareLess:
		return x+1e-6 < y, nil
	case CompareLessEqual:
		return x <= y+1e-6, nil
	case CompareGreater:
		return x > y+1e-6, nil
	case CompareGreaterEqual:
		return x+1e-6 >= y, nil
	}
	return false, sqlstate.New("42883", "incompatible comparison operands")
}

func boxSame(a, b Value) (bool, error) {
	if a.geometryPayload() == nil || b.geometryPayload() == nil {
		return false, fmt.Errorf("missing BOX payload")
	}
	x, y := a.geometryPayload().coordinates, b.geometryPayload().coordinates
	return pointSame(x[0], x[1], y[0], y[1]) && pointSame(x[2], x[3], y[2], y[3]), nil
}

func geometryPairFetch(v Value, bounds []ArraySubscriptValue) (Value, error) {
	d := v.Type().BaseType()
	if v.null || len(bounds) != 1 || bounds[0].UpperNull || bounds[0].Upper < 0 || bounds[0].Upper > 1 {
		return Null(d.geometryPeers().point), nil
	}
	if v.geometryPayload() == nil {
		return Value{}, fmt.Errorf("missing geometry payload")
	}
	i := int(bounds[0].Upper) * 2
	return pointValue(d.geometryPeers().point, v.geometryPayload().coordinates[i], v.geometryPayload().coordinates[i+1]), nil
}

func geometryPairSet(v Value, bounds []ArraySubscriptValue, rhs Value, slice bool) (Value, error) {
	if v.null || rhs.null {
		v.typ = v.typ.BaseType()
		return v, nil
	}
	if slice {
		return Value{}, sqlstate.New("0A000", "updates on slices of fixed-length arrays not implemented")
	}
	if len(bounds) != 1 {
		return Value{}, sqlstate.New("2202E", "wrong number of array subscripts")
	}
	i := bounds[0].Upper
	if i < 0 || i > 1 {
		return Value{}, sqlstate.New("2202E", "array subscript out of range")
	}
	if v.geometryPayload() == nil || rhs.typ.BaseType().id != Point {
		return Value{}, fmt.Errorf("invalid geometry component assignment")
	}
	payload := *v.geometryPayload()
	payload.coordinates[i*2], payload.coordinates[i*2+1] = pointCoordinates(rhs)
	return Value{typ: v.typ.BaseType(), payload: &payload}, nil
}
