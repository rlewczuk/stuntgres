package remote

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/sqlstate"
)

const (
	dblinkErrorDisplaySize  = 60
	dblinkErrorMinRightCut  = 10
	dblinkLostSessionSuffix = "server closed the connection unexpectedly\n" +
		"\tThis probably means the server terminated abnormally\n" +
		"\tbefore or while processing the request.\n" +
		"invalid socket\n"
)

func (c *connection) clearLastError() {
	c.mu.Lock()
	c.lastError = ""
	c.mu.Unlock()
}

func (c *connection) recordSyncError(ctx context.Context, sql string, terminal *sqlstate.Error, err error) {
	if terminal != nil {
		formatted := formatDblinkError(terminal, sql)
		if EndsRemoteSession(terminal) {
			formatted += dblinkLostSessionSuffix
		}
		c.mu.Lock()
		c.lastError = formatted
		c.mu.Unlock()
	} else if err != nil && ctx.Err() == nil {
		formatted := formatTransportError(err)
		c.mu.Lock()
		c.lastError = formatted
		c.mu.Unlock()
	}
}

// formatDblinkError formats a server SQL diagnostic the way libpq's
// pqBuildErrorMessage3 does under default verbosity (PQERRORS_DEFAULT) and
// default context visibility (PQSHOW_CONTEXT_ERRORS).
func formatDblinkError(err *sqlstate.Error, query string) string {
	if err == nil {
		return ""
	}
	severity := err.Severity
	if severity == "" {
		severity = err.SeverityUnlocalized
	}
	if severity == "" {
		severity = "ERROR"
	}
	var b strings.Builder
	b.WriteString(severity)
	b.WriteString(":  ")
	b.WriteString(err.Message)
	if err.Position != "" {
		if query != "" {
			b.WriteByte('\n')
			if pos, parseErr := strconv.Atoi(err.Position); parseErr == nil && pos > 0 {
				appendErrorPosition(&b, query, pos)
			}
		} else {
			b.WriteString(" at character ")
			b.WriteString(err.Position)
			b.WriteByte('\n')
		}
	} else if err.InternalPosition != "" {
		if err.InternalQuery != "" {
			b.WriteByte('\n')
			if pos, parseErr := strconv.Atoi(err.InternalPosition); parseErr == nil && pos > 0 {
				appendErrorPosition(&b, err.InternalQuery, pos)
			}
		} else {
			b.WriteString(" at character ")
			b.WriteString(err.InternalPosition)
			b.WriteByte('\n')
		}
	} else {
		b.WriteByte('\n')
	}
	if err.Detail != "" {
		b.WriteString("DETAIL:  ")
		b.WriteString(err.Detail)
		b.WriteByte('\n')
	}
	if err.Hint != "" {
		b.WriteString("HINT:  ")
		b.WriteString(err.Hint)
		b.WriteByte('\n')
	}
	if err.InternalQuery != "" {
		b.WriteString("QUERY:  ")
		b.WriteString(err.InternalQuery)
		b.WriteByte('\n')
	}
	if err.Context != "" {
		b.WriteString("CONTEXT:  ")
		b.WriteString(err.Context)
		b.WriteByte('\n')
	}
	return b.String()
}

// appendErrorPosition formats the LINE/caret excerpt matching libpq's
// reportErrorPosition (fe-protocol3.c).
func appendErrorPosition(b *strings.Builder, query string, queryPos int) {
	runes := []rune(query)
	loc := queryPos - 1
	if loc < 0 || loc > len(runes) {
		return
	}
	lineNo := 1
	lineStart := 0
	lineEnd := len(runes)
	for i := 0; i < len(runes); {
		r := runes[i]
		if r == '\r' || r == '\n' {
			next := i + 1
			if r == '\r' && next < len(runes) && runes[next] == '\n' {
				next++
			}
			if loc < next {
				lineEnd = i
				if loc > lineEnd {
					loc = lineEnd
				}
				break
			}
			lineNo++
			lineStart = next
			i = next
			continue
		}
		i++
	}
	lineLen := lineEnd - lineStart
	line := make([]rune, lineLen)
	scridx := make([]int, lineLen+1)
	for i := range lineLen {
		r := runes[lineStart+i]
		if r == '\t' {
			r = ' '
		}
		line[i] = r
		scridx[i+1] = scridx[i] + dblinkDisplayWidth(r)
	}
	relLoc := loc - lineStart
	ibeg, iend := 0, lineLen
	begs, ends := false, false
	if scridx[iend]-scridx[ibeg] > dblinkErrorDisplaySize {
		target := scridx[ibeg] + dblinkErrorDisplaySize
		if target < scridx[relLoc]+dblinkErrorMinRightCut {
			target = scridx[relLoc] + dblinkErrorMinRightCut
		}
		if scridx[iend] > target {
			ends = true
			for scridx[iend] > target && iend > relLoc {
				iend--
			}
		}
		if scridx[iend]-scridx[ibeg] > dblinkErrorDisplaySize {
			begs = true
			for scridx[iend]-scridx[ibeg] > dblinkErrorDisplaySize && ibeg < relLoc {
				ibeg++
			}
		}
	}
	prefix := fmt.Sprintf("LINE %d: ", lineNo)
	b.WriteString(prefix)
	if begs {
		b.WriteString("...")
	}
	for i := ibeg; i < iend; i++ {
		b.WriteRune(line[i])
	}
	if ends {
		b.WriteString("...")
	}
	b.WriteByte('\n')
	spaces := len(prefix) + (scridx[relLoc] - scridx[ibeg])
	if begs {
		spaces += 3
	}
	for range spaces {
		b.WriteByte(' ')
	}
	b.WriteString("^\n")
}

// dblinkDisplayWidth returns 2 for East Asian Wide/Fullwidth runes and 1
// otherwise, matching reportErrorPosition's treatment of non-positive widths.
func dblinkDisplayWidth(r rune) int {
	if r < 0x1100 {
		return 1
	}
	switch {
	case r <= 0x115f, // Hangul Jamo init. consonants
		r == 0x2329 || r == 0x232a,
		r >= 0x2e80 && r <= 0x303e, // CJK Radicals .. Ideographic Description
		r >= 0x3040 && r <= 0xa4cf, // Hiragana .. Yi Radicals
		r >= 0xac00 && r <= 0xd7a3, // Hangul Syllables
		r >= 0xf900 && r <= 0xfaff, // CJK Compatibility Ideographs
		r >= 0xfe10 && r <= 0xfe19, // Vertical forms
		r >= 0xfe30 && r <= 0xfe6f, // CJK Compatibility Forms
		r >= 0xff00 && r <= 0xff60, // Fullwidth Forms
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x20000 && r <= 0x2fffd,
		r >= 0x30000 && r <= 0x3fffd:
		return 2
	default:
		return 1
	}
}

func formatTransportError(err error) string {
	msg := strings.TrimRight(err.Error(), "\r\n")
	if msg == "" {
		msg = "server closed the connection unexpectedly"
	}
	return msg + "\n"
}

func chompDblinkError(msg string) string {
	if msg == "" {
		return "OK"
	}
	return strings.TrimRight(msg, "\n")
}

// ErrorMessage returns the libpq-formatted last error on this named dblink
// handle with trailing newlines stripped, or "OK" when empty. It performs no
// wire I/O and never mutates connection error state.
func (l DblinkQueryLink) ErrorMessage(ctx context.Context) (string, error) {
	if err := l.check(ctx); err != nil {
		return "", err
	}
	c := l.connection
	c.mu.Lock()
	closed := c.closing && !c.lost
	msg := c.lastError
	c.mu.Unlock()
	if closed {
		return "", errors.New("stuntgres: external SQL connection is closed")
	}
	return chompDblinkError(msg), nil
}
