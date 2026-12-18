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
		{p_isEOF, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '<', a_PUSH, tps_InTagFirst, tokenNone, documentNoSpecial},
		{p_isignore, 0, a_NEXT, tps_InSpace, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InAsciiWord, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InUnsignedInt, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InSignedIntFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '+', a_PUSH, tps_InSignedIntFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '&', a_PUSH, tps_InXMLEntityFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '~', a_PUSH, tps_InFileTwiddle, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InPathFirstFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InSpace, tokenNone, documentNoSpecial},
	},
	tps_InNumWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenNumWord, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenNumWordFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenNumWord, documentNoSpecial},
	},
	tps_InAsciiWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenAsciiWord, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenAsciiWordFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InProtocolFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InWord, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenAsciiWord, documentNoSpecial},
	},
	tps_InWord: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenWord, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenWordFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenWord, documentNoSpecial},
	},
	tps_InUnsignedInt: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenUint, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InUDecimalFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_PUSH, tps_InHost, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenUint, documentNoSpecial},
	},
	tps_InSignedIntFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT | a_CLEAR, tps_InSignedInt, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InSignedInt: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenInt, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InDecimalFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenInt, documentNoSpecial},
	},
	tps_InSpace: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_iseqC, '<', a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_isignore, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_iseqC, '+', a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_iseqC, '&', a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_iseqC, '/', a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
		{p_isnotalnum, 0, a_NEXT, tps_InSpace, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenBlank, documentNoSpecial},
	},
	tps_InUDecimalFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InUDecimal, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InUDecimal: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenFloat, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InUDecimal, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVersionFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenFloat, documentNoSpecial},
	},
	tps_InDecimalFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InDecimal, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InDecimal: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenFloat, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InDecimal, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVerVersion, tokenNone, documentNoSpecial},
		{p_iseqC, 'e', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'E', a_PUSH, tps_InMantissaFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenFloat, documentNoSpecial},
	},
	tps_InVerVersion: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_RERUN, tps_InSVerVersion, tokenNone, specialVerVersion},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InSVerVersion: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_BINGO | a_CLRALL, tps_InUnsignedInt, tokenBlank, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InVersionFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InVersion, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InVersion: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenVersion, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InVersion, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InVersionFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenVersion, documentNoSpecial},
	},
	tps_InMantissaFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InMantissa, tokenNone, documentNoSpecial},
		{p_iseqC, '+', a_NEXT, tps_InMantissaSign, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InMantissaSign, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InMantissaSign: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InMantissa, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InMantissa: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenSFloat, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InMantissa, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenSFloat, documentNoSpecial},
	},
	tps_InXMLEntityFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '#', a_NEXT, tps_InXMLEntityNumFirst, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntity: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InXMLEntity, tokenNone, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntityNumFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, 'x', a_NEXT, tps_InXMLEntityHexNumFirst, tokenNone, documentNoSpecial},
		{p_iseqC, 'X', a_NEXT, tps_InXMLEntityHexNumFirst, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InXMLEntityNum, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntityHexNumFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isxdigit, 0, a_NEXT, tps_InXMLEntityHexNum, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntityNum: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InXMLEntityNum, tokenNone, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntityHexNum: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isxdigit, 0, a_NEXT, tps_InXMLEntityHexNum, tokenNone, documentNoSpecial},
		{p_iseqC, ';', a_NEXT, tps_InXMLEntityEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLEntityEnd: {
		{documentAlways, 0, a_BINGO | a_CLEAR, tps_Base, tokenEntity, documentNoSpecial},
	},
	tps_InTagFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InTagCloseFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '!', a_PUSH, tps_InCommentFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '?', a_PUSH, tps_InXMLBegin, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_PUSH, tps_InTagName, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InTagName, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InTagName, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InXMLBegin: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, 'x', a_NEXT, tps_InTag, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTagCloseFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InTagName, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTagName: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InTagBeginEnd, tokenNone, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, tokenNone, specialTags},
		{p_isspace, 0, a_NEXT, tps_InTag, tokenNone, specialTags},
		{p_isalnum, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTagBeginEnd: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTag: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InTagEnd, tokenNone, specialTags},
		{p_iseqC, '\'', a_NEXT, tps_InTagEscapeK, tokenNone, documentNoSpecial},
		{p_iseqC, '"', a_NEXT, tps_InTagEscapeKK, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '=', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '#', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '&', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '?', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '%', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '~', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_isspace, 0, a_NEXT, tps_Null, tokenNone, specialTags},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTagEscapeK: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '\\', a_PUSH, tps_InTagBackSleshed, tokenNone, documentNoSpecial},
		{p_iseqC, '\'', a_NEXT, tps_InTag, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InTagEscapeK, tokenNone, documentNoSpecial},
	},
	tps_InTagEscapeKK: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '\\', a_PUSH, tps_InTagBackSleshed, tokenNone, documentNoSpecial},
		{p_iseqC, '"', a_NEXT, tps_InTag, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InTagEscapeKK, tokenNone, documentNoSpecial},
	},
	tps_InTagBackSleshed: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_MERGE, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InTagEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, tokenTag, documentNoSpecial},
	},
	tps_InCommentFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCommentLast, tokenNone, documentNoSpecial},
		{p_iseqC, 'D', a_NEXT, tps_InTag, tokenNone, documentNoSpecial},
		{p_iseqC, 'd', a_NEXT, tps_InTag, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InCommentLast: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InComment, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InComment: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCloseCommentFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InCloseCommentFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InCloseCommentLast, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InComment, tokenNone, documentNoSpecial},
	},
	tps_InCloseCommentLast: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '>', a_NEXT, tps_InCommentEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_NEXT, tps_InComment, tokenNone, documentNoSpecial},
	},
	tps_InCommentEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, tokenTag, documentNoSpecial},
	},
	tps_InHostFirstDomain: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomainSecond, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHostDomainSecond: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomain, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHostDomain: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_Base, tokenHost, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHostDomain, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHost, tokenNone, documentNoSpecial},
		{p_iseqC, ':', a_PUSH, tps_InPortFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isstophost, 0, a_BINGO | a_CLRALL, tps_InURLPathStart, tokenHost, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFURL, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, tokenHost, documentNoSpecial},
	},
	tps_InPortFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InPort, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InPort: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_Base, tokenHost, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InPort, tokenNone, documentNoSpecial},
		{p_isstophost, 0, a_BINGO | a_CLRALL, tps_InURLPathStart, tokenHost, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFURL, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, tokenHost, documentNoSpecial},
	},
	tps_InHostFirstAN: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHost, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHost: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHost, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHost, tokenNone, documentNoSpecial},
		{p_iseqC, '@', a_PUSH, tps_InEmail, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InHostFirstDomain, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_PUSH, tps_InHostFirstAN, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InEmail: {
		{p_isstophost, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_ishost, 0, a_BINGO | a_CLRALL, tps_Base, tokenEmail, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InFileFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '~', a_PUSH, tps_InFileTwiddle, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InFileTwiddle: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InPathFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathSecond, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InPathFirstFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_NEXT, tps_InPathSecond, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InFileFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InPathSecond: {
		{p_isEOF, 0, a_BINGO | a_CLEAR, tps_Base, tokenFile, documentNoSpecial},
		{p_iseqC, '/', a_NEXT | a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_BINGO | a_CLEAR, tps_Base, tokenFile, documentNoSpecial},
		{p_isspace, 0, a_BINGO | a_CLEAR, tps_Base, tokenFile, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InFile: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenFile, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '.', a_PUSH, tps_InFileNext, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_NEXT, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_PUSH, tps_InFileFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenFile, documentNoSpecial},
	},
	tps_InFileNext: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_CLEAR, tps_InFile, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_CLEAR, tps_InFile, tokenNone, documentNoSpecial},
		{p_iseqC, '_', a_CLEAR, tps_InFile, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InURLPathFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isurlchar, 0, a_NEXT, tps_InURLPath, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InURLPathStart: {
		{documentAlways, 0, a_NEXT, tps_InURLPath, tokenNone, documentNoSpecial},
	},
	tps_InURLPath: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenURLPath, documentNoSpecial},
		{p_isurlchar, 0, a_NEXT, tps_InURLPath, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_Base, tokenURLPath, documentNoSpecial},
	},
	tps_InFURL: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isURLPath, 0, a_BINGO | a_CLRALL, tps_Base, tokenURL, specialFURL},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InProtocolFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InProtocolSecond, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InProtocolSecond: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_iseqC, '/', a_NEXT, tps_InProtocolEnd, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InProtocolEnd: {
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_Base, tokenProtocol, documentNoSpecial},
	},
	tps_InHyphenAsciiWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWord, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHyphenAsciiWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenAsciiHword, specialHyphen},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWord, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenAsciiWordFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenAsciiHword, specialHyphen},
	},
	tps_InHyphenWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHyphenWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenHword, specialHyphen},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenWordFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenHword, specialHyphen},
	},
	tps_InHyphenNumWordFirst: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHyphenNumWord: {
		{p_isEOF, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenNumHword, specialHyphen},
		{p_isalnum, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InHyphenNumWordFirst, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO | a_CLRALL, tps_InParseHyphen, tokenNumHword, specialHyphen},
	},
	tps_InHyphenDigitLookahead: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenDigitLookahead, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWord, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InParseHyphen: {
		{p_isEOF, 0, a_RERUN, tps_Base, tokenNone, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWordPart, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_PUSH, tps_InHyphenUnsignedInt, tokenNone, documentNoSpecial},
		{p_iseqC, '-', a_PUSH, tps_InParseHyphenHyphen, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_RERUN, tps_Base, tokenNone, documentNoSpecial},
	},
	tps_InParseHyphenHyphen: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isalnum, 0, a_BINGO | a_CLEAR, tps_InParseHyphen, tokenBlank, documentNoSpecial},
		{p_isspecial, 0, a_BINGO | a_CLEAR, tps_InParseHyphen, tokenBlank, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
	tps_InHyphenWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenHwordPart, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWordPart, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, tokenHwordPart, documentNoSpecial},
	},
	tps_InHyphenAsciiWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenHwordAsciiPart, documentNoSpecial},
		{p_isasclet, 0, a_NEXT, tps_InHyphenAsciiWordPart, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_NEXT, tps_InHyphenWordPart, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenWordPart, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, tokenHwordAsciiPart, documentNoSpecial},
	},
	tps_InHyphenNumWordPart: {
		{p_isEOF, 0, a_BINGO, tps_Base, tokenHwordNumPart, documentNoSpecial},
		{p_isalnum, 0, a_NEXT, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_NEXT, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_BINGO, tps_InParseHyphen, tokenHwordNumPart, documentNoSpecial},
	},
	tps_InHyphenUnsignedInt: {
		{p_isEOF, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
		{p_isdigit, 0, a_NEXT, tps_Null, tokenNone, documentNoSpecial},
		{p_isalpha, 0, a_CLEAR, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{p_isspecial, 0, a_CLEAR, tps_InHyphenNumWordPart, tokenNone, documentNoSpecial},
		{documentAlways, 0, a_POP, tps_Null, tokenNone, documentNoSpecial},
	},
}
