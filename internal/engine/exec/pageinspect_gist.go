package exec

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) evalGistPageinspect(n plan.InstalledPageinspectExpr) (_ sqltype.Value, err error) {
	var input pageinspectValues
	var stats FunctionStats
	err = r.preparePageinspectInput(n, &input, &stats)
	defer input.token.Leave()
	if stats != nil {
		defer func() { stats.End(err == nil) }()
	}
	if err != nil {
		return sqltype.Value{}, err
	}
	d := n.Usage.Type
	if input.null {
		return sqltype.Null(d), nil
	}
	page, err := sqltype.ReadGistPage(input.raw)
	if err != nil {
		return sqltype.Value{}, err
	}
	if page.IsNew() {
		return sqltype.Null(d), nil
	}
	lsn, nsn, rightlink, flags := page.Opaque()
	fields := make([]sqltype.Value, 4)
	fields[0], err = sqltype.PGLSNValue(d.CompositeMember(0).Usage.Type, lsn)
	if err != nil {
		return sqltype.Value{}, err
	}
	fields[1], err = sqltype.PGLSNValue(d.CompositeMember(1).Usage.Type, nsn)
	if err != nil {
		return sqltype.Value{}, err
	}
	fields[2], err = sqltype.Integer(d.CompositeMember(2).Usage.Type, int64(rightlink))
	if err != nil {
		return sqltype.Value{}, err
	}
	a := d.CompositeMember(3).Usage.Type
	values := make([]sqltype.Value, len(flags))
	for i, flag := range flags {
		values[i] = sqltype.String(a.Element(), flag)
	}
	var dims []sqltype.ArrayDimension
	if len(values) != 0 {
		dims = []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(values))}}
	}
	fields[3], err = sqltype.OwnedArrayValue(a, dims, values)
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.OwnedCompositeValue(d, fields)
}

func (r installedRuntime) openGistPageinspect(n plan.InstalledPageinspectExpr) (_ expr.SourceCursor, err error) {
	c := r.c
	var input pageinspectValues
	var stats FunctionStats
	err = r.preparePageinspectInput(n, &input, &stats)
	defer input.token.Leave()
	if stats != nil {
		defer func() { stats.End(err == nil) }()
	}
	if err != nil {
		return expr.SourceCursor{}, err
	}
	d := n.Usage.Type
	if input.null {
		return expr.OwnedSource(d, nil), nil
	}
	page, err := sqltype.ReadGistPage(input.raw)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if page.IsDeleted() {
		c.LiveHost().(PageinspectRuntime).PageinspectNotice(sqlstate.Error{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: "page is deleted"})
	}
	items, err := page.Items(c.Context)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if len(items) == 0 {
		return expr.OwnedSource(d, nil), nil
	}

	typed := n.Member == "gist_page_items"
	var output sqltype.OutputEnvironment
	var runtime gistPageRuntime
	if typed {
		acl, ok := c.FunctionHost().(functions.ACLRuntime)
		if !ok {
			return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing GiST pageinspect ACL authority")
		}
		runtime = gistPageRuntime{
			catalog:   input.descriptor.Catalog,
			authority: acl.ACLAuthority(),
			contrib:   c.LiveHost().(PageinspectRuntime),
		}
		output = c.presentedOutput()
	}

	rows := make([]sqltype.Value, len(items))
	offsetType, tidType := d.CompositeMember(0).Usage.Type, d.CompositeMember(1).Usage.Type
	lengthType, deadType := d.CompositeMember(2).Usage.Type, d.CompositeMember(3).Usage.Type
	dataType := d.CompositeMember(4).Usage.Type
	for i, item := range items {
		if err := c.Context.Err(); err != nil {
			return expr.SourceCursor{}, err
		}
		fields := make([]sqltype.Value, 5)
		fields[0], err = sqltype.Integer(offsetType, int64(item.Offset))
		if err != nil {
			return expr.SourceCursor{}, err
		}
		fields[1], err = sqltype.TIDValue(tidType, item.Block, item.Position)
		if err != nil {
			return expr.SourceCursor{}, err
		}
		fields[2], err = sqltype.Integer(lengthType, int64(item.Length))
		if err != nil {
			return expr.SourceCursor{}, err
		}
		fields[3] = sqltype.Boolean(deadType, item.Dead)
		if typed {
			var keys string
			keys, err = page.Keys(c.Context, item, input.descriptor.Gist, output, &runtime)
			if err == nil {
				fields[4] = sqltype.String(dataType, keys)
			}
		} else {
			fields[4], err = sqltype.Binary(dataType, item.Raw)
		}
		if err != nil {
			return expr.SourceCursor{}, err
		}
		rows[i], err = sqltype.OwnedCompositeValue(d, fields)
		if err != nil {
			return expr.SourceCursor{}, err
		}
	}
	return expr.OwnedSource(d, rows), nil
}
