package engine

import (
	"context"
	"fmt"
	"io"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/restore"
)

// ClusterState owns a committed cut and the immutable captures used to render
// its database streams. Writing the captures never holds the cluster mutex.
type ClusterState struct {
	Image core.ClusterImage
	dumps []*control.Capture
}

func CaptureClusterState(ctx context.Context, e *core.Engine) (*ClusterState, error) {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	image, targets, err := e.CaptureClusterImageLocked()
	if err != nil {
		return nil, err
	}
	captured := &ClusterState{Image: image, dumps: make([]*control.Capture, len(targets))}
	progress := e.Cluster.CopyReplicationOriginProgressLocked()
	for i, target := range targets {
		scope := control.ClusterDatabaseDump
		if i == len(targets)-1 {
			scope = control.ClusterFinalDatabaseDump
		}
		captured.dumps[i], err = captureDumpScopeLocked(target, ctx, scope, progress)
		if err != nil {
			return nil, fmt.Errorf("database %q: %w", target.DatabaseName, err)
		}
	}
	return captured, nil
}

func (state *ClusterState) WriteDatabase(ctx context.Context, index int, dst io.Writer) error {
	if err := control.Dump(ctx, state.dumps[index], dst); err != nil {
		return fmt.Errorf("database %q: %w", state.Image.Databases[index].Registration.Name, err)
	}
	return nil
}

// RestoreClusterState owns the unpublished candidate until all registration,
// native SQL, and deferred metadata have been validated and installed.
func RestoreClusterState(ctx context.Context, startup core.Startup, image core.ClusterImage, open func(ids.OID) (io.ReadCloser, error)) (*core.Engine, error) {
	startup.BootstrapUser, startup.BootstrapPassword = "", ""
	e, err := NewConfiguredCluster(ctx, startup)
	if err != nil {
		return nil, err
	}
	targets, firstOID, err := e.ProvisionClusterImage(ctx, image)
	if err != nil {
		return nil, err
	}
	for i, target := range targets {
		if err := replayClusterDatabase(ctx, target, firstOID, open); err != nil {
			return nil, fmt.Errorf("database %q: %w", target.DatabaseName, err)
		}
		// An earlier payload cannot acquire shared authority by replay order.
		if i != len(targets)-1 {
			for _, origin := range target.Catalog.Current().ReplicationOrigins() {
				if origin.Subscription == (ids.ObjectAddress{}) {
					return nil, fmt.Errorf("unexpected standalone replication origin in database stream")
				}
			}
		}
		for range catalog.OfKind[*catalog.Parameter](target.Catalog.State.Descriptors()) {
			return nil, fmt.Errorf("unexpected parameter ACL in database stream")
		}
	}
	if err := e.FinishClusterImage(image, targets); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e, nil
}

func replayClusterDatabase(ctx context.Context, target *core.Engine, oidFloor ids.OID, open func(ids.OID) (io.ReadCloser, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stage, err := target.ClusterRestoreStage(oidFloor)
	if err != nil {
		return err
	}
	src, err := open(target.Catalog.DatabaseAddress().ObjectID)
	if err != nil {
		return err
	}
	defer src.Close()
	return restore.Replay(ctx, target, stage, src, restore.TrustedCluster, nil)
}
