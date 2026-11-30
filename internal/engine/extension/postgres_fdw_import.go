package extension

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
)

// PostgresFDWImportRequest is the stock callback's statement data, not its
// connection authority. The engine provides that separately after validation.
type PostgresFDWImportRequest struct {
	RemoteSchema, Server string
	Options              []catalog.ForeignOption
	Tables               []string
	Except               bool
}

type postgresFDWImportOptions struct {
	collate, defaults, generated, notNull bool
}

func parsePostgresFDWImportOptions(options []catalog.ForeignOption) (postgresFDWImportOptions, error) {
	r := postgresFDWImportOptions{collate: true, generated: true, notNull: true}
	for _, option := range options {
		var flag *bool
		switch option.Name {
		case "import_collate":
			flag = &r.collate
		case "import_default":
			flag = &r.defaults
		case "import_generated":
			flag = &r.generated
		case "import_not_null":
			flag = &r.notNull
		default:
			return r, sqlstate.New("HV00D", fmt.Sprintf(`invalid option "%s"`, option.Name))
		}
		switch {
		case equalImportBoolean(option.Value, "true"), equalImportBoolean(option.Value, "on"):
			*flag = true
		case equalImportBoolean(option.Value, "false"), equalImportBoolean(option.Value, "off"):
			*flag = false
		default:
			return r, sqlstate.New("42601", option.Name+" requires a Boolean value")
		}
	}
	return r, nil
}

func equalImportBoolean(value, word string) bool {
	// PostgreSQL folds ASCII here. Matching the byte length of an ASCII
	// word also rejects non-ASCII Unicode folds such as long s.
	return len(value) == len(word) && strings.EqualFold(value, word)
}

// ImportSchema discovers declarations through the core-owned transaction.
// It returns commands for the ordinary local binder; it never executes those
// commands or reads rows from the relations being imported.
func (*postgresFDWProvider) ImportSchema(
	ctx context.Context,
	r PostgresFDWImportRequest,
	enlist func(context.Context) (catalog.ForeignTransaction, error),
) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options, err := parsePostgresFDWImportOptions(r.Options)
	if err != nil {
		return nil, err
	}
	transaction, err := enlist(ctx)
	if err != nil {
		return nil, err
	}
	tx, ok := transaction.(*postgresFDWTransaction)
	if !ok || tx == nil || tx.lease == nil {
		return nil, errors.New("stuntgres: postgres_fdw import requires an active stock transaction")
	}
	conn := tx.connection()
	versionResult, err := postgresFDWImportQuery(ctx, conn, "SHOW server_version_num", 1)
	if err != nil {
		return nil, err
	}
	if versionResult.RowCount != 1 || versionResult.Cells[0].Null {
		return nil, errors.New("stuntgres: postgres_fdw remote server_version_num is missing")
	}
	version, err := strconv.Atoi(versionResult.Cells[0].Text)
	if err != nil || version <= 0 {
		return nil, errors.New("stuntgres: postgres_fdw remote server_version_num is invalid")
	}
	options.collate = options.collate && version >= 90100

	var schemaQuery strings.Builder
	schemaQuery.WriteString("SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = ")
	appendPostgresFDWImportLiteral(&schemaQuery, r.RemoteSchema)
	schema, err := postgresFDWImportQuery(ctx, conn, schemaQuery.String(), 1)
	if err != nil {
		return nil, err
	}
	if schema.RowCount == 0 {
		return nil, sqlstate.New("HV00Q", fmt.Sprintf(`schema "%s" is not present on foreign server "%s"`, r.RemoteSchema, r.Server))
	}
	if schema.RowCount != 1 {
		return nil, errors.New("stuntgres: postgres_fdw remote schema lookup returned multiple rows")
	}
	metadata, err := postgresFDWImportQuery(ctx, conn, postgresFDWImportCatalogSQL(r, options, version), postgresFDWImportWidth)
	if err != nil {
		return nil, err
	}
	return postgresFDWImportCommands(ctx, r, options, metadata.Cells)
}

func postgresFDWImportQuery(ctx context.Context, conn catalog.ExternalSQLConnection, query string, width int) (catalog.ExternalSQLResult, error) {
	results, err := conn.Execute(ctx, query)
	if err != nil {
		return catalog.ExternalSQLResult{}, postgresRemoteError(err, query)
	}
	if len(results) != 1 || !results[0].Tuple || len(results[0].Columns) != width {
		return catalog.ExternalSQLResult{}, fmt.Errorf("stuntgres: postgres_fdw import query %q did not return one %d-column tuple result", query, width)
	}
	return results[0], nil
}

func postgresFDWImportCatalogSQL(r PostgresFDWImportRequest, options postgresFDWImportOptions, version int) string {
	var q strings.Builder
	q.WriteString("SELECT relname,   attname,   format_type(atttypid, atttypmod),   attnotnull,   pg_get_expr(adbin, adrelid), ")
	if version >= 120000 {
		q.WriteString("  attgenerated, ")
	} else {
		q.WriteString("  NULL, ")
	}
	if options.collate {
		q.WriteString("  collname,   collnsp.nspname ")
	} else {
		q.WriteString("  NULL, NULL ")
	}
	q.WriteString("FROM pg_class c   JOIN pg_namespace n ON     relnamespace = n.oid " +
		"  LEFT JOIN pg_attribute a ON     attrelid = c.oid AND attnum > 0       AND NOT attisdropped " +
		"  LEFT JOIN pg_attrdef ad ON     adrelid = c.oid AND adnum = attnum ")
	if options.collate {
		q.WriteString("  LEFT JOIN pg_collation coll ON     coll.oid = attcollation " +
			"  LEFT JOIN pg_namespace collnsp ON     collnsp.oid = collnamespace ")
	}
	q.WriteString("WHERE c.relkind IN ('r','v','f','m','p')   AND n.nspname = ")
	appendPostgresFDWImportLiteral(&q, r.RemoteSchema)
	if version >= 100000 && (len(r.Tables) == 0 || r.Except) {
		q.WriteString(" AND NOT c.relispartition ")
	}
	if len(r.Tables) != 0 {
		q.WriteString(" AND c.relname ")
		if r.Except {
			q.WriteString("NOT ")
		}
		q.WriteString("IN (")
		for i, name := range r.Tables {
			if i != 0 {
				q.WriteString(", ")
			}
			appendPostgresFDWImportLiteral(&q, name)
		}
		q.WriteByte(')')
	}
	q.WriteString(" ORDER BY c.relname, a.attnum")
	return q.String()
}

const (
	pgImportRelation = iota
	pgImportAttribute
	pgImportType
	pgImportNotNull
	pgImportExpression
	pgImportGenerated
	pgImportCollation
	pgImportCollationSchema
	postgresFDWImportWidth
)

func postgresFDWImportCommands(ctx context.Context, r PostgresFDWImportRequest, options postgresFDWImportOptions, cells []catalog.ExternalSQLCell) ([]string, error) {
	var commands []string
	for len(cells) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := cells[pgImportRelation].Text
		if cells[pgImportRelation].Null || name == "" {
			return nil, errors.New("stuntgres: postgres_fdw import metadata has no relation name")
		}
		n := postgresFDWImportWidth
		for n < len(cells) && cells[n+pgImportRelation].Text == name {
			n += postgresFDWImportWidth
		}
		command, err := postgresFDWImportCommand(r, options, name, cells[:n])
		if err != nil {
			return nil, err
		}
		commands = append(commands, command)
		cells = cells[n:]
	}
	return commands, nil
}

func postgresFDWImportCommand(r PostgresFDWImportRequest, options postgresFDWImportOptions, name string, cells []catalog.ExternalSQLCell) (string, error) {
	var q strings.Builder
	q.WriteString("CREATE FOREIGN TABLE ")
	q.WriteString(catalog.DependencyIdentifier(name))
	q.WriteString(" (\n")
	first := true
	for i := 0; i < len(cells); i += postgresFDWImportWidth {
		row := cells[i : i+postgresFDWImportWidth]
		if row[pgImportAttribute].Null {
			continue // The catalog LEFT JOIN preserves zero-column relations.
		}
		if row[pgImportType].Null || row[pgImportNotNull].Null {
			return "", errors.New("stuntgres: postgres_fdw import metadata has no attribute type or nullability")
		}
		if !first {
			q.WriteString(",\n")
		}
		first = false
		attribute := row[pgImportAttribute].Text
		q.WriteString("  ")
		q.WriteString(catalog.DependencyIdentifier(attribute))
		q.WriteByte(' ')
		q.WriteString(row[pgImportType].Text)
		q.WriteString(" OPTIONS (column_name ")
		appendPostgresFDWImportLiteral(&q, attribute)
		q.WriteByte(')')
		if options.collate && !row[pgImportCollation].Null && !row[pgImportCollationSchema].Null {
			q.WriteString(" COLLATE ")
			q.WriteString(catalog.DependencyIdentifier(row[pgImportCollationSchema].Text))
			q.WriteByte('.')
			q.WriteString(catalog.DependencyIdentifier(row[pgImportCollation].Text))
		}
		generated, expr := row[pgImportGenerated].Text, row[pgImportExpression]
		if options.defaults && !expr.Null && generated == "" {
			q.WriteString(" DEFAULT ")
			q.WriteString(expr.Text)
		}
		if options.generated && generated == "s" {
			if expr.Null {
				return "", errors.New("stuntgres: postgres_fdw import metadata has no stored generation expression")
			}
			q.WriteString(" GENERATED ALWAYS AS (")
			q.WriteString(expr.Text)
			q.WriteString(") STORED")
		}
		if options.notNull && row[pgImportNotNull].Text == "t" {
			q.WriteString(" NOT NULL")
		}
	}
	q.WriteString("\n) SERVER ")
	q.WriteString(catalog.DependencyIdentifier(r.Server))
	q.WriteString("\nOPTIONS (schema_name ")
	appendPostgresFDWImportLiteral(&q, r.RemoteSchema)
	q.WriteString(", table_name ")
	appendPostgresFDWImportLiteral(&q, name)
	q.WriteString(");")
	return q.String(), nil
}

// Follow deparseStringLiteral: an explicit escape literal is needed for
// backslashes regardless of either session's standard_conforming_strings.
func appendPostgresFDWImportLiteral(q *strings.Builder, text string) {
	if strings.IndexByte(text, '\\') >= 0 {
		q.WriteByte('E')
	}
	q.WriteByte('\'')
	for i := range len(text) {
		c := text[i]
		if c == '\'' || c == '\\' {
			q.WriteByte(c)
		}
		q.WriteByte(c)
	}
	q.WriteByte('\'')
}
