package exec

import (
	"context"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

func FailingRowDetail(
	row []sqltype.Value,
	output sqltype.OutputEnvironment,
	columns []catalog.Column,
	visible []int,
	relation *catalog.Relation,
) (string, error) {
	var b strings.Builder
	b.WriteString("Failing row contains (")
	if columns != nil {
		for i, index := range visible {
			if i != 0 {
				b.WriteString(", ")
			}
			b.WriteString(columns[index].Name)
		}
		b.WriteString(") = (")
	}
	count := len(row)
	if columns != nil {
		count = len(visible)
	}
	for i := range count {
		index := i
		if columns != nil {
			index = visible[i]
		}
		value := row[index]
		if i != 0 {
			b.WriteString(", ")
		}
		if relation != nil {
			if definition, ok := relation.ColumnMeta.Generations[relation.Attributes[index]]; ok && definition.Kind == catalog.GenerationVirtual {
				b.WriteString("virtual")
				continue
			}
		}
		if err := WriteDiagnosticValue(context.Background(), &b, value, output); err != nil {
			return "", err
		}
	}
	b.WriteString(").")
	return b.String(), nil
}

func WriteDiagnosticValue(ctx context.Context, b *strings.Builder, value sqltype.Value, output sqltype.OutputEnvironment) error {
	if value.IsNull() {
		b.WriteString("null")
		return nil
	}
	text, err := value.Type().OutputWithEnvironment(ctx, value, output)
	if err != nil {
		return err
	}
	if len(text) > 64 {
		n := 64
		for !utf8.RuneStart(text[n]) {
			n--
		}
		b.WriteString(text[:n])
		b.WriteString("...")
	} else {
		b.WriteString(text)
	}
	return nil
}
