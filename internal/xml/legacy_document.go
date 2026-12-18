package xml

import (
	"context"
	"errors"
	"fmt"
)

// legacyDocumentResult carries the parsed declaration, ordered events and
// selected root frame of one legacy raw-document parse.
type legacyDocumentResult struct {
	Frame       *xpathFrame
	Declaration Declaration
	Events      []Diagnostic
}

func legacyDocumentFailure(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var pe *ParseError
	if errors.As(err, &pe) {
		return true
	}
	var raw *rawInputError
	if errors.As(err, &raw) {
		switch raw.Kind {
		case rawUnknownLabel, rawUnavailableCodec, rawInvalidSequence, rawEmptyInput:
			return true
		}
	}
	return false
}

// parseLegacyDocument parses input with legacyXPathParsePolicy and builds the
// tree/frame with the first element child selected.
func parseLegacyDocument(ctx context.Context, input, missingNoun string) (legacyDocumentResult, bool, error) {
	var result legacyDocumentResult
	parsed, document, events, err := parseConfigured(
		ctx,
		input,
		Options{Mode: Document, InputKind: rawMemory},
		legacyXPathParsePolicy(),
	)
	result.Events = events
	result.Declaration = parsed.declaration
	if err != nil {
		if legacyDocumentFailure(err) {
			return result, false, ctx.Err()
		}
		return result, false, err
	}
	if document == nil {
		return result, false, fmt.Errorf("missing legacy %s document", missingNoun)
	}
	frame, err := newXPathTree(ctx, document)
	if err != nil {
		return result, false, err
	}
	frame.node = nil
	for _, child := range frame.tree.root.children {
		if !frame.poll() {
			return result, false, frame.err
		}
		if child.kind == xpathElement {
			frame.node = child
			break
		}
	}
	if frame.node == nil {
		return result, false, fmt.Errorf("missing legacy %s document element", missingNoun)
	}
	result.Frame = frame
	return result, true, nil
}
