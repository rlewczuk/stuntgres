// Package xml validates XML character values without retaining a document tree.
package xml

import (
	"context"
	"fmt"
)

type Mode uint8

const (
	Content Mode = iota
	Document
)

type InputKind uint8

const (
	Text InputKind = iota
	Binary
	// rawMemory selects a bounded declaration-aware document byte decoder.
	rawMemory
)

type Options struct {
	Mode      Mode
	InputKind InputKind
}
type Standalone uint8

const (
	Absent Standalone = iota
	StandaloneNo
	StandaloneYes
)

type Declaration struct {
	Present         bool
	Version         string
	Encoding        string
	EncodingPresent bool
	Standalone      Standalone
	End             int
}

// Result contains immutable characters and factual input/construction metadata.
// A genuine generated value need not be a well-formed document or fragment.
// A zero Result is not an accepted empty CONTENT value.
type Result struct {
	original             string
	requested, effective Mode
	declaration          Declaration
	diagnostics          []Diagnostic
	valid                bool
	rawInput             RawInputInfo
}

func (r Result) Original() string          { return r.original }
func (r Result) RequestedMode() Mode       { return r.requested }
func (r Result) EffectiveMode() Mode       { return r.effective }
func (r Result) Declaration() Declaration  { return r.declaration }
func (r Result) Diagnostics() []Diagnostic { return append([]Diagnostic(nil), r.diagnostics...) }
func (r Result) RawInput() RawInputInfo    { return r.rawInput }

// Valid reports genuine parser acceptance or checked accepted-value construction,
// including empty CONTENT. It does not promise a constructed value is reparsable.
func (r Result) Valid() bool { return r.valid }

func Parse(ctx context.Context, input string, opts Options) (Result, error) {
	r, _, err := parse(ctx, input, opts, false)
	return r, err
}

// parsePolicy is operation-local: XPath's options0 tree must not change type
// input or serialization, which expand entities and admit DTD defaults.
type parsePolicy struct {
	collect, ignoreBlanks                                     bool
	strictNamespaces, preserveEntities, omitDefaultAttributes bool
	strictValidity                                            bool
	documentContext                                           bool // xmlCtxtReadMemory entry, distinct from type input
	legacyDiagnostics                                         bool // collect namespace/validity events without rejecting their returned tree
	xsltReader                                                bool // xmlReadMemory returned-tree outcome; never affects default acceptance
}

func parse(ctx context.Context, input string, opts Options, collect bool) (Result, *document, error) {
	r, d, _, err := parseConfigured(ctx, input, opts, parsePolicy{collect: collect})
	return r, d, err
}
func parseConfigured(ctx context.Context, input string, opts Options, policy parsePolicy) (Result, *document, []Diagnostic, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, nil, nil, err
	}
	if opts.Mode > Document || opts.InputKind > rawMemory || opts.InputKind == rawMemory && opts.Mode != Document {
		return Result{}, nil, nil, fmt.Errorf("invalid XML options")
	}
	if opts.InputKind == Binary {
		d, _, err := readContentDeclaration(ctx, input)
		if err != nil {
			return Result{}, nil, nil, err
		}
		id := encodingUTF8
		if d.EncodingPresent {
			id = encodingID(d.Encoding)
			if id < 0 {
				messageWork := work{ctx: ctx}
				message := messageWork.joinMessage("invalid encoding name \"", d.Encoding, "\"")
				if messageWork.err != nil {
					return Result{}, nil, nil, messageWork.err
				}
				return Result{}, nil, nil, &EncodingError{
					Kind:            InvalidEncodingName,
					Label:           d.Encoding,
					SourceID:        -1,
					DestinationID:   encodingUTF8,
					DestinationName: "UTF8",
					Message:         message,
				}
			}
		}
		var errConvert error
		input, errConvert = convert(ctx, input, id, encodingUTF8)
		if errConvert != nil {
			return Result{}, nil, nil, errConvert
		}
	}
	p := parser{
		work:            work{ctx: ctx},
		s:               input,
		requested:       opts.Mode,
		effective:       opts.Mode,
		line:            1,
		column:          1,
		replaceEntities: opts.Mode == Document,
		ignoreBlanks:    policy.ignoreBlanks,
		policy:          policy,
		spaceState:      -1,
	}
	if opts.InputKind == rawMemory {
		if err := p.startRaw(); err != nil {
			return Result{}, nil, nil, err
		}
	}
	if opts.InputKind != rawMemory && policy.documentContext && opts.Mode == Document && len(input) >= 3 && input[:3] == "\xef\xbb\xbf" {
		p.i = 3
	}
	if policy.collect {
		p.tree = &document{}
	}
	if opts.Mode == Content {
		d, detail, err := readContentDeclaration(ctx, input)
		if err != nil {
			return Result{}, nil, p.events, err
		}
		p.declaration = d
		if detail != "" {
			return Result{}, nil, p.events, &ParseError{
				Category:          DeclarationError,
				RequestedMode:     opts.Mode,
				EffectiveMode:     opts.Mode,
				Declaration:       d,
				DeclarationDetail: detail,
			}
		}
		p.base, p.i = d.End, d.End
		p.fragmentInput = true
		p.windowBase = d.End
		if p.leadingDoctype(d.End) {
			p.effective = Document
			p.base = 0
			p.i = 0
			p.fragmentInput = false
			p.windowBase = 0
			p.replaceEntities = true
			p.documentDeclaration()
		}
	} else {
		p.documentDeclaration()
	}
	if p.err == nil {
		p.top()
	}
	if p.err != nil {
		return Result{}, nil, p.events, p.err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, nil, p.events, err
	}
	// The memory-reader's pointer outcome differs from strict byte acceptance.
	// Only a genuinely completed grammar/tree may survive a converter failure;
	// all callbacks remain in p.events and the default policy still rejects it.
	xsltTree := policy.xsltReader && p.rawFailure != nil &&
		p.rawFailure.Kind == rawInvalidSequence && !p.failed() &&
		p.rootSeen && p.parent == nil && p.i == len(p.s) && !p.stopped
	if p.rawFailure != nil && !xsltTree {
		p.rawFailure.Declaration = p.declaration
		p.rawFailure.Diagnostics = append([]Diagnostic(nil), p.events...)
		return Result{}, nil, p.events, p.rawFailure
	}
	if p.failed() {
		return Result{}, nil, p.events, p.parseError()
	}
	if policy.collect {
		p.finishDocument()
		if p.err != nil {
			return Result{}, nil, p.events, p.err
		}
		if err := ctx.Err(); err != nil {
			return Result{}, nil, p.events, err
		}
	}
	if xsltTree {
		return Result{}, p.tree, p.events, nil
	}
	if opts.InputKind == rawMemory {
		input = p.s
	}
	return Result{
		original:    input,
		requested:   opts.Mode,
		effective:   p.effective,
		declaration: p.declaration,
		diagnostics: p.events,
		valid:       true,
		rawInput:    p.rawInfo,
	}, p.tree, p.events, nil
}
