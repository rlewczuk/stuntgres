package spq

// ClientEncoding returns the current client encoding ID, or -1 unless the connection is OK.
func (c *Conn) ClientEncoding() int {
	if c.status != ConnectionOK {
		return -1
	}
	return c.clientEnc
}

// ClientEncodingStatement builds SET client_encoding, replacing auto with UTF8.
// Names of 101 bytes or more are rejected; other names are inserted unchanged.
func ClientEncodingStatement(encoding string) (string, bool) {
	if encoding == "auto" {
		encoding = "UTF8"
	}
	if len(encoding) >= 101 {
		return "", false
	}
	return "set client_encoding to '" + encoding + "'", true
}
