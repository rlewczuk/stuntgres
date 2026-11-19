package spq

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

var registry struct {
	mu           sync.Mutex
	clusters     map[string]*cluster
	initializing map[string]*clusterInit
}

type clusterInit struct {
	done chan struct{}
	cl   *cluster
	err  error
}

type cluster struct {
	name      string
	engine    *core.Engine
	known     map[string]struct{}
	mu        sync.Mutex
	nextID    uint64
	open      int
	provision sync.Mutex
}

func clusterFor(name string) (*cluster, error) {
	registry.mu.Lock()
	if cl := registry.clusters[name]; cl != nil {
		registry.mu.Unlock()
		return cl, nil
	}
	if pending := registry.initializing[name]; pending != nil {
		registry.mu.Unlock()
		<-pending.done
		return pending.cl, pending.err
	}
	if registry.initializing == nil {
		registry.initializing = make(map[string]*clusterInit)
	}
	pending := &clusterInit{done: make(chan struct{})}
	registry.initializing[name] = pending
	registry.mu.Unlock()

	cl := &cluster{name: name, engine: engine.NewWithSettings(nil, "postgres", false), known: make(map[string]struct{}), nextID: 1}
	boot, err := cl.startBootstrap(context.Background(), session.SessionStart{ID: 1, Defaults: pgsession.SettingNames(cl.known)})
	if boot != nil {
		err = endClusterSession(boot, err)
	}
	if err != nil {
		cl = nil
	}

	registry.mu.Lock()
	if err == nil {
		if registry.clusters == nil {
			registry.clusters = make(map[string]*cluster)
		}
		registry.clusters[name] = cl
	}
	pending.cl, pending.err = cl, err
	delete(registry.initializing, name)
	close(pending.done)
	registry.mu.Unlock()
	return cl, err
}

func (cl *cluster) attach() {
	cl.mu.Lock()
	cl.open++
	cl.mu.Unlock()
}

func (cl *cluster) detach() {
	cl.mu.Lock()
	cl.open--
	cl.mu.Unlock()
}

func (cl *cluster) newSessionID() (ids.SessionID, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.nextID >= math.MaxInt32 {
		return 0, errors.New("backend identity exhausted")
	}
	cl.nextID++
	return ids.SessionID(cl.nextID), nil
}

func (cl *cluster) admit(ctx context.Context, user, database string, defaults map[string]string) (*session.Session, ids.SessionID, *sqlstate.Error, error) {
	if _, ok := cl.engine.Roles().Lookup(user); !ok {
		if err := cl.bootstrap(ctx, "CREATE ROLE "+quoteIdent(user)+" LOGIN SUPERUSER"); err != nil && !clusterSQLState(err, "42710") {
			return nil, 0, nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		id, err := cl.newSessionID()
		if err != nil {
			return nil, 0, nil, err
		}
		s, notice, err := pgsession.Start(ctx, pgsession.StartConfig{
			Engine: cl.engine, ID: id, Role: user,
			Database: core.DatabaseSelector{Name: database, Explicit: true},
			Defaults: defaults, Known: cl.known,
		})
		if attempt != 0 || !clusterSQLState(err, "3D000") {
			return s, id, notice, err
		}
		if err := cl.bootstrap(ctx, "CREATE DATABASE "+quoteIdent(database)); err != nil && !clusterSQLState(err, "42P04") {
			return nil, 0, nil, err
		}
	}
}

func clusterSQLState(err error, code string) bool {
	var diagnostic interface{ SQLState() string }
	return errors.As(err, &diagnostic) && diagnostic.SQLState() == code
}

// startBootstrap releases admission whether startup succeeds or fails. Its
// caller owns terminal cleanup of any returned session.
func (cl *cluster) startBootstrap(ctx context.Context, start session.SessionStart) (*session.Session, error) {
	principal, err := cl.engine.ResolveLogin("postgres")
	if err != nil {
		return nil, err
	}
	admission, err := cl.engine.AdmitDatabase(ctx, principal, 1, core.DatabaseSelector{})
	if err != nil {
		return nil, err
	}
	defer admission.Release()
	return admission.Target().StartSession(ctx, admission, start)
}

func endClusterSession(s *session.Session, err error) error {
	s.RequestEnd(session.CleanClose)
	if cleanup := s.WaitEnd(context.Background()); cleanup != nil {
		if err == nil {
			return cleanup
		}
		return errors.Join(err, cleanup)
	}
	return err
}

func (cl *cluster) bootstrap(ctx context.Context, statement string) error {
	cl.provision.Lock()
	defer cl.provision.Unlock()
	boot, err := cl.startBootstrap(ctx, session.SessionStart{ID: 1})
	if err != nil {
		if boot != nil {
			return endClusterSession(boot, err)
		}
		return err
	}
	rec := &clusterRecorder{}
	protocol := pgsession.New(pgsession.Config{Session: boot, Context: ctx, Transport: rec})
	err = protocol.Dispatch(ctx, pgsession.Message{Tag: 'Q', Body: AppendQuery(nil, statement)})
	if err == nil {
		for _, message := range rec.messages {
			if message.tag != 'E' {
				continue
			}
			fields, decodeErr := DecodeErrorFields(message.body)
			if decodeErr != nil {
				err = decodeErr
				break
			}
			diagnostic := &sqlstate.Error{}
			for _, field := range fields {
				switch field.Code {
				case 'C':
					diagnostic.Code = field.Value
				case 'M':
					diagnostic.Message = field.Value
				case 'S':
					diagnostic.Severity = field.Value
				}
			}
			err = diagnostic
			break
		}
	}
	return endClusterSession(boot, err)
}

type clusterMessage struct {
	tag  byte
	body []byte
}

type clusterRecorder struct {
	messages []clusterMessage
}

var _ pgsession.Transport = (*clusterRecorder)(nil)

func (r *clusterRecorder) Send(tag byte, body []byte) error {
	r.messages = append(r.messages, clusterMessage{tag: tag, body: append([]byte(nil), body...)})
	return nil
}
func (*clusterRecorder) Flush() error                       { return nil }
func (*clusterRecorder) BeginFatal() error                  { return nil }
func (*clusterRecorder) Messages() <-chan pgsession.Message { return nil }
func (*clusterRecorder) Release(pgsession.Message)          {}
func (*clusterRecorder) Ended() <-chan error                { return nil }

func dropCluster(name string) error {
	for {
		registry.mu.Lock()
		if pending := registry.initializing[name]; pending != nil {
			registry.mu.Unlock()
			<-pending.done
			continue
		}
		cl := registry.clusters[name]
		if cl == nil {
			registry.mu.Unlock()
			return nil
		}
		cl.mu.Lock()
		open := cl.open
		cl.mu.Unlock()
		if open != 0 {
			registry.mu.Unlock()
			return fmt.Errorf("cluster \"%s\" has %d open connections", name, open)
		}
		delete(registry.clusters, name)
		registry.mu.Unlock()
		return nil
	}
}
