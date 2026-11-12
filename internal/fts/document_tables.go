// Ordered states and actions ported from PostgreSQL REL_18_6's
// src/backend/tsearch/wparser_def.c (PostgreSQL License).
package fts

type documentState uint8

const (
	tps_Base documentState = iota
	tps_InNumWord
	tps_InAsciiWord
	tps_InWord
	tps_InUnsignedInt
	tps_InSignedIntFirst
	tps_InSignedInt
	tps_InSpace
	tps_InUDecimalFirst
	tps_InUDecimal
	tps_InDecimalFirst
	tps_InDecimal
	tps_InVerVersion
	tps_InSVerVersion
	tps_InVersionFirst
	tps_InVersion
	tps_InMantissaFirst
	tps_InMantissaSign
	tps_InMantissa
	tps_InXMLEntityFirst
	tps_InXMLEntity
	tps_InXMLEntityNumFirst
	tps_InXMLEntityNum
	tps_InXMLEntityHexNumFirst
	tps_InXMLEntityHexNum
	tps_InXMLEntityEnd
	tps_InTagFirst
	tps_InXMLBegin
	tps_InTagCloseFirst
	tps_InTagName
	tps_InTagBeginEnd
	tps_InTag
	tps_InTagEscapeK
	tps_InTagEscapeKK
	tps_InTagBackSleshed
	tps_InTagEnd
	tps_InCommentFirst
	tps_InCommentLast
	tps_InComment
	tps_InCloseCommentFirst
	tps_InCloseCommentLast
	tps_InCommentEnd
	tps_InHostFirstDomain
	tps_InHostDomainSecond
	tps_InHostDomain
	tps_InPortFirst
	tps_InPort
	tps_InHostFirstAN
	tps_InHost
	tps_InEmail
	tps_InFileFirst
	tps_InFileTwiddle
	tps_InPathFirst
	tps_InPathFirstFirst
	tps_InPathSecond
	tps_InFile
	tps_InFileNext
	tps_InURLPathFirst
	tps_InURLPathStart
	tps_InURLPath
	tps_InFURL
	tps_InProtocolFirst
	tps_InProtocolSecond
	tps_InProtocolEnd
	tps_InHyphenAsciiWordFirst
	tps_InHyphenAsciiWord
	tps_InHyphenWordFirst
	tps_InHyphenWord
	tps_InHyphenNumWordFirst
	tps_InHyphenNumWord
	tps_InHyphenDigitLookahead
	tps_InParseHyphen
	tps_InParseHyphenHyphen
	tps_InHyphenWordPart
	tps_InHyphenAsciiWordPart
	tps_InHyphenNumWordPart
	tps_InHyphenUnsignedInt
	tps_Null
)

type documentPredicate uint8

const (
	documentAlways documentPredicate = iota
	p_isEOF
	p_isURLPath
	p_isalnum
	p_isalpha
	p_isasclet
	p_isdigit
	p_iseqC
	p_ishost
	p_isignore
	p_isnotalnum
	p_isspace
	p_isspecial
	p_isstophost
	p_isurlchar
	p_isxdigit
)

const (
	a_NEXT   uint8 = 0
	a_BINGO  uint8 = 1
	a_POP    uint8 = 2
	a_PUSH   uint8 = 4
	a_RERUN  uint8 = 8
	a_CLEAR  uint8 = 16
	a_MERGE  uint8 = 32
	a_CLRALL uint8 = 64
)

const (
	documentNoSpecial uint8 = iota
	specialTags
	specialFURL
	specialHyphen
	specialVerVersion
)

type documentAction struct {
	predicate documentPredicate
	c         byte
	flags     uint8
	to        documentState
	token     int32
	special   uint8
}

var documentActions = [...][]documentAction{
	tps_Base: {
		{p_isEOF, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '<', a_PUSH, tps_InTagFirst, 0, documentNoSpecial},
		{p_isignore, 0, a_NEXT, tps_InSpace, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InAsciiWord, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InUnsignedInt, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InSignedIntFirst, 0, documentNoSpecial},
		{p_iseqC, '+', a_PUSH, tps_InSignedIntFirst, 0, documentNoSpecial},
		{p_iseqC, '&', a_PUSH, tps_InXMLEntityFirst, 0, documentNoSpecial},
		{p_iseqC, '~', a_PUSH, tps_InFileTwiddle, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InPathFirstFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InSpace, 0, documentNoSpecial},
	},
	tps_InNumWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, 3, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenNumWordFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 3, documentNoSpecial},
	},
	tps_InAsciiWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, 1, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenAsciiWordFirst, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InProtocolFirst, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InWord, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 1, documentNoSpecial},
	},
	tps_InWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, 2, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenWordFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 2, documentNoSpecial},
	},
	tps_InUnsignedInt: {
		{p_isEOF, 0, a_BINGO, tps_Base, 22, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InUDecimalFirst, 0, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{p_isasclet, 0, a_PUSH, tps_InHost, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InNumWord, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 22, documentNoSpecial},
	},
	tps_InSignedIntFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT | a_CLEAR, tps_InSignedInt, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InSignedInt: {
		{p_isEOF, 0, a_BINGO, tps_Base, 21, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InDecimalFirst, 0, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 21, documentNoSpecial},
	},
	tps_InSpace: {
		{p_isEOF, 0, a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_iseqC, '<', a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_isignore, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_iseqC, '+', a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_iseqC, '&', a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_iseqC, '/', a_BINGO, tps_Base, 12, documentNoSpecial},
		{p_isnotalnum, 0, a_NEXT, tps_InSpace, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 12, documentNoSpecial},
	},
	tps_InUDecimalFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InUDecimal, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InUDecimal: {
		{p_isEOF, 0, a_BINGO, tps_Base, 20, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InUDecimal, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVersionFirst, 0, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 20, documentNoSpecial},
	},
	tps_InDecimalFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InDecimal, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InDecimal: {
		{p_isEOF, 0, a_BINGO, tps_Base, 20, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InDecimal, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVerVersion, 0, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 20, documentNoSpecial},
	},
	tps_InVerVersion: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_RERUN, tps_InSVerVersion, 0, specialVerVersion},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InSVerVersion: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_BINGO | a_CLRALL, tps_InUnsignedInt, 12, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
	},
	tps_InVersionFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InVersion, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InVersion: {
		{p_isEOF, 0, a_BINGO, tps_Base, 8, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InVersion, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVersionFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 8, documentNoSpecial},
	},
	tps_InMantissaFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InMantissa, 0, documentNoSpecial},
		{p_iseqC, '+', a_NEXT, tps_InMantissaSign, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InMantissaSign, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InMantissaSign: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InMantissa, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InMantissa: {
		{p_isEOF, 0, a_BINGO, tps_Base, 7, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InMantissa, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 7, documentNoSpecial},
	},
	tps_InXMLEntityFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '#', a_NEXT, tps_InXMLEntityNumFirst, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntity: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InXMLEntity, 0, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntityNumFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, 'x', a_NEXT, tps_InXMLEntityHexNumFirst, 0, documentNoSpecial},
		{p_iseqC, 'X', a_NEXT, tps_InXMLEntityHexNumFirst, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InXMLEntityNum, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntityHexNumFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isxdigit, 0, a_NEXT, tps_InXMLEntityHexNum, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntityNum: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InXMLEntityNum, 0, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntityHexNum: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isxdigit, 0, a_NEXT, tps_InXMLEntityHexNum, 0, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLEntityEnd: {
		{documentAlways, 0, a_BINGO | a_CLEAR, tps_Base, 23, documentNoSpecial},
	},
	tps_InTagFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InTagCloseFirst, 0, documentNoSpecial},
		{p_iseqC, '!', a_PUSH, tps_InCommentFirst, 0, documentNoSpecial},
		{p_iseqC, '?', a_PUSH, tps_InXMLBegin, 0, documentNoSpecial},
		{p_isasclet, 0, a_PUSH, tps_InTagName, 0, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InTagName, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InTagName, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InXMLBegin: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, 'x', a_NEXT, tps_InTag, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InTagCloseFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InTagName, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InTagName: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InTagBeginEnd, 0, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, 0, specialTags},
		{p_isspace, 0, a_NEXT, tps_InTag, 0, specialTags},
		{p_isalnum, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InTagBeginEnd: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InTag: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, 0, specialTags},
		{p_iseqC, '\'', a_NEXT, tps_InTagEscapeK, 0, documentNoSpecial},
		{p_iseqC, '"', a_NEXT, tps_InTagEscapeKK, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '=', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '#', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '&', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '?', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '%', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '~', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_isspace, 0, a_NEXT, tps_Null, 0, specialTags},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InTagEscapeK: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '\\', a_PUSH, tps_InTagBackSleshed, 0, documentNoSpecial},
		{p_iseqC, '\'', a_NEXT, tps_InTag, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InTagEscapeK, 0, documentNoSpecial},
	},
	tps_InTagEscapeKK: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '\\', a_PUSH, tps_InTagBackSleshed, 0, documentNoSpecial},
		{p_iseqC, '"', a_NEXT, tps_InTag, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InTagEscapeKK, 0, documentNoSpecial},
	},
	tps_InTagBackSleshed: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{documentAlways, 0, a_MERGE, tps_Null, 0, documentNoSpecial},
	},
	tps_InTagEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, 13, documentNoSpecial},
	},
	tps_InCommentFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCommentLast, 0, documentNoSpecial},
		{p_iseqC, 'D', a_NEXT, tps_InTag, 0, documentNoSpecial},
		{p_iseqC, 'd', a_NEXT, tps_InTag, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InCommentLast: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InComment, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InComment: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCloseCommentFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
	},
	tps_InCloseCommentFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCloseCommentLast, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InComment, 0, documentNoSpecial},
	},
	tps_InCloseCommentLast: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InCommentEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InComment, 0, documentNoSpecial},
	},
	tps_InCommentEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, 13, documentNoSpecial},
	},
	tps_InHostFirstDomain: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomainSecond, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHostDomainSecond: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomain, 0, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHostDomain: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_Base, 6, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomain, 0, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, 0, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InPortFirst, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{p_isdigit, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isstophost, 0, a_BINGO | a_CLRALL, tps_InURLPathStart, 6, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFURL, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, 6, documentNoSpecial},
	},
	tps_InPortFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InPort, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InPort: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_Base, 6, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InPort, 0, documentNoSpecial},
		{p_isstophost, 0, a_BINGO | a_CLRALL, tps_InURLPathStart, 6, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFURL, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, 6, documentNoSpecial},
	},
	tps_InHostFirstAN: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHost, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHost: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHost, 0, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InEmail: {
		{p_isstophost, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_ishost, 0, a_BINGO | a_CLRALL, tps_Base, 4, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InFileFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathFirst, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '~', a_PUSH, tps_InFileTwiddle, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InFileTwiddle: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InPathFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathSecond, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InPathFirstFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathSecond, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InPathSecond: {
		{p_isEOF, 0, a_BINGO | a_CLEAR, tps_Base, 19, documentNoSpecial},
		{p_iseqC, '/', a_NEXT | a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{p_iseqC, '/', a_BINGO | a_CLEAR, tps_Base, 19, documentNoSpecial},
		{p_isspace, 0, a_BINGO | a_CLEAR, tps_Base, 19, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InFile: {
		{p_isEOF, 0, a_BINGO, tps_Base, 19, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, 0, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 19, documentNoSpecial},
	},
	tps_InFileNext: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_CLEAR, tps_InFile, 0, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InFile, 0, documentNoSpecial},
		{p_iseqC, '_', a_CLEAR, tps_InFile, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InURLPathFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isurlchar, 0, a_NEXT, tps_InURLPath, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InURLPathStart: {
		{documentAlways, 0, a_NEXT, tps_InURLPath, 0, documentNoSpecial},
	},
	tps_InURLPath: {
		{p_isEOF, 0, a_BINGO, tps_Base, 18, documentNoSpecial},
		{p_isurlchar, 0, a_NEXT, tps_InURLPath, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, 18, documentNoSpecial},
	},
	tps_InFURL: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isURLPath, 0, a_BINGO | a_CLRALL, tps_Base, 5, specialFURL},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InProtocolFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InProtocolSecond, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InProtocolSecond: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InProtocolEnd, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InProtocolEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, 14, documentNoSpecial},
	},
	tps_InHyphenAsciiWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWord, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHyphenAsciiWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 16, specialHyphen},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWord, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenAsciiWordFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 16, specialHyphen},
	},
	tps_InHyphenWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHyphenWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 17, specialHyphen},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenWordFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 17, specialHyphen},
	},
	tps_InHyphenNumWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHyphenNumWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 15, specialHyphen},
		{p_isalnum, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenNumWordFirst, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, 15, specialHyphen},
	},
	tps_InHyphenDigitLookahead: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWord, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InParseHyphen: {
		{p_isEOF, 0, a_RERUN, tps_Base, 0, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWordPart, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, 0, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHyphenUnsignedInt, 0, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InParseHyphenHyphen, 0, documentNoSpecial},
		{documentAlways, 0, a_RERUN, tps_Base, 0, documentNoSpecial},
	},
	tps_InParseHyphenHyphen: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isalnum, 0, a_BINGO | a_CLEAR, tps_InParseHyphen, 12, documentNoSpecial},
		{p_isspecial, 0, a_BINGO | a_CLEAR, tps_InParseHyphen, 12, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
	tps_InHyphenWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, 10, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWordPart, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, 10, documentNoSpecial},
	},
	tps_InHyphenAsciiWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, 11, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWordPart, 0, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWordPart, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, 11, documentNoSpecial},
	},
	tps_InHyphenNumWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, 9, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, 9, documentNoSpecial},
	},
	tps_InHyphenUnsignedInt: {
		{p_isEOF, 0, a_POP, tps_Null, 0, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, 0, documentNoSpecial},
		{p_isalpha, 0, a_CLEAR, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{p_isspecial, 0, a_CLEAR, tps_InHyphenNumWordPart, 0, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, 0, documentNoSpecial},
	},
}
