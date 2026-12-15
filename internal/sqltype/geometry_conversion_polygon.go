package sqltype

import (
	"context"
	"fmt"
	"math"

	"stuntgres/internal/sqlstate"
)

func (p GeometryConversionPlan) polygonConversion(ctx context.Context, values [2]Value) (Value, error) {
	a := values[0]
	switch p.operation {
	case polygonBox:
		if a.geometryPayload() == nil {
			return Value{}, fmt.Errorf("missing BOX payload")
		}
		c := a.geometryPayload().coordinates
		return Value{typ: p.result, payload: &polygonPayload{points: []polygonPoint{
			{c[2], c[3]}, {c[2], c[1]}, {c[0], c[1]}, {c[0], c[3]},
		}}}, nil
	case PolygonPath:
		if a.pathPayload() == nil || len(a.pathPayload().points) == 0 {
			return Value{}, fmt.Errorf("missing PATH payload")
		}
		if !a.pathPayload().closed {
			return Value{}, sqlstate.New("22023", "open path cannot be converted to polygon")
		}
		points := make([]polygonPoint, len(a.pathPayload().points))
		for i, point := range a.pathPayload().points {
			if err := ctx.Err(); err != nil {
				return Value{}, err
			}
			points[i] = polygonPoint{point[0], point[1]}
		}
		return Value{typ: p.result, payload: &polygonPayload{points: points}}, nil
	}
	n := int64(12)
	if p.operation == polygonCirclePoints {
		n, a = a.integer, values[1]
	}
	v, err := circleConversionPolygon(ctx, p.result, a.circlePayload(), n)
	// Only the released unary SQL wrapper adds this function context. Operand
	// evaluation/input errors have already returned before entering this kernel.
	if p.operation == polygonCircle {
		if diagnostic, ok := err.(*sqlstate.Error); ok {
			copy := *diagnostic
			copy.Context = "SQL function \"polygon\" statement 1"
			err = &copy
		}
	}
	return v, err
}

func circleConversionPolygon(ctx context.Context, result *Descriptor, circle circleDatum, n int64) (Value, error) {
	if math.Abs(circle.radius) <= 1e-6 {
		return Value{}, sqlstate.New("0A000", "cannot convert circle with radius zero to polygon")
	}
	if n < 2 {
		return Value{}, sqlstate.New("22023", "must request at least 2 points")
	}
	// REL_18_6 uses signed-int byte counts: Point16, POLYGON header40.
	// This is its representability guard, not an additional allocation quota.
	if n > (math.MaxInt32-40)/16 {
		return Value{}, sqlstate.New("54000", "too many points requested")
	}
	step, err := checkedFloatingBinary(ArithmeticDivide, Float8, 2*math.Pi, float64(n))
	if err != nil {
		return Value{}, err
	}
	points := make([]polygonPoint, int(n))
	for i := range points {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		angle, err := checkedFloatingBinary(ArithmeticMultiply, Float8, step, float64(i))
		if err != nil {
			return Value{}, err
		}
		dx, err := checkedFloatingBinary(ArithmeticMultiply, Float8, circle.radius, math.Cos(angle))
		if err != nil {
			return Value{}, err
		}
		x, err := checkedFloatingBinary(ArithmeticSubtract, Float8, circle.x, dx)
		if err != nil {
			return Value{}, err
		}
		dy, err := checkedFloatingBinary(ArithmeticMultiply, Float8, circle.radius, math.Sin(angle))
		if err != nil {
			return Value{}, err
		}
		y, err := checkedFloatingBinary(ArithmeticAdd, Float8, circle.y, dy)
		if err != nil {
			return Value{}, err
		}
		points[i] = polygonPoint{x, y}
	}
	return Value{typ: result, payload: &polygonPayload{points: points}}, nil
}
