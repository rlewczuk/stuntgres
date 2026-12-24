package core

import (
	"fmt"
	"io"
	"stuntgres/internal/engine/copyfmt"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// A frontend grants stream capability only for its active canonical execution.
// Embedded Execute supplies nil and retains its explicit COPY boundary.
type protocolCopyExecution struct {
	source      io.Reader
	destination io.Writer
	hooks       CopyProtocolHooks
}

// CopyProtocolMetadata describes the stream after real target/query admission.
type CopyProtocolMetadata struct {
	From          bool
	Format        int16
	ColumnFormats []int16
}

// CopyProtocolHooks are optional transport callbacks. FinishInput is a terminal
// input veto: it runs before staged rows can reach applyInsertValidated.
// Notices, when set, receives the final notices of a top-level DO block as its
// RAISE statements complete, inside the same lock-releasing I/O as row
// streaming; the remaining notices still follow the statement.
type CopyProtocolHooks struct {
	Start       func(CopyProtocolMetadata) error
	FinishInput func() error
	Notices     func([]sqlstate.Error) error
}

// protocolCopyStart returns the frontend start publication, or nil without a
// Start hook. Callers run it inside copyIO.
func protocolCopyStart(hooks CopyProtocolHooks, from bool, options copyfmt.Options, columns int) func() error {
	if hooks.Start == nil {
		return nil
	}
	var format int16
	if options.Format == copyfmt.Binary {
		format = 1
	}
	formats := make([]int16, columns)
	for i := range formats {
		formats[i] = format
	}
	return func() error {
		return hooks.Start(CopyProtocolMetadata{From: from, Format: format, ColumnFormats: formats})
	}
}

func (s *StatementScope) startProtocolCopy(hooks CopyProtocolHooks, from bool, options copyfmt.Options, columns int) error {
	start := protocolCopyStart(hooks, from, options, columns)
	if start == nil {
		return nil
	}
	_, err := s.copyIO(func() (int, error) { return 0, start() })
	return err
}

// serverCopyRefusal refuses COPY with a server file or program inside a routine:
// 42501 without the predefined role, before any object lookup, else CopyBoundary.
func (s *StatementScope) serverCopyRefusal(copy *parser.Copy) error {
	var name, action string
	switch {
	case copy.Endpoint == parser.CopyProgram:
		name, action = "pg_execute_server_program", "COPY to or from an external program"
	case copy.Endpoint == parser.CopyFile && copy.From:
		name, action = "pg_read_server_files", "COPY from a file"
	case copy.Endpoint == parser.CopyFile:
		name, action = "pg_write_server_files", "COPY to a file"
	default:
		return nil
	}
	e := s.Engine()
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(s.Op)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	allowed, err := auth.inheritsPredefined(name)
	if err != nil {
		return err
	}
	if !allowed {
		refusal := sqlstate.New("42501", "permission denied to "+action)
		refusal.Detail = fmt.Sprintf("Only roles with privileges of the %q role may %s.", name, action)
		refusal.Hint = `Anyone can COPY to stdout or from stdin. psql's \copy command also works for anyone.`
		return refusal
	}
	return CopyBoundary(copy)
}

// CopyBoundary is the database/sql capability error; it does no object lookup.
func CopyBoundary(s *parser.Copy) error {
	switch s.Endpoint {
	case parser.CopyFile:
		return sqlstate.New("0A000", "COPY server files are unsupported")
	case parser.CopyProgram:
		return sqlstate.New("0A000", "COPY PROGRAM is unsupported")
	}
	if s.From {
		return sqlstate.New("0A000", "COPY FROM STDIN requires stuntgres.CopyFrom")
	}
	return sqlstate.New("0A000", "COPY TO STDOUT requires stuntgres.CopyTo")
}
