package spq

import (
	"errors"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

type target struct {
	user, database, host, port, password, optionsText string
	cluster                                           string
}

func resolve(options []Option) (target, error) {
	var result target
	var hostaddr string
	for _, option := range options {
		if option.Val == nil {
			continue
		}
		switch option.Keyword {
		case "user":
			result.user = *option.Val
		case "dbname":
			result.database = *option.Val
		case "host":
			result.host = *option.Val
		case "hostaddr":
			hostaddr = *option.Val
		case "port":
			result.port = *option.Val
		case "password":
			result.password = *option.Val
		case "options":
			result.optionsText = *option.Val
		}
	}
	if result.user == "" {
		result.user = "postgres"
	}
	result.user = clipName(result.user)
	if result.database == "" {
		result.database = result.user
	}
	result.database = clipName(result.database)
	if result.host == "" {
		result.host = hostaddr
	}
	if result.host == "" {
		result.host = "localhost"
	}
	result.host, _, _ = strings.Cut(result.host, ",")
	result.port, _, _ = strings.Cut(result.port, ",")
	if result.port == "" {
		result.port = "5432"
	}
	number := 0
	for i := range len(result.port) {
		c := result.port[i]
		if c < '0' || c > '9' || number > (65535-int(c-'0'))/10 {
			return target{}, errors.New(`invalid port number: "` + result.port + `"`)
		}
		number = number*10 + int(c-'0')
	}
	if number == 0 {
		return target{}, errors.New(`invalid port number: "` + result.port + `"`)
	}
	result.cluster = result.host + ":" + result.port
	return result, nil
}

func clipName(s string) string {
	if len(s) <= 63 {
		return s
	}
	end := 63
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// StartupSettings returns settings from options, overridden by nonempty explicit
// application and encoding keywords. It adds no session defaults.
func StartupSettings(options []Option) (map[string]string, error) {
	var text, application, fallback, encoding string
	for _, option := range options {
		if option.Val == nil {
			continue
		}
		switch option.Keyword {
		case "options":
			text = *option.Val
		case "application_name":
			application = *option.Val
		case "fallback_application_name":
			fallback = *option.Val
		case "client_encoding":
			encoding = *option.Val
		}
	}
	failure := func(message string) (map[string]string, error) {
		return nil, &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "08P01", Message: message}
	}
	// Complete tokenization first: a trailing escape takes precedence over
	// errors in any earlier token. Unescaped tokens borrow the original text.
	var tokens []string
	for pos := 0; pos < len(text); {
		if isSpace(text[pos]) {
			pos++
			continue
		}
		start := pos
		var token strings.Builder
		escaped := false
		for pos < len(text) && !isSpace(text[pos]) {
			if text[pos] == '\\' {
				if !escaped {
					token.WriteString(text[start:pos])
					escaped = true
				}
				pos++
				if pos == len(text) {
					return failure("unterminated escape in startup options")
				}
				token.WriteByte(text[pos])
			} else if escaped {
				token.WriteByte(text[pos])
			}
			pos++
		}
		if escaped {
			tokens = append(tokens, token.String())
		} else {
			tokens = append(tokens, text[start:pos])
		}
	}
	settings := make(map[string]string)
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		var setting string
		switch {
		case token == "-c":
			i++
			if i == len(tokens) {
				return failure("missing setting in startup options")
			}
			setting = tokens[i]
		case strings.HasPrefix(token, "-c"):
			setting = token[2:]
		case strings.HasPrefix(token, "--"):
			setting = token[2:]
		default:
			return failure("unsupported startup option")
		}
		name, value, found := strings.Cut(setting, "=")
		if !found || name == "" {
			return failure("invalid setting in startup options")
		}
		// Unicode case mapping would change setting names outside ASCII.
		for j := range len(name) {
			if name[j] >= 'A' && name[j] <= 'Z' {
				folded := []byte(name)
				for k := j; k < len(folded); k++ {
					if folded[k] >= 'A' && folded[k] <= 'Z' {
						folded[k] += 'a' - 'A'
					}
				}
				name = string(folded)
				break
			}
		}
		settings[name] = value
	}
	if application == "" {
		application = fallback
	}
	if application != "" {
		settings["application_name"] = application
	}
	if encoding != "" {
		if encoding == "auto" {
			encoding = "UTF8"
		}
		settings["client_encoding"] = encoding
	}
	return settings, nil
}
