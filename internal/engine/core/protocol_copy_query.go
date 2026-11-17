package core

import (
	"context"
	"errors"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// COPY owns the initialized cursor directly; its capture carrier has no name,
// registry entry, birth or portal execution lifecycle.
func (s *StatementScope) prepareCopyQueryRows(query *parser.Select) (exec.RowResult, error) {
	expected, binding := s.Expected, s.protocolOrZero().bind
	s.Expected = nil
	s.setProtocolBind(nil)
	defer func() { s.Expected = expected; s.setProtocolBind(binding) }()
	if !(s.protocolOrZero().command || s.protocolOrZero().simple) || !session.ProtocolPlainSelect(query) {
		result, err := s.Engine().executeStatement(s, query, 0, nil)
		return result.Rows, err
	}
	capture := protocolPortal{}
	s.protocol().bind = &capture
	_, err := s.Engine().executeStatement(s, query, 0, func(context.Context, analyze.ParameterInfo, []sqltype.Value, sqltype.InputEnvironment) error {
		return nil
	})
	if err != nil {
		_ = s.protocolTerminalIO(func() error { return capture.releaseExecutor(s.Op.Context()) })
		return nil, err
	}
	if capture.producer == nil {
		return nil, errors.New("stuntgres: COPY query did not initialize its producer")
	}
	rows := &protocolCopyQueryRows{scope: s, producer: capture.producer, schema: capture.producer.schema}
	// The capture is not a registered portal. Keep its genuine executor frame
	// with COPY's lexical child until actual output and producer close complete.
	s.stmtStats.frame, capture.stmtStats.frame = capture.stmtStats.frame, nil
	if s.stmtStats.frame != nil {
		s.stmtStats.frame.parent = s.stmtStats.parent
	}
	rows.output = exec.NewFinalRows(rows.schema, 0)
	rows.output.Output = s.Output
	err = func() error {
		s.enterProtocolProducer(rows.producer)
		defer s.suspendProtocolProducer(rows.producer)
		if err := s.authorizeSQLCursor(rows.producer); err != nil {
			return err
		}
		s.setProtocolBind(nil)
		defer s.setProtocolBind(&capture)
		if err := s.startAutoExplainPortal(&capture); err != nil {
			return err
		}
		s.autoExp.frame, capture.autoExp.frame = capture.autoExp.frame, nil
		rows.producer.autoExp.frame, rows.producer.deferAutoExplain = s.autoExp.frame, true
		rows.producer.autoExp.family = s.autoExp.family
		return nil
	}()
	if err != nil {
		_ = rows.Close()
		return nil, err
	}
	capture.producer = nil
	result := Result{Rows: rows}
	s.autoExp.autoExplainReturned(&result, nil)
	s.statementStatsReturned(&result, nil)
	return result.Rows, nil
}

type protocolCopyQueryRows struct {
	scope    *StatementScope
	producer *sqlCursor
	schema   []catalog.Column
	output   *exec.FinalRows
}

func (r *protocolCopyQueryRows) Schema() []catalog.Column                     { return r.schema }
func (r *protocolCopyQueryRows) OutputEnvironment() sqltype.OutputEnvironment { return r.output.Output }
func (r *protocolCopyQueryRows) RegclassText(v sqltype.Value) (string, error) {
	return r.output.RegclassText(v)
}

func (r *protocolCopyQueryRows) Next(ctx context.Context, values []sqltype.Value) (bool, error) {
	c := r.producer
	if c == nil {
		return false, nil
	}
	if err := r.scope.Active(); err != nil {
		return false, err
	}
	r.scope.enterProtocolProducer(c)
	defer r.scope.suspendProtocolProducer(c)
	if err := c.openProducer(r.scope); err != nil {
		return false, err
	}
	present, err := c.nextProtocolRow(ctx, values)
	if err != nil || !present {
		return present, err
	}
	if err := r.scope.captureProtocolOutput(r.output, values, c.deparse.CommentCatalog); err != nil {
		return false, err
	}
	return true, nil
}

func (r *protocolCopyQueryRows) Close() error {
	c := r.producer
	if c == nil {
		return nil
	}
	r.producer = nil
	return r.scope.protocolTerminalIO(func() error {
		err := c.dispose(r.scope.Op.Context())
		if closeErr := r.output.Close(); err == nil {
			err = closeErr
		}
		return err
	})
}
