package settings

import "stuntgres/internal/sqlstate"

func normalizeBackslashQuote(input string) (string, *sqlstate.Error, error) {
	key := FoldName(input)
	if alias, ok := lookupBehavior("backslash_quote").EnumAliases[key]; ok {
		return alias, nil, nil
	}
	return "", nil, (Definition{Name: "backslash_quote"}).invalid(input, "Available values: safe_encoding, on, off.")
}
