package xml

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// LegacyScalarKind selects one xml2 conversion, not a core XML operation.
type LegacyScalarKind uint8

const (
	LegacyString LegacyScalarKind = iota
	LegacyNumber
	LegacyBoolean
)

type LegacyScalar struct {
	Null    bool
	Text    string
	Number  float32
	Boolean bool
}

// LegacyXPathError carries the invocation's complete ordered diagnostic text.
// It is intentionally distinct from the core XPath error policy.
type LegacyXPathError struct{ Detail string }

func (e *LegacyXPathError) Error() string { return "XPath Syntax Error" }

// legacyXPath owns one legacy raw-document parse, tree and evaluation. A false
// success is only the released structured parse/evaluation NULL projection.
func legacyXPath(ctx context.Context, input, path string, wrapString bool, declaration *Declaration) (*xpathFrame, xpathValue, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, xpathValue{}, false, err
	}
	result, ok, err := parseLegacyDocument(ctx, input, "XPath")
	if err != nil {
		return nil, xpathValue{}, false, err
	}
	if !ok {
		return nil, xpathValue{}, false, nil
	}
	if declaration != nil {
		*declaration = result.Declaration
	}
	frame, events := result.Frame, result.Events
	if wrapString {
		p := work{ctx: ctx}
		path = p.joinMessage("string(", path, ")")
		if p.err != nil {
			return nil, xpathValue{}, false, p.err
		}
	}
	compiled, err := compileXPath(ctx, path)
	if err != nil {
		var xp *XPathError
		if !errors.As(err, &xp) || xp.Stage != "compile" {
			return nil, xpathValue{}, false, err
		}
		p := work{ctx: ctx}
		if !appendSize(len(events), len(events)) || !appendSize(len(events)*2, 1) {
			return nil, xpathValue{}, false, appendSizeError(len(events), len(events))
		}
		parts := make([]string, 0, len(events)*2+1)
		for _, event := range events {
			if err := ctx.Err(); err != nil {
				return nil, xpathValue{}, false, err
			}
			parts = append(parts, event.String(), "\n")
		}
		parts = append(parts, xp.Detail)
		detail := p.joinMessage(parts...)
		if p.err != nil {
			return nil, xpathValue{}, false, p.err
		}
		return nil, xpathValue{}, false, &LegacyXPathError{Detail: detail}
	}
	value := frame.eval(compiled)
	if frame.err != nil {
		var xp *XPathError
		if errors.As(frame.err, &xp) && xp.Stage == "evaluate" {
			return nil, xpathValue{}, false, ctx.Err()
		}
		return nil, xpathValue{}, false, frame.err
	}
	return frame, value, true, nil
}

// XPathScalar keeps its scalar conversion policy over the shared legacy frame.
func XPathScalar(ctx context.Context, input, path string, kind LegacyScalarKind) (LegacyScalar, error) {
	if kind > LegacyBoolean {
		if err := ctx.Err(); err != nil {
			return LegacyScalar{}, err
		}
		return LegacyScalar{}, fmt.Errorf("invalid legacy XPath scalar kind")
	}
	frame, value, success, err := legacyXPath(ctx, input, path, kind == LegacyString, nil)
	if err != nil {
		return LegacyScalar{}, err
	}
	if !success {
		return LegacyScalar{Null: kind != LegacyBoolean}, nil
	}
	var result LegacyScalar
	switch kind {
	case LegacyString:
		result.Text = frame.string(value)
	case LegacyNumber:
		number := frame.number(value)
		result.Null = math.IsNaN(number)
		if !result.Null {
			result.Number = float32(number)
		}
	case LegacyBoolean:
		result.Boolean = frame.boolean(value)
	}
	if frame.err != nil {
		return LegacyScalar{}, frame.err
	}
	if err := ctx.Err(); err != nil {
		return LegacyScalar{}, err
	}
	return result, nil
}

// ValidateText is the warning-bearing Text/current-mode bridge. Unlike legacy
// XPath, it uses the ordinary validator policy and never collects a tree.
func ValidateText(ctx context.Context, input string, mode Mode) (bool, []Diagnostic, error) {
	_, _, events, err := parseConfigured(ctx, input, Options{Mode: mode, InputKind: Text}, defaultParsePolicy(false))
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false, events, err
	}
	var pe *ParseError
	if errors.As(err, &pe) {
		if err := ctx.Err(); err != nil {
			return false, events, err
		}
		return false, events, nil
	}
	return err == nil, events, err
}
