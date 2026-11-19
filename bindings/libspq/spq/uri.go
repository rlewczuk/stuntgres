package spq

import (
	"errors"
	"strconv"
	"strings"
)

func parseURI(uri string) ([]Option, error) {
	options := newOptions()
	pos := len("postgresql://")
	if strings.HasPrefix(uri, "postgres://") {
		pos = len("postgres://")
	}
	// Split structural bytes before decoding any component.
	end := len(uri)
	if slash := strings.IndexByte(uri[pos:], '/'); slash >= 0 {
		end = pos + slash
	}
	if at := strings.IndexByte(uri[pos:end], '@'); at >= 0 {
		info := uri[pos : pos+at]
		user, password, hasPassword := strings.Cut(info, ":")
		if user != "" {
			value, err := uriDecode(user)
			if err != nil {
				return nil, err
			}
			setOption(options, "user", value)
		}
		if hasPassword && password != "" {
			value, err := uriDecode(password)
			if err != nil {
				return nil, err
			}
			setOption(options, "password", value)
		}
		pos += at + 1
	}

	var hosts, ports strings.Builder
	for {
		start := pos
		var host string
		if pos < len(uri) && uri[pos] == '[' {
			pos++
			close := strings.IndexByte(uri[pos:], ']')
			if close < 0 {
				return nil, errors.New(`end of string reached when looking for matching "]" in IPv6 host address in URI: "` + uri + `"`)
			}
			if close == 0 {
				return nil, errors.New(`IPv6 host address may not be empty in URI: "` + uri + `"`)
			}
			host = uri[pos : pos+close]
			pos += close + 1
			if pos < len(uri) && !strings.ContainsRune(":/?,", rune(uri[pos])) {
				return nil, errors.New(`unexpected character "` + uri[pos:pos+1] + `" at position ` + strconv.Itoa(pos+1) + ` in URI (expected ":" or "/"): "` + uri + `"`)
			}
		} else {
			for pos < len(uri) && !strings.ContainsRune(":/?,", rune(uri[pos])) {
				pos++
			}
			host = uri[start:pos]
		}
		hosts.WriteString(host)
		if pos < len(uri) && uri[pos] == ':' {
			pos++
			start = pos
			for pos < len(uri) && !strings.ContainsRune("/?,", rune(uri[pos])) {
				pos++
			}
			ports.WriteString(uri[start:pos])
		}
		if pos == len(uri) || uri[pos] != ',' {
			break
		}
		hosts.WriteByte(',')
		ports.WriteByte(',')
		pos++
	}
	for _, component := range []struct{ key, text string }{
		{"host", hosts.String()},
		{"port", ports.String()},
	} {
		if component.text != "" {
			value, err := uriDecode(component.text)
			if err != nil {
				return nil, err
			}
			setOption(options, component.key, value)
		}
	}
	if pos < len(uri) && uri[pos] == '/' {
		pos++
		start := pos
		for pos < len(uri) && uri[pos] != '?' {
			pos++
		}
		if pos > start {
			value, err := uriDecode(uri[start:pos])
			if err != nil {
				return nil, err
			}
			setOption(options, "dbname", value)
		}
	}
	if pos < len(uri) && uri[pos] == '?' {
		pos++
		for pos < len(uri) {
			end := pos
			for end < len(uri) && uri[end] != '&' {
				end++
			}
			key, value, found := strings.Cut(uri[pos:end], "=")
			if !found {
				return nil, errors.New(`missing key/value separator "=" in URI query parameter: "` + key + `"`)
			}
			if strings.Contains(value, "=") {
				return nil, errors.New(`extra key/value separator "=" in URI query parameter: "` + key + `"`)
			}
			key, err := uriDecode(key)
			if err != nil {
				return nil, err
			}
			value, err = uriDecode(value)
			if err != nil {
				return nil, err
			}
			if key == "ssl" && value == "true" {
				key, value = "sslmode", "require"
			}
			if err := setOption(options, key, value); err != nil {
				return nil, errors.New(`invalid URI query parameter: "` + key + `"`)
			}
			pos = end + 1
		}
	}
	return options, nil
}

func uriDecode(s string) (string, error) {
	text := strings.Trim(s, " ")
	if !strings.ContainsAny(text, "% ") {
		return text, nil
	}
	var decoded strings.Builder
	decoded.Grow(len(text))
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ':
			return "", errors.New(`unexpected spaces found in "` + s + `", use percent-encoded spaces (%20) instead`)
		case '%':
			if i+2 >= len(text) {
				return "", errors.New(`invalid percent-encoded token: "` + s + `"`)
			}
			value := byte(0)
			for j := 1; j <= 2; j++ {
				c := text[i+j]
				var digit byte
				switch {
				case c >= '0' && c <= '9':
					digit = c - '0'
				case c >= 'a' && c <= 'f':
					digit = c - 'a' + 10
				case c >= 'A' && c <= 'F':
					digit = c - 'A' + 10
				default:
					return "", errors.New(`invalid percent-encoded token: "` + s + `"`)
				}
				value = value*16 + digit
			}
			if value == 0 {
				return "", errors.New(`forbidden value %00 in percent-encoded value: "` + s + `"`)
			}
			decoded.WriteByte(value)
			i += 2
		default:
			decoded.WriteByte(text[i])
		}
	}
	return decoded.String(), nil
}
