package sqltype

import (
	"math"
	"strconv"
	"strings"
)

// scanFloatSubject returns the end of the longest prefix of text from start that
// C strtof accepts, not including leading whitespace. It implements the subject
// sequence only: decimal and hexadecimal forms, infinities and NaNs.
func scanFloatSubject(text string, start int) int {
	i := start
	if i < len(text) && (text[i] == '+' || text[i] == '-') {
		i++
	}
	rest := text[i:]
	switch {
	case len(rest) >= 8 && strings.EqualFold(rest[:8], "infinity"):
		return i + 8
	case len(rest) >= 3 && strings.EqualFold(rest[:3], "inf"):
		return i + 3
	case len(rest) >= 3 && strings.EqualFold(rest[:3], "nan"):
		end := i + 3
		if end < len(text) && text[end] == '(' {
			if close := strings.IndexByte(text[end:], ')'); close >= 0 {
				return end + close + 1
			}
		}
		return end
	}
	if i+1 < len(text) && text[i] == '0' && (text[i+1] == 'x' || text[i+1] == 'X') {
		end := i + 2
		digits := 0
		for end < len(text) && isHexDigit(text[end]) {
			end++
			digits++
		}
		if end < len(text) && text[end] == '.' {
			end++
			for end < len(text) && isHexDigit(text[end]) {
				end++
				digits++
			}
		}
		if digits == 0 {
			return i + 1 // strtof parses the leading zero, then stops at "x".
		}
		if end < len(text) && (text[end] == 'p' || text[end] == 'P') {
			exponent := end
			end++
			if end < len(text) && (text[end] == '+' || text[end] == '-') {
				end++
			}
			first := end
			for end < len(text) && text[end] >= '0' && text[end] <= '9' {
				end++
			}
			if end == first {
				end = exponent
			}
		}
		return end
	}
	end := i
	digits := 0
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
		digits++
	}
	if end < len(text) && text[end] == '.' {
		end++
		for end < len(text) && text[end] >= '0' && text[end] <= '9' {
			end++
			digits++
		}
	}
	// strtof consumes nothing for ".", "+." or ".e5": a subject needs at least
	// one significand digit.
	if digits == 0 {
		return start
	}
	if end < len(text) && (text[end] == 'e' || text[end] == 'E') {
		exponent := end
		end++
		if end < len(text) && (text[end] == '+' || text[end] == '-') {
			end++
		}
		first := end
		for end < len(text) && text[end] >= '0' && text[end] <= '9' {
			end++
		}
		if end == first {
			end = exponent
		}
	}
	return end
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// scannedFloat is one C strtof subject sequence.
type scannedFloat struct {
	value    float32
	overflow bool // the magnitude exceeded the type's range
	nonzero  bool // the significand had a nonzero digit
}

// scanFloatToken parses the token text[start:end] as binary32 with C strtof's
// range behavior. end must come from scanFloatSubject.
func scanFloatToken(text string, start, end int) scannedFloat {
	token := text[start:end]
	lower := strings.ToLower(strings.TrimLeft(token, "+-"))
	if strings.HasPrefix(lower, "nan") {
		return scannedFloat{value: float32(math.NaN())}
	}
	if strings.HasPrefix(lower, "inf") {
		if strings.HasPrefix(token, "-") {
			return scannedFloat{value: float32(math.Inf(-1))}
		}
		return scannedFloat{value: float32(math.Inf(1))}
	}
	result := scannedFloat{nonzero: floatSignificandNonzero(token)}
	parse := token
	if isHexSubject(token) && !strings.ContainsAny(token, "pP") {
		parse += "p0"
	}
	value, err := strconv.ParseFloat(parse, 32)
	if err != nil || math.IsInf(value, 0) {
		result.overflow = math.IsInf(value, 0)
	}
	result.value = float32(value)
	return result
}

func isHexSubject(token string) bool {
	unsigned := strings.TrimLeft(token, "+-")
	return len(unsigned) >= 2 && unsigned[0] == '0' && (unsigned[1] == 'x' || unsigned[1] == 'X')
}

// floatSignificandNonzero reports whether a float subject sequence has a nonzero
// significand digit, which distinguishes an underflow from a literal zero.
func floatSignificandNonzero(token string) bool {
	unsigned := strings.ToLower(strings.TrimLeft(token, "+-"))
	if strings.HasPrefix(unsigned, "0x") {
		for i := 2; i < len(unsigned); i++ {
			switch unsigned[i] {
			case 'p':
				return false
			case '0', '.':
				continue
			default:
				return true
			}
		}
		return false
	}
	for i := 0; i < len(unsigned); i++ {
		switch unsigned[i] {
		case 'e':
			return false
		case '0', '.':
			continue
		default:
			return true
		}
	}
	return false
}

const (
	float16Sign     = 0x8000
	float16Exponent = 0x7C00
	float16Mantissa = 0x03FF
)

// float32ToHalf rounds f to IEEE binary16 with round-to-nearest-even, following
// the released pgvector half conversion.
func float32ToHalf(f float32) uint16 {
	bin := math.Float32bits(f)
	exponent := int((bin >> 23) & 0xFF)
	mantissa := int(bin & 0x007FFFFF)
	result := uint16(bin>>16) & float16Sign
	switch {
	case math.IsInf(float64(f), 0):
		result |= float16Exponent
	case math.IsNaN(float64(f)):
		result |= 0x7E00 | uint16(mantissa>>13)
	case exponent > 98:
		exponent -= 127
		sticky := mantissa & 0x00000FFF
		if exponent < -14 {
			diff := -exponent - 14
			mantissa >>= diff
			mantissa += 1 << (23 - diff)
			sticky |= mantissa & 0x00000FFF
		}
		m := mantissa >> 13
		switch round := (mantissa >> 12) % 4; {
		case round == 3, round == 1 && sticky != 0:
			m++
		}
		if m == 1024 {
			m = 0
			exponent++
		}
		if exponent > 15 {
			result |= float16Exponent
		} else {
			if exponent >= -14 {
				result |= uint16(exponent+15) << 10
			}
			result |= uint16(m)
		}
	}
	return result
}

// halfToFloat32 widens an IEEE binary16 bit pattern exactly.
func halfToFloat32(h uint16) float32 {
	sign := uint32(h&float16Sign) << 16
	exponent := uint32(h>>10) & 0x1F
	mantissa := uint32(h & float16Mantissa)
	switch exponent {
	case 0:
		if mantissa == 0 {
			return math.Float32frombits(sign)
		}
		shift := uint32(0)
		for mantissa&0x0400 == 0 {
			mantissa <<= 1
			shift++
		}
		mantissa &= float16Mantissa
		return math.Float32frombits(sign | (127-15-shift+1)<<23 | mantissa<<13)
	case 0x1F:
		return math.Float32frombits(sign | 0x7F800000 | mantissa<<13)
	}
	return math.Float32frombits(sign | (exponent-15+127)<<23 | mantissa<<13)
}

func halfIsInf(h uint16) bool { return h&0x7FFF == float16Exponent }
func halfIsNaN(h uint16) bool { return h&0x7C00 == float16Exponent && h&float16Mantissa != 0 }

// appendShortestFloat appends PostgreSQL's shortest binary32 decimal spelling,
// which is independent of extra_float_digits. It shares floatOutput's released
// endpoint-inclusive bounds rather than Go's closed shortest representation.
func appendShortestFloat(dst []byte, f float32) []byte {
	return append(dst, floatOutput(float64(f), Float4)...)
}
