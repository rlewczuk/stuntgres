package xml

func defaultParsePolicy(collect bool) parsePolicy {
	return parsePolicy{collect: collect}
}

func serializeParsePolicy(indent bool) parsePolicy {
	return parsePolicy{collect: indent, ignoreBlanks: indent}
}

// legacyXPathParsePolicy is shared by legacy scalar/table XPath and the
// external XSLT module reader.
func legacyXPathParsePolicy() parsePolicy {
	return parsePolicy{
		collect:               true,
		strictNamespaces:      true,
		strictValidity:        true,
		omitDefaultAttributes: true,
		documentContext:       true,
		legacyDiagnostics:     true,
	}
}

func xpathDocumentParsePolicy() parsePolicy {
	return parsePolicy{
		collect:               true,
		strictNamespaces:      true,
		strictValidity:        true,
		preserveEntities:      true,
		omitDefaultAttributes: true,
		documentContext:       true,
	}
}

func xsltReaderParsePolicy() parsePolicy {
	return parsePolicy{
		collect:               true,
		strictNamespaces:      true,
		strictValidity:        true,
		omitDefaultAttributes: true,
		legacyDiagnostics:     true,
		xsltReader:            true,
	}
}
