package pgserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"stuntgres/internal/engine/core"
)

type clusterStateSyncFailure struct {
	*os.File
	previous string
	failure  error
	attempts int
}

func (d *clusterStateSyncFailure) Sync() error {
	d.attempts++
	if d.attempts != 2 {
		return d.File.Sync()
	}
	if d.previous != "" {
		if err := os.Remove(d.previous); err != nil {
			return err
		}
	}
	return d.failure
}

func TestEmbeddedServerClusterPublicationRecovery(t *testing.T) {
	ctx := context.Background()
	prior, _, err := prepareCluster(ctx, Config{Cluster: &ClusterConfig{BootstrapDatabase: "prior_generation"}})
	if err != nil {
		t.Fatal(err)
	}
	staged, _, err := prepareCluster(ctx, Config{Cluster: &ClusterConfig{BootstrapDatabase: "staged_generation"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"abort", "sync failure", "rollback failure"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := saveClusterState(ctx, dir, prior.engine, nil); err != nil {
				t.Fatal(err)
			}
			if name == "abort" {
				err := saveClusterState(ctx, dir, staged.engine, func() bool { return false })
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("aborted save: %v", err)
				}
				requireClusterGeneration(t, ctx, dir, "prior_generation", "staged_generation")
				return
			}

			stagingDir := t.TempDir()
			if err := saveClusterState(ctx, stagingDir, staged.engine, nil); err != nil {
				t.Fatal(err)
			}
			temporary := filepath.Join(dir, ".staged")
			if err := os.Rename(filepath.Join(stagingDir, clusterStateName), temporary); err != nil {
				t.Fatal(err)
			}
			directory, err := os.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer directory.Close()
			syncErr := errors.New("injected final directory sync failure")
			failing := &clusterStateSyncFailure{File: directory, failure: syncErr}
			if name == "rollback failure" {
				failing.previous = temporary + ".previous"
			}
			err = publishClusterState(ctx, failing, temporary, nil)
			if !errors.Is(err, syncErr) {
				t.Fatalf("publish error = %v, want final directory sync failure", err)
			}
			if name == "rollback failure" {
				if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "cluster state publication and durability are uncertain") {
					t.Fatalf("publish error = %v, want uncertainty with rollback cause", err)
				}
				return
			}
			requireClusterGeneration(t, ctx, dir, "prior_generation", "staged_generation")
		})
	}
}

func requireClusterGeneration(t *testing.T, ctx context.Context, dir, want, absent string) {
	t.Helper()
	restored, err := loadClusterState(ctx, dir, core.Startup{})
	if err != nil || restored == nil {
		t.Fatalf("load cluster state: got engine %t, %v", restored != nil, err)
	}
	if _, err := restored.SelectDatabase(ctx, want); err != nil {
		t.Fatalf("restored generation missing database %q: %v", want, err)
	}
	if _, err := restored.SelectDatabase(ctx, absent); err == nil {
		t.Fatalf("restored generation includes unexpected database %q", absent)
	}
}
