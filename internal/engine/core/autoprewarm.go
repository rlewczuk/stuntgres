package core

import (
	"context"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"weak"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
)

const defaultAutoprewarmInterval = 300 * time.Second

var autoprewarmWorkerID atomic.Uint64

// The cluster mutex owns configuration, the detached latest image and the
// active generation. The timer and its cleanup do not keep the cluster alive.
type autoprewarmState struct {
	interval time.Duration
	disabled bool
	image    []logicalBufferKey
	worker   uint64
	timer    *time.Timer
	cleanup  runtime.Cleanup
}

// InitAutoprewarm attaches explicit configuration to the unpublished live
// cluster after fallible provisioning. Template and Restore factories do not
// call it; their clusters get the same lazy manual defaults as an ordinary host.
func (e *Engine) InitAutoprewarm(preload, disabled bool, interval time.Duration) {
	c := e.Cluster
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.autoprewarm = &autoprewarmState{interval: interval, disabled: disabled}
	if preload && !disabled {
		c.armAutoprewarmLocked(interval)
	}
}

func (c *DatabaseCluster) autoprewarmLocked() *autoprewarmState {
	if c.autoprewarm == nil {
		c.autoprewarm = &autoprewarmState{interval: defaultAutoprewarmInterval}
	}
	return c.autoprewarm
}

func (c *DatabaseCluster) startAutoprewarmLocked() error {
	s := c.autoprewarmLocked()
	if s.disabled {
		return sqlstate.New("55000", "autoprewarm is disabled")
	}
	if s.worker != 0 {
		return sqlstate.New("55000", fmt.Sprintf("autoprewarm worker is already running under PID %d", s.worker))
	}
	c.armAutoprewarmLocked(0)
	return nil
}

func (c *DatabaseCluster) armAutoprewarmLocked(delay time.Duration) {
	s := c.autoprewarm
	worker := autoprewarmWorkerID.Add(1)
	s.worker = worker
	if s.interval == 0 {
		return
	}
	target := weak.Make(c)
	timer := time.AfterFunc(delay, func() { autoprewarmTick(target, worker) })
	s.timer = timer
	s.cleanup = runtime.AddCleanup(c, stopAutoprewarmTimer, timer)
}

func stopAutoprewarmTimer(timer *time.Timer) { timer.Stop() }

func autoprewarmTick(target weak.Pointer[DatabaseCluster], worker uint64) {
	c := target.Value()
	if c == nil {
		return
	}
	c.Mu.Lock()
	s := c.autoprewarm
	if s != nil && s.worker == worker && s.timer != nil {
		c.captureAutoprewarmLocked(nil)
		s.timer.Reset(s.interval)
	}
	c.Mu.Unlock()
	runtime.KeepAlive(c)
}

// Both modes copy only occupied coordinates. Using the already obtained
// cancellation channel avoids calling Context methods under the cache lock.
func (c *logicalBufferCache) autoprewarmImage(done <-chan struct{}, permanentOnly bool) []logicalBufferKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	var image []logicalBufferKey
	for key, entry := range c.byKey {
		if done != nil {
			select {
			case <-done:
				return nil
			default:
			}
		}
		if permanentOnly && !entry.permanent {
			continue
		}
		if image == nil {
			image = make([]logicalBufferKey, 0, len(c.byKey))
		}
		image = append(image, key)
	}
	return image
}

func (c *DatabaseCluster) captureAutoprewarmLocked(ctx context.Context) (int64, error) {
	var image []logicalBufferKey
	if c.buffercache != nil {
		var done <-chan struct{}
		if ctx != nil {
			done = ctx.Done()
		}
		image = c.buffercache.autoprewarmImage(done, ctx == nil)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	if c.autoprewarm != nil || len(image) != 0 {
		c.autoprewarmLocked().image = image
	}
	return int64(len(image)), nil
}

func (c *DatabaseCluster) retireAutoprewarmImageLocked(domain *ids.Domain, epoch ids.CatalogEpoch) {
	s := c.autoprewarm
	if s == nil {
		return
	}
	kept := 0
	for _, key := range s.image {
		if key.domain != domain || key.epoch != epoch {
			kept++
		}
	}
	if kept == len(s.image) {
		return
	}
	var next []logicalBufferKey
	if kept != 0 {
		next = make([]logicalBufferKey, 0, kept)
		for _, key := range s.image {
			if key.domain != domain || key.epoch != epoch {
				next = append(next, key)
			}
		}
	}
	s.image = next
}

// Autoprewarm takes live statement/owner authority before the cluster lock
// and rechecks the exact installed routine and its current ACL before effects.
func (r contribRuntime) Autoprewarm(n plan.InstalledAutoprewarmExpr) (int64, error) {
	host := r.Host
	if err := host.Active(); err != nil {
		return 0, err
	}
	op := host.Operation()
	ctx := op.Context()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	host.LockOwnerEngine()
	defer host.UnlockOwnerEngine()
	auth, err := host.RoutineAuthorizationLocked()
	if err != nil {
		return 0, err
	}
	view := auth.Access()
	if n.Procedure == nil || n.CallRoutineReference() != n.Procedure ||
		n.Ref.Domain() != view.Catalog.CatalogOwner().Domain || n.Ref.Epoch != view.Catalog.Epoch() {
		return 0, ids.ErrCatalogReplaced
	}
	current, ok := view.Catalog.Procedure(n.Ref.Address)
	if !ok || !routine.SameRoutineDeclaration(current, n.Procedure) {
		return 0, ids.ErrCatalogReplaced
	}
	call := n.Autoprewarm
	call.RoutineReference = current
	if err := extension.ValidateAutoprewarmCall(view.Catalog, current, call); err != nil {
		return 0, err
	}
	if err := auth.Check(access.Requirement{Object: n.Ref, Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true}); err != nil {
		return 0, err
	}
	e := host.scope().Engine()
	if err := e.registeredLogicalBufferOwnerLocked(); err != nil {
		return 0, ids.ErrCatalogReplaced
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if n.Kind == functions.AutoprewarmStart {
		if err := CheckRestoreEffect(op); err != nil {
			return 0, err
		}
		return 0, e.Cluster.startAutoprewarmLocked()
	}
	return e.Cluster.captureAutoprewarmLocked(ctx)
}
