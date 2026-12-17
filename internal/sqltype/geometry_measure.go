package sqltype

import (
	"context"
	"fmt"
	"math"
)

// GeometryMeasure names the selected unary and binary measurements and path helpers.
// Radius retains its existing CirclePlan owner.
type GeometryMeasure uint8

const (
	AreaBox GeometryMeasure = iota
	AreaPath
	AreaCircle
	CenterBox
	centerCircle
	diameterCircle
	WidthBox
	heightBox
	diagonalBox
	SlopePoints
	isClosedPath
	isOpenPath
	closePath
	openPath
	lengthLseg
	lengthPath
	nPointsPath
	NPointsPolygon
)

var geometryMeasures = [...]struct {
	name    string
	formals [2]ID
	result  ID
	arity   int
}{
	{"area", [2]ID{Box}, Float8, 1},
	{"area", [2]ID{Path}, Float8, 1},
	{"area", [2]ID{Circle}, Float8, 1},
	{"center", [2]ID{Box}, Point, 1},
	{"center", [2]ID{Circle}, Point, 1},
	{"diameter", [2]ID{Circle}, Float8, 1},
	{"width", [2]ID{Box}, Float8, 1},
	{"height", [2]ID{Box}, Float8, 1},
	{"diagonal", [2]ID{Box}, Lseg, 1},
	{"slope", [2]ID{Point, Point}, Float8, 2},
	{"isclosed", [2]ID{Path}, Bool, 1},
	{"isopen", [2]ID{Path}, Bool, 1},
	{"pclose", [2]ID{Path}, Path, 1},
	{"popen", [2]ID{Path}, Path, 1},
	{"length", [2]ID{Lseg}, Float8, 1},
	{"length", [2]ID{Path}, Float8, 1},
	{"npoints", [2]ID{Path}, Int4, 1},
	{"npoints", [2]ID{Polygon}, Int4, 1},
}

func (op GeometryMeasure) Name() string {
	if int(op) >= len(geometryMeasures) {
		return ""
	}
	return geometryMeasures[op].name
}
func (op GeometryMeasure) Arity() int {
	if op.Name() == "" {
		return 0
	}
	return geometryMeasures[op].arity
}
func (op GeometryMeasure) Formal(i int) ID { return geometryMeasures[op].formals[i] }
func (op GeometryMeasure) ResultID() ID    { return geometryMeasures[op].result }

type GeometryMeasurePlan struct {
	operation GeometryMeasure
	inputs    [2]*Descriptor
	result    *Descriptor
}

func BindGeometryMeasure(op GeometryMeasure, result Usage, inputs [2]Usage) (GeometryMeasurePlan, error) {
	if op.Name() == "" || result.Type == nil || result.Type.id != op.ResultID() || result != result.Type.Usage() {
		return GeometryMeasurePlan{}, fmt.Errorf("invalid geometry measurement result")
	}
	owner := geometryConversionOwner(result.Type)
	if input := inputs[0].Type; input != nil {
		var scalar *Descriptor
		switch result.Type.id {
		case Bool:
			if input.id == Path && input.geometryPeers().point != nil {
				scalar = input.geometryPeers().point.geometryPeers().pointBoolean
			}
		case Int4:
			if input.id == Path {
				scalar = input.geometryPeers().pathInt
			} else if input.id == Polygon {
				scalar = input.geometryPeers().polygonInt
			}
		}
		if scalar != nil && result.Type == scalar {
			owner = geometryConversionOwner(input)
		}
	}
	if owner == nil || op.Arity() == 1 && inputs[1] != (Usage{}) {
		return GeometryMeasurePlan{}, fmt.Errorf("invalid geometry measurement authority or arity")
	}
	p := GeometryMeasurePlan{operation: op, result: result.Type}
	for i := range op.Arity() {
		u := inputs[i]
		if u.Type == nil || u.Type.id != op.Formal(i) || u != u.Type.Usage() || geometryConversionOwner(u.Type) != owner {
			return GeometryMeasurePlan{}, fmt.Errorf("invalid geometry measurement operand")
		}
		p.inputs[i] = u.Type
	}
	return p, nil
}

func (p GeometryMeasurePlan) Operation() GeometryMeasure { return p.operation }
func (p GeometryMeasurePlan) Evaluate(ctx context.Context, values [2]Value) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if p.result == nil || p.operation.Name() == "" {
		return Value{}, fmt.Errorf("invalid geometry measurement plan")
	}
	for i := range p.operation.Arity() {
		if p.inputs[i] == nil || values[i].typ != p.inputs[i] {
			return Value{}, fmt.Errorf("invalid geometry measurement value")
		}
	}
	for i := range p.operation.Arity() {
		if values[i].null {
			return Null(p.result), nil
		}
	}
	a := values[0]
	var n float64
	var err error
	switch p.operation {
	case isClosedPath, isOpenPath, closePath, openPath, lengthPath, nPointsPath:
		if a.pathPayload() == nil || len(a.pathPayload().points) == 0 {
			return Value{}, fmt.Errorf("missing PATH payload")
		}
		switch p.operation {
		case isClosedPath, isOpenPath:
			closed := a.pathPayload().closed
			if p.operation == isOpenPath {
				closed = !closed
			}
			return Value{typ: p.result, boolean: closed}, nil
		case nPointsPath:
			return Value{typ: p.result, integer: int64(len(a.pathPayload().points))}, nil
		case closePath, openPath:
			closed := p.operation == closePath
			if a.pathPayload().closed == closed {
				return a, nil
			}
			// Published coordinates are immutable; only the closure header changes.
			return Value{typ: p.result, payload: &pathPayload{closed: closed, points: a.pathPayload().points}}, nil
		case lengthPath:
			points := a.pathPayload().points
			if a.pathPayload().closed {
				last, first := points[len(points)-1], points[0]
				n, err = geometryDistance(last[0], last[1], first[0], first[1])
				if err != nil {
					return Value{}, err
				}
			}
			for i := range len(points) - 1 {
				if err := ctx.Err(); err != nil {
					return Value{}, err
				}
				a, b := points[i], points[i+1]
				distance, e := geometryDistance(a[0], a[1], b[0], b[1])
				if e != nil {
					return Value{}, e
				}
				n, err = checkedFloatingBinary(ArithmeticAdd, Float8, n, distance)
				if err != nil {
					return Value{}, err
				}
			}
		}
	case NPointsPolygon:
		if a.polygonPayload() == nil || len(a.polygonPayload().points) == 0 {
			return Value{}, fmt.Errorf("missing POLYGON payload")
		}
		return Value{typ: p.result, integer: int64(len(a.polygonPayload().points))}, nil
	case lengthLseg:
		if a.geometryPayload() == nil {
			return Value{}, fmt.Errorf("missing LSEG payload")
		}
		c := a.geometryPayload().coordinates
		n, err = geometryDistance(c[0], c[1], c[2], c[3])
	case WidthBox, heightBox, diagonalBox:
		if a.geometryPayload() == nil {
			return Value{}, fmt.Errorf("missing BOX payload")
		}
		if p.operation == diagonalBox {
			return Value{typ: p.result, payload: a.geometryPayload()}, nil
		}
		axis := 0
		if p.operation == heightBox {
			axis = 1
		}
		n, err = checkedFloatingBinary(ArithmeticSubtract, Float8, a.geometryPayload().coordinates[axis], a.geometryPayload().coordinates[axis+2])
	case SlopePoints:
		x1, y1 := pointCoordinates(a)
		x2, y2 := pointCoordinates(values[1])
		if boxFuzzyEqual(x1, x2) {
			n = math.Inf(1)
		} else if boxFuzzyEqual(y1, y2) {
			n = 0
		} else {
			dy, e := checkedFloatingBinary(ArithmeticSubtract, Float8, y1, y2)
			if e != nil {
				return Value{}, e
			}
			dx, e := checkedFloatingBinary(ArithmeticSubtract, Float8, x1, x2)
			if e != nil {
				return Value{}, e
			}
			n, err = checkedFloatingBinary(ArithmeticDivide, Float8, dy, dx)
		}
	case AreaBox:
		n, err = boxArea(a)
	case AreaCircle:
		n, err = circleArea(a.circlePayload().radius)
	case diameterCircle:
		n, err = checkedFloatingBinary(ArithmeticMultiply, Float8, a.circlePayload().radius, 2)
	case centerCircle:
		return pointValue(p.result, a.circlePayload().x, a.circlePayload().y), nil
	case CenterBox:
		if a.geometryPayload() == nil {
			return Value{}, fmt.Errorf("missing BOX payload")
		}
		center, err := geometryMidpoint(a.geometryPayload().coordinates)
		if err != nil {
			return Value{}, err
		}
		return pointValue(p.result, center[0], center[1]), nil
	case AreaPath:
		if a.pathPayload() == nil || len(a.pathPayload().points) == 0 {
			return Value{}, fmt.Errorf("missing PATH payload")
		}
		if !a.pathPayload().closed {
			return Null(p.result), nil
		}
		// Preserve path_area's sequential checked operations. Regrouping cross
		// products can hide an intermediate overflow or underflow.
		for i, point := range a.pathPayload().points {
			if err := ctx.Err(); err != nil {
				return Value{}, err
			}
			j := i + 1
			if j == len(a.pathPayload().points) {
				j = 0
			}
			next := a.pathPayload().points[j]
			product, err := checkedFloatingBinary(ArithmeticMultiply, Float8, point[0], next[1])
			if err != nil {
				return Value{}, err
			}
			n, err = checkedFloatingBinary(ArithmeticAdd, Float8, n, product)
			if err != nil {
				return Value{}, err
			}
			product, err = checkedFloatingBinary(ArithmeticMultiply, Float8, point[1], next[0])
			if err != nil {
				return Value{}, err
			}
			n, err = checkedFloatingBinary(ArithmeticSubtract, Float8, n, product)
			if err != nil {
				return Value{}, err
			}
		}
		n, err = checkedFloatingBinary(ArithmeticDivide, Float8, math.Abs(n), 2)
	}
	if err != nil {
		return Value{}, err
	}
	return Value{typ: p.result, floating: n}, nil
}

// BOX center and point(BOX/LSEG) share the released checked sum-then-half order.
func geometryMidpoint(c [4]float64) ([2]float64, error) {
	var center [2]float64
	for i := range 2 {
		n, err := checkedFloatingBinary(ArithmeticAdd, Float8, c[i], c[i+2])
		if err != nil {
			return [2]float64{}, err
		}
		center[i], err = checkedFloatingBinary(ArithmeticDivide, Float8, n, 2)
		if err != nil {
			return [2]float64{}, err
		}
	}
	return center, nil
}
