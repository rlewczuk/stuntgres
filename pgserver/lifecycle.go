package pgserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
)

type dumpRequest struct {
	ctx    context.Context
	result chan error // buffered: a canceled caller never strands the worker
}

func (s *Server) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Dump serializes an explicit publication cycle with all other dumps and final
// shutdown. Cancellation bounds admission, engine work and the caller's wait.
func (s *Server) Dump(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.stage != stageRunning || s.terminal != terminalNone {
		closed := s.stage == stageClosed || s.terminal != terminalNone
		s.mu.Unlock()
		if closed {
			return net.ErrClosed
		}
		return errors.New("server is not running")
	}
	if s.cfg.DumpDir == "" {
		s.mu.Unlock()
		return nil
	}
	request := &dumpRequest{ctx: ctx, result: make(chan error, 1)}
	s.dumps = append(s.dumps, request)
	s.mu.Unlock()
	s.signal()
	select {
	case result := <-request.result:
		return result
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		select {
		case result := <-request.result:
			return result
		default:
			return net.ErrClosed
		}
	}
}

// selectTerminal fences the selected mode synchronously, but never waits
// for session cleanup or persistence. A later request may escalate it.
func (s *Server) selectTerminal(mode terminalMode) {
	s.mu.Lock()
	if s.stage != stageRunning || mode <= s.terminal || s.stoppedSelected {
		s.mu.Unlock()
		return
	}
	s.terminal = mode
	core := s.core
	core.fenceShutdown(mode)
	cancel := s.activeCancel
	s.mu.Unlock()
	if mode == terminalAbort && cancel != nil {
		cancel()
	}
	if mode == terminalGraceful || mode == terminalAbort {
		core.stop()
	}
	s.signal()
}

// PostgresShutdownMode controls how a Postgres-mode server drains sessions.
type PostgresShutdownMode uint8

const (
	PostgresSmart     PostgresShutdownMode = iota + 1 // drain existing sessions
	PostgresFast                                      // terminate sessions, then save
	PostgresImmediate                                 // abort without a final save
)

// PostgresShutdown requests a shutdown on a Postgres-mode server. Requests may
// escalate from smart to fast to immediate. The context bounds only this wait.
func (s *Server) PostgresShutdown(ctx context.Context, mode PostgresShutdownMode) error {
	if !s.cfg.Postgres {
		return errors.New("PostgresShutdown requires Postgres mode")
	}
	switch mode {
	case PostgresSmart:
		return s.shutdown(ctx, terminalSmart)
	case PostgresFast:
		return s.shutdown(ctx, terminalFast)
	case PostgresImmediate:
		return s.shutdown(ctx, terminalAbort)
	default:
		return errors.New("invalid Postgres shutdown mode")
	}
}

func (s *Server) gracefulMode() terminalMode {
	if s.cfg.Postgres {
		return terminalFast
	}
	return terminalGraceful
}

// Shutdown cancels all sessions before any rollback, joins owned work and
// publishes a final dump. Postgres mode uses fast shutdown. A deadline bounds
// this wait, not server cleanup.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.shutdown(ctx, s.gracefulMode())
}

func (s *Server) shutdown(ctx context.Context, mode terminalMode) error {
	s.mu.Lock()
	stage := s.stage
	s.mu.Unlock()
	if stage != stageRunning && stage != stageClosed {
		return errors.New("server is not running")
	}
	s.selectTerminal(mode)
	select {
	case <-s.done:
		return s.Err()
	default:
	}
	select {
	case <-s.done:
		return s.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close aborts persistence, cancels transports and joins owned cleanup. Caller
// writers must eventually return; arbitrary blocked writer calls cannot be killed.
func (s *Server) Close() error {
	s.mu.Lock()
	switch s.stage {
	case stageClosed:
		result := s.result
		s.mu.Unlock()
		return result
	case stageRunning:
		s.mu.Unlock()
		s.selectTerminal(terminalAbort)
		<-s.done
		return s.Err()
	case stagePreparing, stageStarting:
		s.mu.Unlock()
		return errors.New("startup stages must be called sequentially")
	default:
		s.stage = stageClosed
		s.cfg.Accounts = nil
		s.cfg.Cluster = nil
		s.mu.Unlock()
		result := s.logs.Close()
		s.mu.Lock()
		s.result = result
		close(s.done)
		s.mu.Unlock()
		return result
	}
}

func (s *Server) lifecycle() {
	for {
		s.mu.Lock()
		if s.terminal != terminalNone {
			pending := s.dumps
			s.dumps = nil
			s.mu.Unlock()
			for _, request := range pending {
				request.result <- net.ErrClosed
			}
			s.finalize()
			return
		}
		if len(s.dumps) == 0 {
			s.mu.Unlock()
			<-s.wake
			continue
		}
		request := s.dumps[0]
		s.dumps[0] = nil
		s.dumps = s.dumps[1:]
		ctx, cancel := context.WithCancel(request.ctx)
		s.activeCancel = cancel
		s.mu.Unlock()
		err := ctx.Err()
		if err == nil {
			err = s.dumpCycle(ctx, true)
		}
		cancel()
		s.mu.Lock()
		s.activeCancel = nil
		s.mu.Unlock()
		request.result <- err
	}
}

func (s *Server) dumpCycle(ctx context.Context, explicit bool) error {
	err := dumpDatabases(ctx, s.databases, s.cfg.DumpDir, s.logs)
	if explicit && err != nil {
		if logErr := s.logs.operational(context.Background(), slog.LevelError, "dump cycle failed", "error", err.Error()); logErr != nil {
			s.core.fail(logErr)
		}
	}
	if logErr := s.logs.failureError(); logErr != nil {
		s.core.fail(logErr)
	}
	return err
}

func (s *Server) joinTransports() {
	for {
		s.mu.Lock()
		mode, drained := s.terminal, s.core.drained
		s.mu.Unlock()
		switch mode {
		case terminalSmart:
			select {
			case <-drained:
				// There are no backends left to terminate. Close listeners
				// and startup-only workers before joining the full cohort.
				s.core.stop()
			case <-s.wake:
				continue
			}
		case terminalFast:
			s.core.fastStop()
		default:
			s.core.stop()
		}
		break
	}
	// Every path fences worker admission before joining the acceptors and
	// workers, including pipes and sockets accepted immediately before close.
	<-s.acceptDone
	s.core.workers.Wait()
	s.core.stop()
}

// allowClusterPublish orders selection of the staged image against abort. An
// abort that wins cancels staging; a later one joins the selected publication
// without canceling it. Only the lifecycle worker invokes the gate.
func (s *Server) allowClusterPublish() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal == terminalAbort {
		return false
	}
	s.activeCancel = nil
	return true
}

func (s *Server) finalize() {
	s.joinTransports()
	close(s.stopWatch)
	<-s.watchDone
	final := s.core.releaseUnix()
	s.mu.Lock()
	graceful := s.terminal != terminalAbort
	cluster := s.cluster
	clusterSave := cluster != nil && cluster.dataDir != ""
	if graceful && (clusterSave || s.cfg.DumpDir != "") {
		ctx, cancel := context.WithCancel(context.Background())
		s.activeCancel = cancel
		s.mu.Unlock()
		if clusterSave {
			final = errors.Join(final, saveClusterState(ctx, cluster.dataDir, cluster.engine, s.allowClusterPublish))
		} else {
			final = errors.Join(final, s.dumpCycle(ctx, false))
		}
		cancel()
		s.mu.Lock()
		s.activeCancel = nil
		// Intentional abort cancellation is not itself a server failure.
		if s.terminal == terminalAbort {
			final = withoutAbortCancellation(final)
		}
	}
	graceful = s.terminal != terminalAbort
	if graceful {
		s.stoppedSelected = true
	}
	s.mu.Unlock()
	if graceful {
		final = errors.Join(final, s.logs.operational(context.Background(), slog.LevelInfo, "server stopped"))
	}
	closeErr := s.logs.Close()
	result := joinServerError(final, s.core.runtimeError())
	result = joinServerError(result, s.logs.failureError())
	result = joinServerError(result, closeErr)
	s.mu.Lock()
	s.result = result
	s.stage = stageClosed
	close(s.done)
	s.mu.Unlock()
}

func joinServerError(result, next error) error {
	if next == nil || errors.Is(result, next) {
		return result
	}
	return errors.Join(result, next)
}

// Remove only the intentional cancellation leaf, not joined filesystem/log
// failures that happened while an abort was canceling a final publication.
func withoutAbortCancellation(err error) error {
	if err == context.Canceled {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var result error
		for _, child := range joined.Unwrap() {
			result = joinServerError(result, withoutAbortCancellation(child))
		}
		return result
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok && errors.Is(err, context.Canceled) {
		return withoutAbortCancellation(wrapped.Unwrap())
	}
	return err
}
