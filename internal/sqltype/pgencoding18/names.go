package pgencoding18

// Release18 identities/aliases from PostgreSQL REL_18_0 src/common/encnames.c
// and src/include/mb/pg_wchar.h (Copyright PostgreSQL Global Development Group).
// In particular ID7 is MULE_INTERNAL, not a gap from a later development tree.
var names = [...]string{
	"SQL_ASCII", "EUC_JP", "EUC_CN", "EUC_KR", "EUC_TW", "EUC_JIS_2004", "UTF8", "MULE_INTERNAL",
	"LATIN1", "LATIN2", "LATIN3", "LATIN4", "LATIN5", "LATIN6", "LATIN7", "LATIN8", "LATIN9", "LATIN10",
	"WIN1256", "WIN1258", "WIN866", "WIN874", "KOI8R", "WIN1251", "WIN1252", "ISO_8859_5", "ISO_8859_6", "ISO_8859_7", "ISO_8859_8",
	"WIN1250", "WIN1253", "WIN1254", "WIN1255", "WIN1257", "KOI8U", "SJIS", "BIG5", "GBK", "UHC", "GB18030", "JOHAB", "SHIFT_JIS_2004",
}

// Count is the number of PostgreSQL REL_18_0 encoding identities.
const Count = 42

// Release encoding identities in names order.
const (
	encodingSQLASCII     = 0
	encodingEUCJP        = 1
	encodingEUCCN        = 2
	encodingEUCKR        = 3
	encodingEUCTW        = 4
	encodingEUCJIS2004   = 5
	encodingUTF8         = 6
	encodingMULEInternal = 7
	encodingLATIN1       = 8
	encodingLATIN2       = 9
	encodingLATIN3       = 10
	encodingLATIN4       = 11
	encodingLATIN5       = 12
	encodingLATIN6       = 13
	encodingLATIN7       = 14
	encodingLATIN8       = 15
	encodingLATIN9       = 16
	encodingLATIN10      = 17
	encodingWIN1256      = 18
	encodingWIN1258      = 19
	encodingWIN866       = 20
	encodingWIN874       = 21
	encodingKOI8R        = 22
	encodingWIN1251      = 23
	encodingWIN1252      = 24
	encodingISO88595     = 25
	encodingISO88596     = 26
	encodingISO88597     = 27
	encodingISO88598     = 28
	encodingWIN1250      = 29
	encodingWIN1253      = 30
	encodingWIN1254      = 31
	encodingWIN1255      = 32
	encodingWIN1257      = 33
	encodingKOI8U        = 34
	encodingSJIS         = 35
	encodingBIG5         = 36
	encodingGBK          = 37
	encodingUHC          = 38
	encodingGB18030      = 39
	encodingJOHAB        = 40
	encodingSHIFTJIS2004 = 41
)

// ID resolves a raw encoding name, rejecting 64-byte names before cleaning.
func ID(name string) int {
	if len(name) >= 64 {
		return -1
	}
	// NAME coercion, when required, belongs to the caller.
	// C-locale clean_encoding_name retains only ASCII alphanumerics.
	var clean [63]byte
	n := 0
	for i := range len(name) {
		ch := name[i]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		if ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' {
			if n == len(clean) {
				return -1
			}
			clean[n] = ch
			n++
		}
	}
	switch string(clean[:n]) {
	case "sqlascii":
		return encodingSQLASCII
	case "eucjp":
		return encodingEUCJP
	case "euccn":
		return encodingEUCCN
	case "euckr":
		return encodingEUCKR
	case "euctw":
		return encodingEUCTW
	case "eucjis2004":
		return encodingEUCJIS2004
	case "unicode", "utf8":
		return encodingUTF8
	case "muleinternal":
		return encodingMULEInternal
	case "iso88591", "latin1":
		return encodingLATIN1
	case "iso88592", "latin2":
		return encodingLATIN2
	case "iso88593", "latin3":
		return encodingLATIN3
	case "iso88594", "latin4":
		return encodingLATIN4
	case "iso88599", "latin5":
		return encodingLATIN5
	case "iso885910", "latin6":
		return encodingLATIN6
	case "iso885913", "latin7":
		return encodingLATIN7
	case "iso885914", "latin8":
		return encodingLATIN8
	case "iso885915", "latin9":
		return encodingLATIN9
	case "iso885916", "latin10":
		return encodingLATIN10
	case "win1256", "windows1256":
		return encodingWIN1256
	case "abc", "tcvn", "tcvn5712", "vscii", "win1258", "windows1258":
		return encodingWIN1258
	case "alt", "win866", "windows866":
		return encodingWIN866
	case "win874", "windows874":
		return encodingWIN874
	case "koi8", "koi8r":
		return encodingKOI8R
	case "win", "win1251", "windows1251":
		return encodingWIN1251
	case "win1252", "windows1252":
		return encodingWIN1252
	case "iso88595":
		return encodingISO88595
	case "iso88596":
		return encodingISO88596
	case "iso88597":
		return encodingISO88597
	case "iso88598":
		return encodingISO88598
	case "win1250", "windows1250":
		return encodingWIN1250
	case "win1253", "windows1253":
		return encodingWIN1253
	case "win1254", "windows1254":
		return encodingWIN1254
	case "win1255", "windows1255":
		return encodingWIN1255
	case "win1257", "windows1257":
		return encodingWIN1257
	case "koi8u":
		return encodingKOI8U
	case "mskanji", "shiftjis", "sjis", "win932", "windows932":
		return encodingSJIS
	case "big5", "win950", "windows950":
		return encodingBIG5
	case "gbk", "win936", "windows936":
		return encodingGBK
	case "uhc", "win949", "windows949":
		return encodingUHC
	case "gb18030":
		return encodingGB18030
	case "johab":
		return encodingJOHAB
	case "shiftjis2004":
		return encodingSHIFTJIS2004
	default:
		return -1
	}
}

// Name returns the canonical release name, or empty for an invalid ID.
func Name(id int) string {
	if id < 0 || id >= Count {
		return ""
	}
	return names[id]
}
