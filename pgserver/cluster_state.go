package pgserver

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
)

const (
	clusterStateName    = "stuntgres.state"
	clusterManifestName = "manifest.json"
	clusterStateVersion = 1
)

type clusterManifest struct {
	Version int
	Cluster core.ClusterImage
}

func clusterDatabaseMember(oid ids.OID) string {
	return "database/" + strconv.FormatUint(uint64(oid), 10) + ".sql"
}

func clusterDatabaseHeader(oid ids.OID) string {
	return "-- stuntgres cluster database " + strconv.FormatUint(uint64(oid), 10) + "\n"
}

func openClusterDatabase(file *zip.File, oid ids.OID) (io.ReadCloser, error) {
	raw, err := file.Open()
	if err != nil {
		return nil, err
	}
	source := bufio.NewReader(raw)
	want := clusterDatabaseHeader(oid)
	header, err := source.Peek(len(want))
	if err != nil || string(header) != want {
		raw.Close()
		return nil, fmt.Errorf("cluster database stream does not match OID %d", oid)
	}
	_, _ = source.Discard(len(want))
	return struct {
		io.Reader
		io.Closer
	}{source, raw}, nil
}

func loadClusterState(ctx context.Context, dir string, startup core.Startup) (_ *core.Engine, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("load cluster state: %w", err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, clusterStateName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		_, markerErr := os.Lstat(filepath.Join(dir, "PG_VERSION"))
		switch {
		case markerErr == nil:
			return nil, fmt.Errorf("initialized data directory is missing %s", clusterStateName)
		case errors.Is(markerErr, os.ErrNotExist):
			return nil, nil
		default:
			return nil, markerErr
		}
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", clusterStateName)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	manifest, streams, err := readClusterManifest(archive.File)
	if err != nil {
		return nil, err
	}
	return engine.RestoreClusterState(ctx, startup, manifest.Cluster, func(oid ids.OID) (io.ReadCloser, error) {
		return openClusterDatabase(streams[clusterDatabaseMember(oid)], oid)
	})
}

func readClusterManifest(files []*zip.File) (manifest clusterManifest, streams map[string]*zip.File, err error) {
	streams = make(map[string]*zip.File, len(files))
	for _, file := range files {
		if streams[file.Name] != nil || file.Method != zip.Store || !file.Mode().IsRegular() || file.UncompressedSize64 == 0 {
			return manifest, nil, fmt.Errorf("invalid cluster archive member")
		}
		streams[file.Name] = file
	}
	file := streams[clusterManifestName]
	if file == nil {
		return manifest, nil, fmt.Errorf("missing cluster manifest")
	}
	reader, err := file.Open()
	if err != nil {
		return manifest, nil, err
	}
	defer reader.Close()
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		// Diagnostics must not expose a credential from malformed input.
		return manifest, nil, fmt.Errorf("invalid cluster manifest")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return manifest, nil, fmt.Errorf("trailing data or checksum failure in cluster manifest")
	}
	if manifest.Version != clusterStateVersion {
		return manifest, nil, fmt.Errorf("unsupported cluster state version %d", manifest.Version)
	}
	delete(streams, clusterManifestName)
	if len(manifest.Cluster.Databases) == 0 || len(streams) != len(manifest.Cluster.Databases) {
		return manifest, nil, fmt.Errorf("cluster archive does not match the database inventory")
	}
	// The core validates unique, ordered database identities before opening
	// any payload; all archive entries must be accounted for by that inventory.
	for _, database := range manifest.Cluster.Databases {
		if streams[clusterDatabaseMember(database.Registration.OID)] == nil {
			return manifest, nil, fmt.Errorf("missing database stream for OID %d", database.Registration.OID)
		}
	}
	return manifest, streams, nil
}

// The caller owns PGDATA exclusion and has quiesced every session. No file is
// replaced until its complete new generation has been written and synced.
// allowPublish, when supplied, orders the commit decision against shutdown.
func saveClusterState(ctx context.Context, dir string, e *core.Engine, allowPublish func() bool) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("save cluster state: %w", err)
		}
	}()
	state, err := engine.CaptureClusterState(ctx, e)
	if err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	file, err := os.CreateTemp(dir, ".stuntgres-state-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		if removeErr := os.Remove(temporary); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}()
	if err := writeClusterArchive(ctx, file, state); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	closeErr := file.Close()
	file = nil
	if closeErr != nil {
		return closeErr
	}
	return publishClusterState(ctx, directory, temporary, allowPublish)
}

type clusterStateDirectory interface {
	Name() string
	Sync() error
}

func publishClusterState(ctx context.Context, directory clusterStateDirectory, temporary string, allowPublish func() bool) error {
	target := filepath.Join(directory.Name(), clusterStateName)
	previous := temporary + ".previous"
	if err := os.Link(target, previous); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		previous = ""
	} else {
		defer func() {
			if previous != "" {
				// A stale backup is not loadable state. Cleanup cannot undo
				// a successful publication or change its result.
				_ = os.Remove(previous)
			}
		}()
		// Make the rollback link durable before replacing the current name.
		if err := directory.Sync(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if allowPublish != nil && !allowPublish() {
		return context.Canceled
	}
	if err := os.Rename(temporary, target); err != nil {
		return err
	}
	if err := directory.Sync(); err != nil {
		rollbackErr := rollbackClusterState(directory, target, previous)
		// The link was either renamed back or is the only name the prior
		// generation has left. In neither case should cleanup remove it.
		previous = ""
		if rollbackErr != nil {
			return fmt.Errorf("cluster state publication and durability are uncertain: %w",
				errors.Join(err, fmt.Errorf("rollback: %w", rollbackErr)))
		}
		return err
	}
	return nil
}

func rollbackClusterState(directory clusterStateDirectory, target, previous string) error {
	var err error
	if previous == "" {
		err = os.Remove(target)
	} else {
		err = os.Rename(previous, target)
	}
	if err != nil {
		return err
	}
	return directory.Sync()
}

func writeClusterArchive(ctx context.Context, file io.Writer, state *engine.ClusterState) error {
	archive := zip.NewWriter(file)
	create := func(name string) (io.Writer, error) {
		header := zip.FileHeader{Name: name, Method: zip.Store}
		header.SetMode(0600)
		return archive.CreateHeader(&header)
	}
	dst, err := create(clusterManifestName)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(dst).Encode(clusterManifest{clusterStateVersion, state.Image}); err != nil {
		return err
	}
	for i, database := range state.Image.Databases {
		dst, err := create(clusterDatabaseMember(database.Registration.OID))
		if err != nil {
			return err
		}
		if _, err := io.WriteString(dst, clusterDatabaseHeader(database.Registration.OID)); err != nil {
			return err
		}
		if err := state.WriteDatabase(ctx, i, dst); err != nil {
			return err
		}
	}
	return archive.Close()
}
