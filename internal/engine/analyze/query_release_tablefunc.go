package analyze

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type releaseTableFunc struct {
	kind                                                                    int64
	schema                                                                  []catalog.Column
	nsURIs, nsNames, document, row, paths, defaults, columns, passing, plan *sqltype.NodeTreePayload
	ordinal                                                                 int64
	notNull                                                                 []uint32
}

func (f releaseTableFunc) freeze() (*sqltype.NodeTreePayload, error) {
	names := make([]string, len(f.schema))
	types := make([]*sqltype.Descriptor, len(f.schema))
	mods := make([]int32, len(f.schema))
	collations := make([]uint32, len(f.schema))
	for i, column := range f.schema {
		names[i], types[i], mods[i], collations[i] = column.Name, column.Usage.Type, column.Usage.Typmod, column.Usage.Collation.ID
	}
	cols, err := releaseStrings(names)
	if err != nil {
		return nil, err
	}
	coltypes, err := sqltype.NewNodeTreeTypeList(types...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeTableFunc, sqltype.NodeTreeInt(f.kind), sqltype.NodeTreeChild(f.nsURIs), sqltype.NodeTreeChild(f.nsNames), sqltype.NodeTreeChild(f.document), sqltype.NodeTreeChild(f.row), sqltype.NodeTreeChild(cols), sqltype.NodeTreeChild(coltypes), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(mods...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(collations...)), sqltype.NodeTreeChild(f.paths), sqltype.NodeTreeChild(f.defaults), sqltype.NodeTreeChild(f.columns), sqltype.NodeTreeChild(f.passing), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(f.notNull...)), sqltype.NodeTreeChild(f.plan), sqltype.NodeTreeInt(f.ordinal), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseXMLTable(table functions.XMLTable, schema []catalog.Column) (*sqltype.NodeTreePayload, error) {
	f := releaseTableFunc{schema: schema, ordinal: -1}
	count := len(table.Raw.Namespaces)
	uris, names := make([]*sqltype.NodeTreePayload, count), make([]*sqltype.NodeTreePayload, count)
	for i, namespace := range table.Raw.Namespaces {
		var err error
		uris[i], err = b.releaseQueryScalar(table.Args[i])
		if err != nil {
			return nil, err
		}
		if !namespace.Default {
			names[i], err = sqltype.NewNodeTreeString(namespace.Name.Text)
			if err != nil {
				return nil, err
			}
		}
	}
	var err error
	f.nsURIs, err = sqltype.NewNodeTreeList(uris...)
	if err != nil {
		return nil, err
	}
	f.nsNames, err = sqltype.NewNodeTreeList(names...)
	if err != nil {
		return nil, err
	}
	f.row, err = b.releaseQueryScalar(table.Args[count])
	if err != nil {
		return nil, err
	}
	f.document, err = b.releaseQueryScalar(table.Args[count+1])
	if err != nil {
		return nil, err
	}
	paths, defaults := make([]*sqltype.NodeTreePayload, len(table.Fields)), make([]*sqltype.NodeTreePayload, len(table.Fields))
	for i, field := range table.Fields {
		if field.Ordinality {
			f.ordinal = int64(i)
		}
		if field.NotNull {
			f.notNull = append(f.notNull, uint32(i))
		}
		if field.Path >= 0 {
			paths[i], err = b.releaseQueryScalar(table.Args[field.Path])
			if err != nil {
				return nil, err
			}
		}
		if field.Default >= 0 {
			defaults[i], err = b.releaseQueryScalar(table.Args[field.Default])
			if err != nil {
				return nil, err
			}
		}
	}
	f.paths, err = sqltype.NewNodeTreeList(paths...)
	if err != nil {
		return nil, err
	}
	f.defaults, err = sqltype.NewNodeTreeList(defaults...)
	if err != nil {
		return nil, err
	}
	return f.freeze()
}

func (b *Binder) releaseJSONTable(table functions.JSONTable, schema []catalog.Column) (*sqltype.NodeTreePayload, error) {
	f := releaseTableFunc{kind: 1, schema: schema, ordinal: -1}
	passing := make([]*sqltype.NodeTreePayload, len(table.Raw.Passing))
	names := make([]string, len(passing))
	for i, argument := range table.Raw.Passing {
		var err error
		names[i] = argument.Name.Text
		passing[i], err = b.releaseQueryScalar(table.Args[i+1])
		if err != nil {
			return nil, err
		}
	}
	var err error
	f.passing, err = sqltype.NewNodeTreeList(passing...)
	if err != nil {
		return nil, err
	}
	passNames, err := releaseStrings(names)
	if err != nil {
		return nil, err
	}
	path, err := b.releaseQueryScalar(table.Args[table.Level.Path])
	if err != nil {
		return nil, err
	}
	f.document, err = b.releaseJSONTableDocument(table, path, passNames, f.passing)
	if err != nil {
		return nil, err
	}
	columns := make([]*sqltype.NodeTreePayload, len(schema))
	nextName := 0
	f.plan, err = b.releaseJSONTableLevel(table, table.Level, table.Raw.PathName, table.Raw.Columns, columns, &nextName)
	if err != nil {
		return nil, err
	}
	f.columns, err = sqltype.NewNodeTreeList(columns...)
	if err != nil {
		return nil, err
	}
	return f.freeze()
}

func (b *Binder) releaseJSONTableDocument(table functions.JSONTable, path, names, passing *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if table.ReleaseDocument == nil {
		return nil, fmt.Errorf("stuntgres: missing analyzed JSON_TABLE document")
	}
	formatKind, encoding := int64(0), int64(0)
	if table.Raw.Input != nil {
		formatKind = 1
		switch strings.ToLower(strings.ReplaceAll(table.Raw.Input.Encoding, "-", "")) {
		case "utf8":
			encoding = 1
		case "utf16":
			encoding = 2
		case "utf32":
			encoding = 3
		}
	}
	format, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonFormat, sqltype.NodeTreeInt(formatKind), sqltype.NodeTreeInt(encoding), sqltype.NodeTreeLocation())
	if err != nil {
		return nil, err
	}
	typ := b.Type(sqltype.JSONB)
	returning, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonReturning, sqltype.NodeTreeChild(format), sqltype.NodeTreeType(typ), sqltype.NodeTreeInt(-1))
	if err != nil {
		return nil, err
	}
	behavior := int64(1)
	var fallback *sqltype.NodeTreePayload
	if table.Raw.Error.Kind != "error" {
		behavior = 6
		value, err := typ.InputWithEnvironment(b.Ctx, "[]", -1, b.Input)
		if err != nil {
			return nil, err
		}
		fallback, err = sqltype.NewNodeTreeConst(b.Ctx, typ.Usage(), value)
		if err != nil {
			return nil, err
		}
	}
	onError, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonBehavior, sqltype.NodeTreeInt(behavior), sqltype.NodeTreeChild(fallback), sqltype.NodeTreeBool(false), sqltype.NodeTreeLocation())
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonExpr, sqltype.NodeTreeInt(3), sqltype.NodeTreeNullToken(), sqltype.NodeTreeChild(table.ReleaseDocument), sqltype.NodeTreeChild(format), sqltype.NodeTreeChild(path), sqltype.NodeTreeChild(returning), sqltype.NodeTreeChild(names), sqltype.NodeTreeChild(passing), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(onError), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(false), sqltype.NodeTreeUint(0), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseJSONTableLevel(table functions.JSONTable, level functions.JSONTableLevel, name *parser.Identifier, raw []parser.JSONTableColumn, columns []*sqltype.NodeTreePayload, nextName *int) (*sqltype.NodeTreePayload, error) {
	var pathName string
	if name == nil {
		pathName = fmt.Sprintf("json_table_path_%d", *nextName)
		*nextName++
	} else {
		pathName = name.Text
	}
	pathSpec, err := b.releaseQueryScalar(table.Args[level.Path])
	if err != nil {
		return nil, err
	}
	path, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonTablePath, sqltype.NodeTreeChild(pathSpec), sqltype.NodeTreeToken(pathName))
	if err != nil {
		return nil, err
	}
	first, last := int64(-1), int64(-1)
	for i, field := range level.Columns {
		if i == 0 {
			first = int64(field.Slot)
		}
		last = int64(field.Slot)
		if !field.Ordinality {
			columns[field.Slot], err = b.releaseQueryScalar(table.Args[field.Child])
			if err != nil {
				return nil, err
			}
		}
	}
	var nested *sqltype.NodeTreePayload
	at := 0
	for _, column := range raw {
		if len(column.Columns) == 0 {
			continue
		}
		child, err := b.releaseJSONTableLevel(table, level.Nested[at], column.PathName, column.Columns, columns, nextName)
		if err != nil {
			return nil, err
		}
		at++
		if nested == nil {
			nested = child
			continue
		}
		nested, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonTableSiblingJoin, sqltype.NodeTreeChild(nested), sqltype.NodeTreeChild(child))
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeJsonTablePathScan, sqltype.NodeTreeChild(path), sqltype.NodeTreeBool(table.Raw.Error.Kind == "error"), sqltype.NodeTreeChild(nested), sqltype.NodeTreeInt(first), sqltype.NodeTreeInt(last))
}
