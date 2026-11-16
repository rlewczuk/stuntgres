package tsdict

import "strings"

// tailWord is a word under stemming, held as the retained prefix of the input
// and a tail that edits replace. Edits never concatenate an intermediate
// word: a deletion shortens prefix or tail, a replacement sets tail. Lengths
// and region offsets are byte offsets into prefix+tail.
type tailWord struct{ prefix, tail string }

func (w tailWord) length() int { return len(w.prefix) + len(w.tail) }

func (w tailWord) hasSuffix(s string) bool {
	if len(s) <= len(w.tail) {
		return strings.HasSuffix(w.tail, s)
	}
	n := len(s) - len(w.tail)
	return strings.HasSuffix(w.prefix, s[:n]) && s[n:] == w.tail
}

func (w *tailWord) truncate(n int) {
	if n <= len(w.prefix) {
		w.prefix, w.tail = w.prefix[:n], ""
	} else {
		w.tail = w.tail[:n-len(w.prefix)]
	}
}

// suffix returns the longest of the space-separated endings that the word
// ends with and that starts at or after region, or "".
func (w tailWord) suffix(endings string, region int) string {
	best := ""
	for s := range strings.FieldsSeq(endings) {
		if len(s) > len(best) && w.length()-len(s) >= region && w.hasSuffix(s) {
			best = s
		}
	}
	return best
}

// remove deletes the longest ending the word ends with if it starts at or
// after region. The longest ending is chosen before the region is tested.
func (w *tailWord) remove(endings string, region int) bool {
	s := w.suffix(endings, 0)
	if s == "" || w.length()-len(s) < region {
		return false
	}
	w.truncate(w.length() - len(s))
	return true
}
