package sqltype

import (
	"fmt"
	"math"
)

func (w *releaseDatumWriter) geometryDatum(v Value) error {
	word := func(f float64) error { return w.word(8, releaseFloat8Bits(f)) }
	switch v.typ.BaseType().id {
	case Point:
		if err := word(v.floating); err != nil {
			return err
		}
		return word(math.Float64frombits(uint64(v.integer)))
	case Line, Lseg, Box:
		if v.geometry == nil {
			return fmt.Errorf("invalid PostgreSQL geometry Const")
		}
		n := 4
		if v.typ.BaseType().id == Line {
			n = 3
		}
		for _, f := range v.geometry.coordinates[:n] {
			if err := word(f); err != nil {
				return err
			}
		}
	case Circle:
		if err := word(v.circle.x); err != nil {
			return err
		}
		if err := word(v.circle.y); err != nil {
			return err
		}
		return word(v.circle.radius)
	case Path:
		if v.path == nil {
			return fmt.Errorf("invalid PostgreSQL path Const")
		}
		if err := w.word(4, uint64(len(v.path.points))); err != nil {
			return err
		}
		closed := uint64(0)
		if v.path.closed {
			closed = 1
		}
		if err := w.word(4, closed); err != nil {
			return err
		}
		if err := w.word(4, 0); err != nil {
			return err
		}
		for _, point := range v.path.points {
			if err := word(point[0]); err != nil {
				return err
			}
			if err := word(point[1]); err != nil {
				return err
			}
		}
	case Polygon:
		if !v.validPolygon() {
			return fmt.Errorf("invalid PostgreSQL polygon Const")
		}
		points := v.polygon.points
		if err := w.word(4, uint64(len(points))); err != nil {
			return err
		}
		low, high := points[0], points[0]
		for _, point := range points[1:] {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			// The released box keeps the first of equal coordinates and orders
			// NaN above every number.
			keep := func(bound *float64, coordinate float64, sign int) {
				if compareFloats(coordinate, *bound) == sign {
					*bound = coordinate
				}
			}
			keep(&low.x, point.x, -1)
			keep(&low.y, point.y, -1)
			keep(&high.x, point.x, 1)
			keep(&high.y, point.y, 1)
		}
		for _, f := range [...]float64{high.x, high.y, low.x, low.y} {
			if err := word(f); err != nil {
				return err
			}
		}
		for _, point := range points {
			if err := word(point.x); err != nil {
				return err
			}
			if err := word(point.y); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("invalid PostgreSQL geometry Const type")
	}
	return nil
}
