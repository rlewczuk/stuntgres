package exec

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (c *Context) OpenDblinkNotify(n plan.InstalledDblinkNotifyExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	view, current, err := storedInstalledRoutine(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink_get_notify reference")
	if err != nil {
		return expr.SourceCursor{}, err
	}
	call := n.DblinkNotify
	call.RoutineReference = current
	if err := extension.ValidateDblinkNotifyCall(view, current, call); err != nil {
		return expr.SourceCursor{}, err
	}
	auth, current, err := admitInstalledRoutine(c, n.Procedure)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return expr.SourceCursor{}, err
	}
	shape := n.Usage.Type
	var arguments [1]sqltype.Value
	inputs := arguments[:0]
	name := ""
	if n.Named {
		value, err := n.Arg.Eval(c)
		if err != nil {
			return expr.SourceCursor{}, err
		}
		if value.IsNull() {
			return expr.OwnedSource(shape, nil), nil
		}
		name, err = value.Text()
		if err != nil {
			return expr.SourceCursor{}, err
		}
		arguments[0] = value
		inputs = arguments[:]
	}
	body, err := n.EnterRoutine(c, inputs)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	defer body.Leave()
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.Procedure, n.RoutineReference = current, current
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing dblink_get_notify statement runtime")
	}
	events, err := host.Contrib().DblinkNotify(n, name, auth.State.CurrentUser)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if len(events) == 0 {
		return expr.OwnedSource(shape, nil), nil
	}
	rows := make([]sqltype.Value, len(events))
	columns := make([]sqltype.Value, 3*len(events))
	channel, pid, payload := shape.CompositeMember(0).Usage.Type, shape.CompositeMember(1).Usage.Type, shape.CompositeMember(2).Usage.Type
	for i, event := range events {
		if err := c.Context.Err(); err != nil {
			return expr.SourceCursor{}, err
		}
		backend, err := sqltype.Integer(pid, int64(event.BackendPID))
		if err != nil {
			return expr.SourceCursor{}, err
		}
		start, end := 3*i, 3*i+3
		fields := columns[start:end:end]
		fields[0], fields[1], fields[2] = sqltype.String(channel, event.Channel), backend, sqltype.String(payload, event.Payload)
		rows[i], err = sqltype.OwnedCompositeValue(shape, fields)
		if err != nil {
			return expr.SourceCursor{}, err
		}
	}
	if err := c.Context.Err(); err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.OwnedSource(shape, rows), nil
}
