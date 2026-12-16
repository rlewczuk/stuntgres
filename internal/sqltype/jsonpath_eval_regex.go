package sqltype

// Match scratch belongs to one executor, not the immutable path or held plan.
func (e *jsonpathExecutor) match(n *jsonpathNode, text string) (bool, error) {
	matcher := e.regex[n]
	if matcher == nil {
		options := PGRegexOptions{CaseInsensitive: n.flags&1 != 0, NewlineStop: n.flags&2 == 0, NewlineAnchor: n.flags&4 != 0}
		if n.flags&16 != 0 {
			options = PGRegexOptions{Mode: pgRegexQuote, CaseInsensitive: n.flags&1 != 0}
		}
		program, err := CompilePGRegex(e.ctx, n.text, options, CollationRef{}.CaseMode())
		if err != nil {
			return false, err
		}
		matcher = program.NewMatcher()
		if e.regex == nil {
			e.regex = make(map[*jsonpathNode]*PGRegexMatcher)
		}
		e.regex[n] = matcher
	}
	result, err := matcher.Match(e.ctx, text, false)
	return result.Matched, err
}
