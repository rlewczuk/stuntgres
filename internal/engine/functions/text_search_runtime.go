package functions

import "stuntgres/internal/engine/expr"

// TextSearchRuntime is what the text-search function nodes of this package
// call on the statement: conversion to tsvector and tsquery, headlines, query
// rewrite, dictionary lexize and parser lookup. ts_stat and ts_debug use
// FTSInspectionRuntime.
type TextSearchRuntime interface {
	FTSConversionRuntime
	FTSHeadlineRuntime
	FTSQueryRuntime
	DictionaryRuntime
	FTSParserRuntime
}

// TextSearchHost is a function host that hands out its TextSearchRuntime
// without allocating.
type TextSearchHost interface{ TextSearch() TextSearchRuntime }

// textSearchRuntime is the TextSearchRuntime of c's function host; false when
// c has no live statement.
func textSearchRuntime(c expr.Context) (TextSearchRuntime, bool) {
	host, ok := c.FunctionHost().(TextSearchHost)
	if !ok {
		return nil, false
	}
	return host.TextSearch(), true
}
