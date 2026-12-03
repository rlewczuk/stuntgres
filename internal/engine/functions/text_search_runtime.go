package functions

import (
	"context"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/fts"
	"stuntgres/internal/sqltype"
)

// TextSearchRuntime is what the text-search function nodes of this package
// call on the statement: conversion to tsvector and tsquery, headlines, query
// rewrite, dictionary lexize and parser lookup. ts_stat and ts_debug use
// FTSInspectionRuntime.
type TextSearchRuntime interface {
	ConvertTextSearch(context.Context, fts.ConversionKind, bool, sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
	ConvertJSONTextSearch(context.Context, bool, sqltype.Value, sqltype.Value, sqltype.Value, bool, *sqltype.Descriptor) (sqltype.Value, error)
	CurrentTextSearchConfig(context.Context, *sqltype.Descriptor) (sqltype.Value, error)
	HeadlineTextSearch(context.Context, bool, sqltype.Value, sqltype.Value, sqltype.Value, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
	RewriteQuerySQL(sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
	LexizeDictionary(sqltype.Value, string, *sqltype.Descriptor) (sqltype.Value, error)
	ResolveFTSParser(sqltype.Value) (fts.ParserRuntime, error)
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
