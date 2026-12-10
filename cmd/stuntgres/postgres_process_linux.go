//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"stuntgres/internal/engine/functions"
	"stuntgres/pgserver"
)

func runPostgresServer(opts postgresOptions, config postgresConfig, log postgresLog) (err error) {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP)
	defer signal.Stop(signals)

	data, err := acquirePostgresData(config.dataDir, opts.started)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, data.close()) }()
	restoring, marker, err := data.checkState()
	if err != nil {
		return err
	}
	// Report the configured path, but keep state I/O on the locked directory
	// even if a component of that path changes.
	cluster := &pgserver.ClusterConfig{
		DataDir: config.dataDir, ConfigFile: config.file,
		StateDir: "/proc/self/fd/" + strconv.FormatUint(uint64(data.dir.Fd()), 10),
		Settings: opts.settings, FileSettings: config.settings,
	}
	config.settings = nil
	cluster.HBA, err = opts.hbaRules()
	if err != nil {
		return err
	}
	if !restoring {
		if err := opts.bootstrap(cluster); err != nil {
			return err
		}
	}
	ctx := context.Background()
	srv, err := pgserver.Open(ctx, pgserver.Config{Postgres: true, Cluster: cluster, LogDir: opts.logDir})
	cluster.BootstrapPassword = "" // Open snapshots it; Prepare drops its copy.
	if err != nil {
		return err
	}
	defer func() {
		select {
		case <-srv.Done():
		default:
			err = errors.Join(err, srv.Close())
		}
	}()
	if err := srv.Prepare(); err != nil {
		return err
	}
	if !marker {
		if err := data.publishVersion(); err != nil {
			return err
		}
	}

	log.print("LOG", "starting "+functions.EmbeddedVersionBanner)
	if err := srv.Start(); err != nil {
		return err
	}
	port, socketDir, address := log.postgresListeners(srv.Addrs())
	for _, warning := range srv.ListenWarnings() {
		log.print("WARNING", warning)
	}
	if err := data.markReady(port, socketDir, address); err != nil {
		return err
	}
	log.print("LOG", "database system is ready to accept connections")
	return waitPostgres(srv, config, log, signals)
}

func (l postgresLog) postgresListeners(addrs []net.Addr) (port int, socketDir, address string) {
	for _, addr := range addrs {
		switch a := addr.(type) {
		case *net.TCPAddr:
			family, ip := "IPv6", a.IP.String()
			if a.IP.To4() != nil {
				family = "IPv4"
			}
			if a.Zone != "" {
				ip += "%" + a.Zone
			}
			if address == "" {
				address, port = ip, a.Port
			}
			l.print("LOG", fmt.Sprintf("listening on %s address %q, port %d", family, ip, a.Port))
		case *net.UnixAddr:
			if socketDir == "" {
				socketDir = filepath.Dir(a.Name)
				if port == 0 {
					// The server names bound file sockets .s.PGSQL.<port>.
					port, _ = strconv.Atoi(strings.TrimPrefix(filepath.Base(a.Name), ".s.PGSQL."))
				}
			}
			l.print("LOG", fmt.Sprintf("listening on Unix socket %q", a.Name))
		}
	}
	return port, socketDir, address
}

func waitPostgres(srv *pgserver.Server, config postgresConfig, log postgresLog, signals <-chan os.Signal) error {
	ctx := context.Background()
	// PostgresShutdown selects the mode before waiting. Cancel only the wait;
	// this loop owns the final join so it can continue accepting signals.
	nowait, cancel := context.WithCancel(ctx)
	cancel()
	var mode pgserver.PostgresShutdownMode
	var stopping bool
	for {
		select {
		case <-srv.Done():
			err := srv.Err()
			if err == nil && stopping && mode != pgserver.PostgresImmediate {
				log.print("LOG", "database system is shut down")
			}
			return err
		case sig := <-signals:
			if sig == syscall.SIGHUP {
				if !stopping {
					log.print("LOG", "received SIGHUP, reloading configuration files")
					config.reload(ctx, srv, log)
				}
				continue
			}
			var next pgserver.PostgresShutdownMode
			var name string
			switch sig {
			case syscall.SIGTERM:
				next, name = pgserver.PostgresSmart, "smart"
			case syscall.SIGINT:
				next, name = pgserver.PostgresFast, "fast"
			case syscall.SIGQUIT:
				next, name = pgserver.PostgresImmediate, "immediate"
			}
			if stopping && next <= mode {
				continue
			}
			_ = srv.PostgresShutdown(nowait, next)
			stopping, mode = true, next
			log.print("LOG", "received "+name+" shutdown request")
			if mode == pgserver.PostgresFast {
				log.print("LOG", "aborting any active transactions")
			}
		}
	}
}

func (c postgresConfig) reload(ctx context.Context, srv *pgserver.Server, log postgresLog) {
	file, err := c.read()
	var syntax *postgresConfigError
	if errors.As(err, &syntax) {
		log.diagnostics("LOG", syntax.err)
		log.print("LOG", fmt.Sprintf("configuration file %q contains errors; no changes were applied", c.file))
		return
	}
	if err == nil {
		err = srv.Reload(ctx, file)
	}
	if err != nil {
		log.diagnostics("LOG", err)
	}
}
