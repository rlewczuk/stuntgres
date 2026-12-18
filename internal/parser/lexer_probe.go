package parser

// probeLexerSpec is the exact base state of an independent probe lexer.
// Callers set any further fields on the returned value themselves.
type probeLexerSpec struct {
	Input              string
	Offset             int
	PositionOffset     int
	PositionCharacters int
	Options            Options
}

// newProbeLexer returns an independent lexer holding only the named fields.
// It never inherits state or options from another lexer.
func newProbeLexer(spec probeLexerSpec) lexer {
	return lexer{
		input:              spec.Input,
		offset:             spec.Offset,
		positionOffset:     spec.PositionOffset,
		positionCharacters: spec.PositionCharacters,
		options:            spec.Options,
	}
}

// probeAt returns an independent lexer positioned at pos with
// positionCharacters = pos.Character + columnAdjust. It ignores the receiver
// and inherits none of its state or options.
func (l *lexer) probeAt(input string, pos Position, columnAdjust int, options Options) lexer {
	return newProbeLexer(probeLexerSpec{
		Input:              input,
		Offset:             pos.Offset,
		PositionOffset:     pos.Offset,
		PositionCharacters: pos.Character + columnAdjust,
		Options:            options,
	})
}
