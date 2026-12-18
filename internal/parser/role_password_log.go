package parser

import (
	"slices"
	"strings"
)

const hiddenRolePassword = "[REDACTED]"

// RolePasswordLog is a log-only source projection. The statement ordinals are
// top-level, excluding empty statements and including an inline routine as a
// single command. They are never used to admit or execute input.
type RolePasswordLog struct {
	SQL        string
	statements []int
	count      int
	uncertain  bool
}

// Sensitive uses index -1 when no command has been identified, for example
// when a diagnostic concerns parsing the entire script before execution.
func (p RolePasswordLog) Sensitive(index int) bool {
	if p.uncertain {
		return true
	}
	if index < 0 || index >= p.count {
		return len(p.statements) != 0
	}
	_, found := slices.BinarySearch(p.statements, index)
	return found
}

// RawRolePasswordCandidate is a no-copy gate before decoding or scanning SQL.
// A positive result is not proof of role syntax. A caller whose decoding has
// already failed must conservatively protect the corresponding diagnostic.
func RawRolePasswordCandidate(source []byte) bool { return rolePasswordCandidate(source) }

// ProjectRolePasswords uses lexer boundaries, not successful grammar admission:
// credentials in rejected SQL are sensitive too. An empty SQL field means the
// original text is safe to retain. An unknown string mode checks both readings.
func ProjectRolePasswords(source, stringMode string) RolePasswordLog {
	if !rolePasswordCandidate(source) {
		return RolePasswordLog{}
	}
	log := scanRolePasswords(source, stringMode != "off")
	if stringMode == "" && strings.ContainsRune(source, '\\') {
		other := scanRolePasswords(source, false)
		if log.SQL != other.SQL {
			return RolePasswordLog{SQL: hiddenRolePassword, uncertain: true}
		}
		log.uncertain = log.uncertain || other.uncertain ||
			log.count != other.count || !slices.Equal(log.statements, other.statements)
		if log.SQL == "" {
			return RolePasswordLog{}
		}
	}
	return log
}

func rolePasswordCandidate[SQL ~string | ~[]byte](source SQL) bool {
	return containsASCIIFold(source, "password") &&
		(containsASCIIFold(source, "create") || containsASCIIFold(source, "alter"))
}

func containsASCIIFold[SQL ~string | ~[]byte](source SQL, lower string) bool {
	for i := range len(source) - len(lower) + 1 {
		if source[i]|0x20 != lower[0] {
			continue
		}
		j := 1
		for j < len(lower) && source[i+j]|0x20 == lower[j] {
			j++
		}
		if j == len(lower) {
			return true
		}
	}
	return false
}

type roleLogHead struct {
	declarationHead
	start, kind, previous              int
	nonRoleOptions, inDatabase, rename bool
}

func scanRolePasswords(text string, standard bool) (log RolePasswordLog) {
	l := newProbeLexer(probeLexerSpec{Input: text})
	l.backslashEscapes = !standard
	var out strings.Builder
	var head roleLogHead
	var nesting statementNesting
	var copied int
	mask := -1
	hide := func(end int) {
		if mask < 0 {
			return
		}
		out.WriteString(text[copied:mask])
		out.WriteString(hiddenRolePassword)
		copied, mask = end, -1
		if len(log.statements) == 0 || log.statements[len(log.statements)-1] != log.count {
			log.statements = append(log.statements, log.count)
		}
	}
	for {
		t := l.nextRaw()
		if l.err != nil {
			// Once lexical boundaries break, even successfully classified
			// ALTER ROLE SET and USER MAPPING cannot exempt a later command.
			start := head.start
			if head.nonRoleOptions {
				start = len(text)
				if end := strings.IndexByte(text[head.start:], ';'); end >= 0 {
					start = head.start + end + 1
				}
			}
			if mask < 0 && (rolePasswordCandidate(text[start:]) || head.kind != 0 && !head.nonRoleOptions && containsASCIIFold(text[start:], "password")) {
				mask = start
			}
			t.code = 0
		}
		if t.code == ';' && nesting.parentheses != 0 && mask >= 0 {
			// A semicolon inside an invalid parenthesized password value
			// cannot establish where that value ends.
			nesting.track(t)
			continue
		}
		if t.code == 0 || t.code == ';' {
			end := len(text)
			if t.code == ';' {
				end = t.lexeme.pos.Offset
			}
			hide(end)
			if nesting.topLevel() && (head.words != 0 || l.err != nil) {
				log.count++
			}
			if t.code == 0 {
				if out.Len() != 0 {
					out.WriteString(text[copied:])
					log.SQL = out.String()
					log.uncertain = l.err != nil || !nesting.topLevel()
				}
				return log
			}
			head = roleLogHead{start: t.end}
			nesting.track(t)
			continue
		}
		if nesting.track(t) {
			// BEGIN ATOMIC begins inline SQL. String and dollar-quoted
			// routine bodies remain opaque scanner tokens.
			head = roleLogHead{start: t.end}
			continue
		}
		// Track identifier positions relative to the object keyword, not
		// to CREATE's optional modifier sequence.
		prior := head.previous
		head.previous = t.code
		head.declarationHead.track(t)
		if head.verb != CREATE && head.verb != ALTER {
			continue
		}
		if head.words == head.objectWord && (head.object == ROLE || head.object == USER || head.object == GROUP) {
			// The grammar rejects OR REPLACE here, but the password in
			// the recognizable role command is still sensitive.
			head.kind = head.object
			continue
		}
		roleWord := head.words - head.objectWord
		if head.kind == 0 || head.nonRoleOptions || mask >= 0 {
			continue
		}
		if head.kind == USER && roleWord == 2 && prior == FDW_MAPPING && t.code == FOR {
			head.nonRoleOptions = true
			continue
		}
		if head.verb == ALTER && head.kind != GROUP {
			if roleWord == 2 && t.code == RENAME {
				head.rename = true
			} else if roleWord == 3 && prior == IN && t.code == DATABASE {
				head.inDatabase = true
			} else if (roleWord == 2 || roleWord == 5 && head.inDatabase) && (t.code == SET || t.code == RESET) {
				head.nonRoleOptions = true
				continue
			}
		}
		if !strings.EqualFold(t.lexeme.text, "password") || t.code == STRING || t.code == NSTRING || t.code == BITSTRING {
			continue
		}
		if roleWord == 4 && head.rename && prior == TO {
			continue // the destination of ALTER ROLE ... RENAME TO
		}
		next := l.nextRaw()
		if l.err == nil {
			l.lookahead, l.hasLookahead = next, true
			if (roleWord == 1 && roleNameBefore(next)) || (roleWord == 4 && head.inDatabase && (next.code == SET || next.code == RESET)) {
				continue
			}
			if t.lexeme.keyword == nil && next.code != STRING && next.code != NSTRING && next.code != BITSTRING {
				// Quoted membership names are identifiers, not PASSWORD.
				// A quoted introducer followed by a literal is still ambiguous.
				continue
			}
			if next.code == NULL {
				l.nextRaw() // consume cached NULL before looking past it
				after := l.nextRaw()
				if l.err == nil {
					l.lookahead, l.hasLookahead = after, true
					if after.code == 0 || after.code == ';' {
						continue // a standalone PASSWORD NULL has no credential
					}
				}
			}
		}
		mask = t.lexeme.pos.Offset
		if roleWord > 1 {
			mask = t.end
			out.WriteString(text[copied:mask])
			out.WriteByte(' ')
			copied = mask
		}
	}
}

func roleNameBefore(next rawToken) bool {
	switch next.code {
	case 0, ';', WITH, IN, ROLE, GROUP, USER, ADMIN, SET, RESET, RENAME:
		return true
	case STRING, NSTRING, BITSTRING:
		return false
	}
	if next.lexeme.keyword != nil {
		switch next.lexeme.text {
		case "password", "encrypted", "unencrypted", "connection", "valid":
			return true
		}
	}
	_, ok := (RoleOptions{}).toggle(next.lexeme)
	return ok
}
