package core

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const postgresFDWConnectionWidth = 6

func (r contribRuntime) PostgresFDWConnections(n plan.PostgresFDWConnectionExpr, check bool) (values []sqltype.Value, err error) {
	if n.Operation != catalog.PostgresFDWList {
		return nil, errors.New("stuntgres: invalid postgres_fdw connection list operation")
	}
	s := r.Host.scope()
	leave, err := s.enterPostgresFDWConnection(n)
	if err != nil {
		return nil, err
	}
	defer func() { err = leave(err) }()
	values, connections, err := s.snapshotPostgresFDWConnections(n)
	if err != nil || !check || len(connections) == 0 {
		return values, err
	}
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	for i, connection := range connections {
		closed, known, err := connection.CheckClosed(ctx)
		if err != nil {
			return nil, err
		}
		if known {
			at := i*postgresFDWConnectionWidth + 4
			values[at] = sqltype.Boolean(values[at].Type(), closed)
		}
	}
	return values, nil
}

func (r contribRuntime) PostgresFDWDisconnect(n plan.PostgresFDWConnectionExpr, name string) (closed bool, err error) {
	if n.Operation != catalog.PostgresFDWDisconnect && n.Operation != catalog.PostgresFDWDisconnectAll {
		return false, errors.New("stuntgres: invalid postgres_fdw disconnect operation")
	}
	s := r.Host.scope()
	leave, err := s.enterPostgresFDWConnection(n)
	if err != nil {
		return false, err
	}
	defer func() { err = leave(err) }()
	selected, warnings, err := s.selectPostgresFDWDisconnect(n, name)
	if err != nil {
		return false, err
	}
	for _, warning := range warnings {
		s.Op.EmitNotice(session.LevelWarning, sqlstate.Error{
			Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "01000", Message: warning,
		})
	}
	return selected.Close()
}

// The executor has reached the body after caller admission and strictness.
// Readmit at the live gateway before entering the shared body environment.
func (s *StatementScope) enterPostgresFDWConnection(n plan.PostgresFDWConnectionExpr) (func(error) error, error) {
	s.ReleaseReplacementRead()
	e := s.Engine()
	e.Mu.Lock()
	_, current, err := s.postgresFDWConnectionAuthorityLocked(n)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.enterRoutineEnvironmentMode(current, false)
}

func (s *StatementScope) postgresFDWConnectionAuthorityLocked(n plan.PostgresFDWConnectionExpr) (AuthorizationView, *catalog.Procedure, error) {
	if err := s.executionContext().Err(); err != nil {
		return AuthorizationView{}, nil, err
	}
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, nil, err
	}
	captured, ok := n.RoutineReference.(*catalog.Procedure)
	if !ok || captured == nil || n.Ref != auth.Ref(captured.Address()) {
		return AuthorizationView{}, nil, ids.ErrCatalogReplaced
	}
	current, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, captured)
	if err != nil {
		return AuthorizationView{}, nil, err
	}
	operation, err := extension.StockPostgresFDW.ConnectionOperation(auth.Catalog, current)
	if err != nil {
		return AuthorizationView{}, nil, err
	}
	if operation != n.Operation {
		return AuthorizationView{}, nil, errors.New("stuntgres: invalid postgres_fdw connection routine operation")
	}
	if err := auth.Check(access.Requirement{Object: n.Ref, Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true}); err != nil {
		return AuthorizationView{}, nil, err
	}
	return auth, current, nil
}

func (s *StatementScope) snapshotPostgresFDWConnections(n plan.PostgresFDWConnectionExpr) ([]sqltype.Value, []remote.PostgresConnectionSnapshot, error) {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, _, err := s.postgresFDWConnectionAuthorityLocked(n)
	if err != nil {
		return nil, nil, err
	}
	physical := s.Op.Session
	physical.Mu.Lock()
	defer physical.Mu.Unlock()
	owner := PayloadOf(physical).externalSQL
	if owner == nil {
		return nil, nil, session.PublicationOperationLocked(physical.Token().Domain(), s.Op)
	}
	connections, err := owner.PostgresConnectionsLocked(s.Op, auth.Catalog, e.Foreign.PostgresFDWProvider())
	if err != nil || len(connections) == 0 {
		return nil, nil, err
	}
	text, textOK := auth.Catalog.LookupType(sqltype.Text)
	boolean, boolOK := auth.Catalog.LookupType(sqltype.Bool)
	int4, intOK := auth.Catalog.LookupType(sqltype.Int4)
	if !textOK || !boolOK || !intOK {
		return nil, nil, errors.New("stuntgres: missing postgres_fdw connection output types")
	}
	values := make([]sqltype.Value, 0, len(connections)*postgresFDWConnectionWidth)
	for _, connection := range connections {
		server := sqltype.Null(text)
		if label, ok := postgresFDWServer(auth.Catalog, connection.Server); ok {
			server = sqltype.String(text, label.Name())
		}
		user := sqltype.Null(text)
		if mapping, ok := auth.Catalog.Foreign(ids.ObjectAddress{ClassID: ids.ForeignMappingClassID, ObjectID: connection.Mapping}); ok {
			if mapping.MappedRole == (authorization.PrincipalRef{}) {
				user = sqltype.String(text, "public")
			} else if role, ok := auth.Roles.Find(mapping.MappedRole); ok {
				user = sqltype.String(text, role.Name)
			}
		}
		pid, err := sqltype.Integer(int4, int64(connection.BackendPID))
		if err != nil {
			return nil, nil, err
		}
		values = append(values, server, user, sqltype.Boolean(boolean, connection.Valid),
			sqltype.Boolean(boolean, connection.UsedInXact), sqltype.Null(boolean), pid)
	}
	return values, connections, nil
}

func (s *StatementScope) selectPostgresFDWDisconnect(n plan.PostgresFDWConnectionExpr, name string) (remote.PostgresDisconnectSelection, []string, error) {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	var selected remote.PostgresDisconnectSelection
	auth, _, err := s.postgresFDWConnectionAuthorityLocked(n)
	if err != nil {
		return selected, nil, err
	}
	var server ids.OID
	if n.Operation == catalog.PostgresFDWDisconnect {
		target, err := fdw.Find(auth.Catalog, ids.ForeignServerClassID, name)
		if err != nil {
			return selected, nil, err
		}
		server = target.Address().ObjectID
	}
	physical := s.Op.Session
	physical.Mu.Lock()
	defer physical.Mu.Unlock()
	owner := PayloadOf(physical).externalSQL
	if owner == nil {
		return selected, nil, session.PublicationOperationLocked(physical.Token().Domain(), s.Op)
	}
	selected, err = owner.DetachPostgresConnectionsLocked(s.Op, auth.Catalog, e.Foreign.PostgresFDWProvider(), server)
	if err != nil || len(selected.InUse) == 0 {
		return selected, nil, err
	}
	warnings := make([]string, len(selected.InUse))
	for i, oid := range selected.InUse {
		if label, ok := postgresFDWServer(auth.Catalog, oid); ok {
			warnings[i] = fmt.Sprintf("cannot close connection for server \"%s\" because it is still in use", label.Name())
		} else {
			warnings[i] = "cannot close dropped server connection because it is still in use"
		}
	}
	return selected, warnings, nil
}

func postgresFDWServer(read catalog.Read, server ids.OID) (*catalog.ForeignObject, bool) {
	return read.Foreign(ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: server})
}
