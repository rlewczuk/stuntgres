package xml

import (
	"context"
	"strings"
	"stuntgres/internal/sqltype/pgencoding18"
)

// Private raw-reader families, never PostgreSQL encoding IDs.
const (
	rawISO2022JP  = -2
	rawASCII      = -3
	rawISO2022JP2 = -4
	rawISO2022KR  = -5
	rawISO2022CN  = -6
	rawUTF7       = -7
)

// Named PostgreSQL identities used in branch checks.
const (
	encodingSQLASCII = 0
	encodingUTF8     = 6
	encodingJOHAB    = 40
)

// encodingIdentity is one canonical XML codec: a PostgreSQL release identity or
// a private raw/XSLT identity. Raw and XSLT label policies stay separate.
type encodingIdentity struct {
	id         int
	name       string
	rawLabels  []string
	xsltLabels []string
	rejectRaw  bool
}

// encodingIdentities is the immutable codec registry. Rows without raw labels
// are rejected by raw DOCUMENT input; rejectRaw marks a PostgreSQL canonical
// name which that input explicitly rejects rather than recognizing.
var encodingIdentities = [...]encodingIdentity{
	{id: encodingSQLASCII, name: "SQL_ASCII", rejectRaw: true},
	{id: 1, name: "EUC_JP", rawLabels: []string{"EUC_JP", "EUC-JP"}, xsltLabels: []string{"EUC-JP-MS", "EUCJP", "CSEUCPKDFMTJAPANESE", "EUC_JP", "EUC-JP"}},
	{id: 2, name: "EUC_CN", rawLabels: []string{"EUC_CN"}, xsltLabels: []string{"EUC-CN", "GB2312", "GB_2312-80", "CSGB2312", "EUC_CN"}},
	{id: 3, name: "EUC_KR", rawLabels: []string{"EUC_KR"}, xsltLabels: []string{"EUC-KR", "KSC5601", "KS_C_5601-1987", "EUC_KR"}},
	{id: 4, name: "EUC_TW", rawLabels: []string{"EUC_TW"}, xsltLabels: []string{"EUC-TW", "EUC_TW"}},
	{id: 5, name: "EUC_JIS_2004", rawLabels: []string{"EUC-JISX0213"}, xsltLabels: []string{"EUC-JISX0213"}, rejectRaw: true},
	{id: encodingUTF8, name: "UTF8", rawLabels: []string{"UTF8", "UTF-8"}, xsltLabels: []string{"", "UTF8", "UTF-8"}},
	{id: 7, name: "MULE_INTERNAL", rejectRaw: true},
	{id: 8, name: "LATIN1", rawLabels: []string{"LATIN1", "ISO-8859-1"}, xsltLabels: []string{"ISO8859-1", "ISO_8859-1", "ISO_8859-1:1987", "L1", "IBM819", "CP819", "CSISOLATIN1", "LATIN1", "ISO-8859-1"}},
	{id: 9, name: "LATIN2", rawLabels: []string{"LATIN2", "ISO-8859-2"}, xsltLabels: []string{"LATIN2", "ISO-8859-2", "ISO8859-2", "ISO_8859-2"}},
	{id: 10, name: "LATIN3", rawLabels: []string{"LATIN3", "ISO-8859-3"}, xsltLabels: []string{"LATIN3", "ISO-8859-3", "ISO8859-3", "ISO_8859-3"}},
	{id: 11, name: "LATIN4", rawLabels: []string{"LATIN4", "ISO-8859-4"}, xsltLabels: []string{"LATIN4", "ISO-8859-4", "ISO8859-4", "ISO_8859-4"}},
	{id: 12, name: "LATIN5", rawLabels: []string{"LATIN5", "ISO-8859-9"}, xsltLabels: []string{"LATIN5", "ISO-8859-9", "ISO8859-9", "ISO_8859-9"}},
	{id: 13, name: "LATIN6", rawLabels: []string{"LATIN6", "ISO-8859-10"}, xsltLabels: []string{"LATIN6", "ISO-8859-10", "ISO8859-10", "ISO_8859-10"}},
	{id: 14, name: "LATIN7", rawLabels: []string{"LATIN7", "ISO-8859-13"}, xsltLabels: []string{"LATIN7", "ISO-8859-13", "ISO8859-13", "ISO_8859-13"}},
	{id: 15, name: "LATIN8", rawLabels: []string{"LATIN8", "ISO-8859-14"}, xsltLabels: []string{"LATIN8", "ISO-8859-14", "ISO8859-14", "ISO_8859-14"}},
	{id: 16, name: "LATIN9", rawLabels: []string{"LATIN9", "ISO-8859-15"}, xsltLabels: []string{"LATIN9", "ISO-8859-15", "ISO8859-15", "ISO_8859-15"}},
	{id: 17, name: "LATIN10", rawLabels: []string{"LATIN10", "ISO-8859-16"}, xsltLabels: []string{"LATIN10", "ISO-8859-16", "ISO8859-16", "ISO_8859-16"}},
	{id: 18, name: "WIN1256", rawLabels: []string{"WINDOWS-1256"}, xsltLabels: []string{"CP1256", "WINDOWS-1256"}, rejectRaw: true},
	{id: 19, name: "WIN1258", rawLabels: []string{"WINDOWS-1258"}, xsltLabels: []string{"CP1258", "WINDOWS-1258"}, rejectRaw: true},
	{id: 20, name: "WIN866", rawLabels: []string{"CP866"}, xsltLabels: []string{"CP866", "WINDOWS-866"}, rejectRaw: true},
	{id: 21, name: "WIN874", rawLabels: []string{"CP874"}, xsltLabels: []string{"CP874", "WINDOWS-874"}, rejectRaw: true},
	{id: 22, name: "KOI8R", rawLabels: []string{"KOI8R", "KOI8-R"}, xsltLabels: []string{"KOI8R", "KOI8-R"}},
	{id: 23, name: "WIN1251", rawLabels: []string{"WINDOWS-1251"}, xsltLabels: []string{"CP1251", "WINDOWS-1251"}, rejectRaw: true},
	{id: 24, name: "WIN1252", rawLabels: []string{"WINDOWS-1252"}, xsltLabels: []string{"CP1252", "WINDOWS-1252"}, rejectRaw: true},
	{id: 25, name: "ISO_8859_5", rawLabels: []string{"ISO_8859_5", "ISO-8859-5"}, xsltLabels: []string{"ISO_8859_5", "ISO-8859-5", "ISO8859-5", "ISO_8859-5"}},
	{id: 26, name: "ISO_8859_6", rawLabels: []string{"ISO_8859_6", "ISO-8859-6"}, xsltLabels: []string{"ISO_8859_6", "ISO-8859-6", "ISO8859-6", "ISO_8859-6"}},
	{id: 27, name: "ISO_8859_7", rawLabels: []string{"ISO_8859_7", "ISO-8859-7"}, xsltLabels: []string{"ISO_8859_7", "ISO-8859-7", "ISO8859-7", "ISO_8859-7"}},
	{id: 28, name: "ISO_8859_8", rawLabels: []string{"ISO_8859_8", "ISO-8859-8"}, xsltLabels: []string{"ISO_8859_8", "ISO-8859-8", "ISO8859-8", "ISO_8859-8"}},
	{id: 29, name: "WIN1250", rawLabels: []string{"WINDOWS-1250"}, xsltLabels: []string{"CP1250", "WINDOWS-1250"}, rejectRaw: true},
	{id: 30, name: "WIN1253", rawLabels: []string{"WINDOWS-1253"}, xsltLabels: []string{"CP1253", "WINDOWS-1253"}, rejectRaw: true},
	{id: 31, name: "WIN1254", rawLabels: []string{"WINDOWS-1254"}, xsltLabels: []string{"CP1254", "WINDOWS-1254"}, rejectRaw: true},
	{id: 32, name: "WIN1255", rawLabels: []string{"WINDOWS-1255"}, xsltLabels: []string{"CP1255", "WINDOWS-1255"}, rejectRaw: true},
	{id: 33, name: "WIN1257", rawLabels: []string{"WINDOWS-1257"}, xsltLabels: []string{"CP1257", "WINDOWS-1257"}, rejectRaw: true},
	{id: 34, name: "KOI8U", rawLabels: []string{"KOI8U"}, xsltLabels: []string{"KOI8U"}},
	{id: 35, name: "SJIS", rawLabels: []string{"SJIS", "SHIFT_JIS"}, xsltLabels: []string{"SHIFT-JIS", "SHIFT_JIS", "CP932", "MS_KANJI", "SJIS"}},
	{id: 36, name: "BIG5", rawLabels: []string{"BIG5"}, xsltLabels: []string{"BIG5"}},
	{id: 37, name: "GBK", rawLabels: []string{"GBK"}, xsltLabels: []string{"GBK"}},
	{id: 38, name: "UHC", rawLabels: []string{"UHC"}, xsltLabels: []string{"UHC"}},
	{id: 39, name: "GB18030", rawLabels: []string{"GB18030"}, xsltLabels: []string{"GB18030"}},
	{id: encodingJOHAB, name: "JOHAB", rawLabels: []string{"JOHAB"}, xsltLabels: []string{"JOHAB"}},
	{id: 41, name: "SHIFT_JIS_2004", rawLabels: []string{"SHIFT_JISX0213"}, xsltLabels: []string{"SHIFT-JISX0213", "SHIFT_JISX0213"}, rejectRaw: true},

	{id: rawISO2022JP, name: "ISO-2022-JP", rawLabels: []string{"ISO-2022-JP", "ISO2022JP", "CSISO2022JP", "ISO_2022_JP"}, xsltLabels: []string{"ISO-2022-JP", "ISO2022JP", "CSISO2022JP", "ISO_2022_JP"}},
	{id: rawASCII, name: "ASCII", rawLabels: []string{"ASCII", "US-ASCII"}, xsltLabels: []string{"ASCII", "US-ASCII", "ANSI_X3.4-1968", "ANSI_X3.4-1986", "ISO646-US", "ISO_646.IRV:1991", "ISO-IR-6", "CP367", "IBM367", "CSASCII"}},
	{id: rawISO2022JP2, name: "ISO-2022-JP-2", rawLabels: []string{"ISO-2022-JP-2", "ISO2022JP2", "CSISO2022JP2"}, xsltLabels: []string{"ISO-2022-JP-2", "ISO2022JP2", "CSISO2022JP2"}},
	{id: rawISO2022KR, name: "ISO-2022-KR", rawLabels: []string{"ISO-2022-KR"}, xsltLabels: []string{"ISO-2022-KR", "ISO2022KR", "CSISO2022KR"}},
	{id: rawISO2022CN, name: "ISO-2022-CN", rawLabels: []string{"ISO-2022-CN"}, xsltLabels: []string{"ISO-2022-CN", "ISO2022CN", "CSISO2022CN"}},
	{id: rawUTF7, name: "UTF-7", rawLabels: []string{"UTF-7"}, xsltLabels: []string{"UTF-7", "UTF7"}},

	{id: xsltUTF16, name: "UTF-16", xsltLabels: []string{"UTF16", "UTF-16"}},
	{id: xsltUTF16LE, name: "UTF-16LE", xsltLabels: []string{"UTF16LE", "UTF-16LE"}},
	{id: xsltUTF16BE, name: "UTF-16BE", xsltLabels: []string{"UTF16BE", "UTF-16BE"}},
	{id: xsltUTF32, name: "UTF-32", xsltLabels: []string{"UTF32", "UTF-32"}},
	{id: xsltUTF32LE, name: "UTF-32LE", xsltLabels: []string{"UTF32LE", "UTF-32LE", "UCS-4LE"}},
	{id: xsltUTF32BE, name: "UTF-32BE", xsltLabels: []string{"UTF32BE", "UTF-32BE", "UCS-4BE", "UCS-4", "UCS4", "CSUCS4", "ISO-10646", "ISO-10646/UCS4/"}},
	{id: xsltUCS2LE, name: "UCS-2LE", xsltLabels: []string{"UCS-2", "UCS2", "UCS-2LE", "UNICODELITTLE", "ISO-10646/UCS2/"}},
	{id: xsltUCS2BE, name: "UCS-2BE", xsltLabels: []string{"UCS-2BE", "UNICODEBIG"}},
	{id: xsltUTF7IMAP, name: "UTF-7-IMAP", xsltLabels: []string{"UTF-7-IMAP"}},
	{id: xsltHTMLEncoding, name: "HTML", xsltLabels: []string{"HTML"}},
	{id: xsltISO885911, name: "ISO-8859-11", xsltLabels: []string{"ISO-8859-11", "ISO8859-11", "ISO_8859-11", "TIS-620", "TIS620"}},
}

func foldRawLabel(label string, key *[32]byte) ([]byte, bool) {
	if len(label) > len(key) {
		return nil, false
	}
	for i := range len(label) {
		c := label[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		key[i] = c
	}
	return key[:len(label)], true
}

func exactRawLabel(alias string, folded []byte) bool {
	if len(alias) != len(folded) {
		return false
	}
	for i := range len(alias) {
		if alias[i] != folded[i] {
			return false
		}
	}
	return true
}

// rawEncoding admits literal qualified spellings, not PG name cleaning or ICU
// fuzzy aliases. Its bounded stack key performs ASCII case folding only.
func rawEncoding(label string) int {
	var key [32]byte
	folded, ok := foldRawLabel(label, &key)
	if !ok {
		return -1
	}
	for _, row := range encodingIdentities {
		for _, alias := range row.rawLabels {
			if exactRawLabel(alias, folded) {
				return row.id
			}
		}
	}
	return -1
}

func rawCodecName(id int) string {
	if id >= 0 {
		return pgencoding18.Name(id)
	}
	for _, row := range encodingIdentities {
		if row.id == id {
			return row.name
		}
	}
	return ""
}

func labelRejectedRaw(label string) bool {
	var key [32]byte
	folded, ok := foldRawLabel(label, &key)
	if !ok {
		return false
	}
	for _, row := range encodingIdentities {
		if row.rejectRaw && exactRawLabel(row.name, folded) {
			return true
		}
	}
	return false
}

// rawDecodeStatus describes real input consumption, including buffering which
// produced no character. fault==-1 means no conversion error. Family state is
// an invocation-private value at the actual fault, retained for reader retry.
type rawDecodeStatus struct {
	size, consumed, incomplete, fault int
	state                             byte
	jp2                               jp2State
	kr                                bool
	cn                                cnState
	utf7                              utf7State
	cause                             error
}

// rawVerify bounds all lookahead kernels to a completely verified prefix.
func rawVerify(ctx context.Context, input string, id int) (int, error) {
	next := 0
	for i := 0; i < len(input); {
		if i >= next {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			next = i + 4096
		}
		// NUL is decoded as U+0000; XML grammar, not the PG string verifier,
		// owns its termination behavior at this distinct byte-reader entry.
		if input[i] == 0 {
			i++
			continue
		}
		n := 0
		if id == encodingJOHAB {
			n = rawJOHABWidth(input[i:])
		} else {
			n = pgencoding18.Verify(id, input[i:])
		}
		if n < 0 {
			return i, ctx.Err()
		}
		i += n
	}
	return len(input), ctx.Err()
}

// The raw JOHAB handler uses two-byte Hangul/symbol framing, unlike the
// PostgreSQL EUC-style Length/Verify contract for the same immutable mappings.
// glibc 2.36 johab.c FROM_LOOP supplies these byte ranges; mapped-cell admission
// remains the existing PostgreSQL forward map, not a new host codec/table.
func rawJOHABLead(c byte) bool {
	return c >= 0x84 && c <= 0xd3 || c >= 0xd9 && c <= 0xde || c >= 0xe0 && c <= 0xf9
}
func rawJOHABWidth(input string) int {
	c := input[0]
	if c < 0x80 {
		return 1
	}
	if !rawJOHABLead(c) || len(input) < 2 {
		return -1
	}
	t := input[1]
	if c <= 0xd3 {
		if t >= 0x41 && t <= 0x7e || t >= 0x81 && t <= 0xfe {
			return 2
		}
		return -1
	}
	if !(t >= 0x31 && t <= 0x7e || t >= 0x91 && t <= 0xfe) || c == 0xd9 && t > 0xe8 || c == 0xda && t >= 0xa1 && t <= 0xd3 || c == 0xde && t > 0xf1 {
		return -1
	}
	return 2
}
func rawEncodingFailure(kind encodingErrorKind, id int, input string) error {
	if id == encodingJOHAB {
		n := 1
		if rawJOHABLead(input[0]) {
			n = 2
		}
		// Clamp the existing diagnostic formatter to the raw character width,
		// including 8F's two bytes, without changing PostgreSQL Length.
		input = input[:min(n, len(input))]
	}
	return encodingFailure(kind, id, encodingUTF8, input)
}

func rawDirectPass(ctx context.Context, input string, id, verified int, out *strings.Builder) (rawDecodeStatus, error) {
	s := rawDecodeStatus{fault: -1}
	next, nextOutput := 0, 0
	for i := 0; i < verified; {
		if i >= next || s.size >= nextOutput {
			if err := ctx.Err(); err != nil {
				return s, err
			}
			next = i + 4096
			nextOutput = s.size + 4096
		}
		var a, b uint32
		n := 1
		invalid := false
		if id == encodingJOHAB && input[i] >= 0x80 {
			n = 2 // the whole suffix was already verified with raw JOHAB framing
			a, b = pgencoding18.LookupUTF8(id, pgencoding18.Pack(input[i:], n), n)
			if a == 0 {
				n = 0
			}
		} else if input[i] != 0 {
			a, b, n, invalid = pgencoding18.Step(id, encodingUTF8, input[i:verified])
		}
		if invalid || n == 0 {
			s.fault, s.consumed = i, i
			kind := UntranslatableCharacter
			if invalid {
				kind = InvalidSequence
			}
			s.cause = rawEncodingFailure(kind, id, input[i:])
			return s, ctx.Err()
		}
		width := pgencoding18.Width(a) + pgencoding18.Width(b)
		if input[i] == 0 {
			width = 1
		}
		if !appendSize(s.size, width) {
			return s, conversionSizeError(len(input))
		}
		s.size += width
		if out != nil {
			if input[i] == 0 {
				out.WriteByte(0)
			} else {
				writeWord(out, a)
				writeWord(out, b)
			}
		}
		i += n
		s.consumed = i
	}
	if verified < len(input) {
		s.fault = verified
		s.cause = rawEncodingFailure(InvalidSequence, id, input[verified:])
	}
	return s, ctx.Err()
}

// rawDecode writes the unchanged consumed ASCII prefix and converted suffix
// directly into one exactly sized final builder. Sizing/emission are private
// implementation passes, not observable conversion attempts.
func rawDecode(ctx context.Context, input string, prefix, id int) (string, rawDecodeStatus, error) {
	if err := ctx.Err(); err != nil {
		return "", rawDecodeStatus{}, err
	}
	if !conversionInputSize(len(input)) {
		return "", rawDecodeStatus{}, conversionSizeError(len(input))
	}
	suffix := input[prefix:]
	if id == rawASCII {
		status, err := rawASCIIPass(ctx, suffix)
		if err != nil {
			return "", status, err
		}
		if !appendSize(prefix, status.size) {
			return "", status, conversionSizeError(len(input))
		}
		return input[:prefix+status.consumed], status, ctx.Err()
	}
	verified := len(suffix)
	var err error
	if id >= 0 {
		verified, err = rawVerify(ctx, suffix, id)
		if err != nil {
			return "", rawDecodeStatus{}, err
		}
	}
	var status rawDecodeStatus
	switch id {
	case rawISO2022JP:
		status, err = iso2022JPPass(ctx, suffix, len(suffix), nil)
	case rawISO2022JP2:
		status, err = iso2022JP2Pass(ctx, suffix, len(suffix), nil)
	case rawISO2022KR:
		status, err = iso2022KRPass(ctx, suffix, len(suffix), nil)
	case rawISO2022CN:
		status, err = iso2022CNPass(ctx, suffix, len(suffix), nil)
	case rawUTF7:
		status, err = utf7Pass(ctx, suffix, len(suffix), nil)
	default:
		status, err = rawDirectPass(ctx, suffix, id, verified, nil)
	}
	if err != nil {
		return "", status, err
	}
	if !appendSize(prefix, status.size) {
		return "", status, conversionSizeError(len(input))
	}
	decoded, err := rawEmit(ctx, input, prefix, id, status)
	return decoded, status, err
}

func rawEmit(ctx context.Context, input string, prefix, id int, status rawDecodeStatus) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !appendSize(prefix, status.size) {
		return "", conversionSizeError(len(input))
	}
	var b strings.Builder
	b.Grow(prefix + status.size)
	for at := 0; at < prefix; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		end := at + min(4096, prefix-at)
		b.WriteString(input[at:end])
		at = end
	}
	// Stop before the known fault without truncating ISO lookahead. Produced
	// characters must not be reclassified as incomplete physical EOF input.
	suffix := input[prefix:]
	var err error
	switch id {
	case rawISO2022JP:
		_, err = iso2022JPPass(ctx, suffix, status.consumed, &b)
	case rawISO2022JP2:
		_, err = iso2022JP2Pass(ctx, suffix, status.consumed, &b)
	case rawISO2022KR:
		_, err = iso2022KRPass(ctx, suffix, status.consumed, &b)
	case rawISO2022CN:
		_, err = iso2022CNPass(ctx, suffix, status.consumed, &b)
	case rawUTF7:
		_, err = utf7Pass(ctx, suffix, status.consumed, &b)
	default:
		suffix = suffix[:status.consumed]
		_, err = rawDirectPass(ctx, suffix, id, len(suffix), &b)
	}
	if err != nil {
		return "", err
	}
	return b.String(), ctx.Err()
}
