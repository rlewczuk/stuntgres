package sqltype

import "unsafe"

const pgRegexHeaderBytes = int(unsafe.Sizeof(PGRegexProgram{}) + unsafe.Sizeof(PGRegexMatcher{}))

// NewMatcher shares only a validated program's immutable instructions/classes
// and preference metadata. It creates fresh execution-local scratch and budget;
// populated matcher slices, generation counters and contexts are never copied.
// Independent returned matchers can execute concurrently. Each returned matcher
// still has one owner.
func (p *PGRegexProgram) NewMatcher() *PGRegexMatcher {
	return &PGRegexMatcher{
		PGRegexProgram: p,
		budget:         pgRegexBudget{used: p.compiledBytes, limit: p.limit, runtime: true},
	}
}
