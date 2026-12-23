package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func (e *Engine) executeDO(s *StatementScope, raw *parser.Do, count int) (Result, error) {
	if count != 0 {
		return Result{}, sqlstate.New("42P02", "there is no parameter $1")
	}
	e.Mu.Lock()
	d, read, err := e.compileInlineCodeLocked(s, raw)
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	if err = s.invocation.enter(); err != nil {
		return Result{}, err
	}
	defer s.invocation.leave()
	previousStream := s.invocation.noticeStream
	s.invocation.noticeStream = s.invocation.depth == 1
	defer func() { s.invocation.noticeStream = previousStream }()
	previousAtomic := s.invocation.atomic
	s.invocation.atomic = previousAtomic || s.plSubtransactionActive()
	defer func() { s.invocation.atomic = previousAtomic }()
	// The body is volatile: each of its commands takes a new READ COMMITTED
	// snapshot, not the one that the DO statement holds.
	defer s.activateCommandPolicy(false, false)()
	_, err = s.invokePLRoutine(d, &proc.Frame{}, read, sqltype.CollationRef{}, nil)
	return Result{}, err
}

// compileInlineCodeLocked is the lock window of executeDO.
// Engine.Mu is held on entry and on every return.
func (e *Engine) compileInlineCodeLocked(s *StatementScope, raw *parser.Do) (*catalog.Procedure, catalog.Read, error) {
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return nil, catalog.Read{}, err
	}
	language, err := routine.AdmitLanguage(auth.View, auth, raw.Language.Text)
	if err != nil {
		return nil, catalog.Read{}, err
	}
	handler, ok := auth.Catalog.Get(language.Inline).(*catalog.Procedure)
	if !ok || handler.PLHandler != catalog.PLInlineHandler {
		return nil, catalog.Read{}, sqlstate.New("0A000", fmt.Sprintf("language %q does not support inline code execution", language.Name()))
	}
	if err = catalog.ValidatePLHandler(auth.Catalog, handler); err != nil {
		return nil, catalog.Read{}, err
	}
	void, _ := auth.Catalog.LookupType(sqltype.Void)
	policy := proc.PLReturnPolicy(void.Usage(), 0, false)
	policy.ForbidStaticReturnQuery = true
	syntax, err := parser.ParsePLpgSQL(raw.Body, policy)
	if err != nil {
		return nil, catalog.Read{}, parser.PLBodyError(err, raw.BodyPos)
	}
	definition := &proc.Definition{
		Kind:     proc.PLpgSQLBody,
		Source:   raw.Body,
		Position: raw.BodyPos,
		Name:     "inline_code_block",
		Result:   void.Usage(),
		PLSyntax: syntax,
	}
	d := &catalog.Procedure{
		ObjectName:  "inline_code_block",
		Language:    language.Address(),
		SQL:         definition,
		Display:     catalog.RoutineDisplay{Language: catalog.PLpgSQLRoutineLanguage, Source: raw.Body},
		RoutineKind: catalog.FunctionRoutine,
	}
	err = e.CompilePLRoutineLocked(s.Op, auth, d)
	read := auth.Catalog
	return d, read, err
}
