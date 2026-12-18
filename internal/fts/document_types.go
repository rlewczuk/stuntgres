package fts

const (
	tokenNone           = 0
	tokenAsciiWord      = 1
	tokenWord           = 2
	tokenNumWord        = 3
	tokenEmail          = 4
	tokenURL            = 5
	tokenHost           = 6
	tokenSFloat         = 7
	tokenVersion        = 8
	tokenHwordNumPart   = 9
	tokenHwordPart      = 10
	tokenHwordAsciiPart = 11
	tokenBlank          = 12
	tokenTag            = 13
	tokenProtocol       = 14
	tokenNumHword       = 15
	tokenAsciiHword     = 16
	tokenHword          = 17
	tokenURLPath        = 18
	tokenFile           = 19
	tokenFloat          = 20
	tokenInt            = 21
	tokenUint           = 22
	tokenEntity         = 23
)

var documentTokenTypes = [23]struct {
	Kind        int32
	Alias       string
	Description string
}{
	{tokenAsciiWord, "asciiword", "Word, all ASCII"},
	{tokenWord, "word", "Word, all letters"},
	{tokenNumWord, "numword", "Word, letters and digits"},
	{tokenEmail, "email", "Email address"},
	{tokenURL, "url", "URL"},
	{tokenHost, "host", "Host"},
	{tokenSFloat, "sfloat", "Scientific notation"},
	{tokenVersion, "version", "Version number"},
	{tokenHwordNumPart, "hword_numpart", "Hyphenated word part, letters and digits"},
	{tokenHwordPart, "hword_part", "Hyphenated word part, all letters"},
	{tokenHwordAsciiPart, "hword_asciipart", "Hyphenated word part, all ASCII"},
	{tokenBlank, "blank", "Space symbols"},
	{tokenTag, "tag", "XML tag"},
	{tokenProtocol, "protocol", "Protocol head"},
	{tokenNumHword, "numhword", "Hyphenated word, letters and digits"},
	{tokenAsciiHword, "asciihword", "Hyphenated word, all ASCII"},
	{tokenHword, "hword", "Hyphenated word, all letters"},
	{tokenURLPath, "url_path", "URL path"},
	{tokenFile, "file", "File or path name"},
	{tokenFloat, "float", "Decimal notation"},
	{tokenInt, "int", "Signed integer"},
	{tokenUint, "uint", "Unsigned integer"},
	{tokenEntity, "entity", "XML entity"},
}

// DocumentTypes returns the default parser's fixed token-ID ordered inventory.
func DocumentTypes() [23]struct{ Alias, Description string } {
	var types [23]struct{ Alias, Description string }
	for i, t := range documentTokenTypes {
		types[i].Alias, types[i].Description = t.Alias, t.Description
	}
	return types
}
