package index

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/parser"
)

const brinWidthPrefix = "stuntgres-brin-width-v1 "

// BrinWidthReplay preserves effective storage width independently of reloptions.
type BrinWidthReplay struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Width  int    `json:"width"`
}

func (r BrinWidthReplay) Qualified() string {
	return catalog.QuoteIdentifier(r.Schema) + "." + catalog.QuoteIdentifier(r.Name)
}
func (r BrinWidthReplay) Validate() error {
	if r.Schema == "" || r.Name == "" || r.Width < 1 || r.Width > 131072 {
		return fmt.Errorf("stuntgres: invalid BRIN effective width record")
	}
	return nil
}
func (r BrinWidthReplay) Comment() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	data, err := json.Marshal(r)
	return "-- " + brinWidthPrefix + string(data) + "\n", err
}
func DecodeBrinWidth(comment string) (BrinWidthReplay, bool, error) {
	var r BrinWidthReplay
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(comment), "--"))
	if !strings.HasPrefix(text, "stuntgres-brin-width-") {
		return r, false, nil
	}
	if !strings.HasPrefix(text, brinWidthPrefix) {
		return r, true, fmt.Errorf("stuntgres: invalid BRIN effective width record")
	}
	decoder := json.NewDecoder(strings.NewReader(strings.TrimPrefix(text, brinWidthPrefix)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return r, true, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return r, true, fmt.Errorf("stuntgres: trailing BRIN effective width record")
	}
	return r, true, r.Validate()
}

// BrinRestoreCall recognizes exactly the generated typed scalar shape. It does
// not admit table sources, parameters, labels, additional targets or expressions.
func BrinRestoreCall(s *parser.Select) (string, bool) {
	if s == nil || len(s.With) != 0 || s.WithRecursive || s.From != nil || s.Values != nil || s.Where != nil || s.GroupBy != nil || s.Having != nil || len(s.Windows) != 0 || s.Order != nil || s.Into != nil || len(s.Locking) != 0 || s.Bounds != nil || s.Distinct != nil || s.Set != nil || s.Parenthesized || len(s.Targets) != 1 {
		return "", false
	}
	for _, label := range s.Labels {
		if label.Text != "" {
			return "", false
		}
	}
	call, ok := s.Targets[0].(parser.FunctionExpr)
	if !ok || len(call.Name.Parts) != 2 || call.Name.Parts[0].Text != "pg_catalog" || call.Name.Parts[1].Text != "brin_desummarize_range" || len(call.Args) != 2 || len(call.ArgNames) != 0 || call.Variadic || call.Window != nil || call.Star || call.Distinct || call.All || len(call.Order) != 0 || call.Filter != nil || call.ResolutionOnly {
		return "", false
	}
	literal := func(raw parser.Expr, typ string) (parser.Value, bool) {
		cast, ok := raw.(parser.CastExpr)
		if !ok {
			return parser.Value{}, false
		}
		t := cast.TypeName
		if t.Name != typ || t.Schema == nil || t.Schema.Text != "pg_catalog" || len(t.Modifiers) != 0 || t.Setof || len(t.ArrayBounds) != 0 {
			return parser.Value{}, false
		}
		v, ok := cast.Child.(parser.LiteralExpr)
		return v.Value, ok
	}
	name, ok := literal(call.Args[0], "regclass")
	if !ok || name.Kind != parser.StringValue || name.Text == "" {
		return "", false
	}
	block, ok := literal(call.Args[1], "int8")
	if !ok || block.Kind != parser.IntegerValue || block.Integer < 0 || block.Integer > 4294967294 {
		return "", false
	}
	return name.Text, true
}
