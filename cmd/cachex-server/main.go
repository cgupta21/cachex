package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/eviction"
	"cachex/internal/expiration"
	"cachex/internal/metrics"
	"cachex/internal/mgmt"
	"cachex/internal/persistence"
	"cachex/internal/replication"
	"cachex/internal/security"
	"cachex/internal/server"
	"cachex/internal/storage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "cachex-server: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("cachex-server", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to optional JSON configuration file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	logger, err := config.NewLogger(cfg, os.Stdout)
	if err != nil {
		return fmt.Errorf("configure logger: %w", err)
	}

	policy, err := eviction.ParsePolicy(cfg.EvictionPolicy)
	if err != nil {
		return fmt.Errorf("parse eviction policy: %w", err)
	}

	fsyncPolicy, err := persistence.ParseFsyncPolicy(cfg.AOFFsync)
	if err != nil {
		return fmt.Errorf("parse AOF fsync policy: %w", err)
	}

	var users []security.UserSpec
	if cfg.AuthAdminPassword != "" {
		users = append(users, security.UserSpec{Username: "admin", Password: cfg.AuthAdminPassword, Role: security.RoleAdmin})
	}
	if cfg.AuthReadWritePassword != "" {
		users = append(users, security.UserSpec{Username: "rw", Password: cfg.AuthReadWritePassword, Role: security.RoleReadWrite})
	}
	if cfg.AuthReadOnlyPassword != "" {
		users = append(users, security.UserSpec{Username: "ro", Password: cfg.AuthReadOnlyPassword, Role: security.RoleReadOnly})
	}
	authMgr := security.NewAuthManager(users, cfg.MaxAuthAttempts, cfg.AuthWindow.Duration)

	m := metrics.New()
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		MaxMemoryBytes: cfg.MaxMemoryBytes,
		Policy:         policy,
		Metrics:        m,
	})
	persistMgr := persistence.NewManager(store, persistence.Options{
		DataDir:          cfg.DataDir,
		AOFEnabled:       cfg.AOFEnabled,
		AOFFsync:         fsyncPolicy,
		SnapshotEnabled:  cfg.SnapshotEnabled,
		SnapshotInterval: cfg.SnapshotInterval.Duration,
		MaxRecordBytes:   cfg.MaxPersistRecordBytes,
		Logger:           logger,
	})

	eng := engine.NewEngine(store)
	if persistMgr.Enabled() {
		if err := engine.RegisterPersistenceCommands(eng.Registry(), persistMgr); err != nil {
			return fmt.Errorf("register persistence commands: %w", err)
		}
	} else {
		if err := engine.RegisterPersistenceCommands(eng.Registry(), nil); err != nil {
			return fmt.Errorf("register persistence commands: %w", err)
		}
	}

	expWorker := expiration.NewWorker(store, cfg.ExpirationInterval.Duration, cfg.ExpirationBatchSize, logger)
	tcpServer := server.NewTCPServer(cfg, logger, eng)
	tcpServer.SetAuth(authMgr)
	if persistMgr.Enabled() {
		tcpServer.SetDurabilityCheck(persistMgr.LastError)
		tcpServer.SetLastSaveFunc(persistMgr.LastSave)
	}
	if cfg.TLSEnabled {
		tlsCfg, err := security.LoadTLSConfig(cfg.TLSCertFile, cfg.TLSKeyFile, cfg.TLSClientCAFile)
		if err != nil {
			return fmt.Errorf("load TLS configuration: %w", err)
		}
		tcpServer.SetTLSConfig(tlsCfg)
	}

	replRole := replication.Role(cfg.ReplRole)
	replOpts := replication.Options{
		Role:              replRole,
		PrimaryAddr:       cfg.ReplPrimaryAddr,
		AuthUsername:      cfg.ReplAuthUsername,
		AuthPassword:      cfg.ReplAuthPassword,
		TLSEnabled:        cfg.ReplTLSEnabled,
		BacklogBytes:      cfg.ReplBacklogBytes,
		BacklogMaxEntries: cfg.ReplBacklogMaxEntries,
		ReconnectInterval: cfg.ReplReconnectInterval.Duration,
		HeartbeatInterval: cfg.ReplHeartbeatInterval.Duration,
		MaxRecordBytes:    cfg.MaxPersistRecordBytes,
		Logger:            logger,
	}
	if cfg.ReplTLSEnabled && cfg.ReplTLSCAFile != "" {
		replTLS, err := security.LoadClientTLSConfig(cfg.ReplTLSCAFile)
		if err != nil {
			return fmt.Errorf("load replication TLS CA configuration: %w", err)
		}
		replOpts.TLSConfig = replTLS
	}
	replMgr := replication.NewManager(store, replOpts)
	if persistMgr.Enabled() {
		replMgr.SetOnFullSync(func() error {
			if cfg.SnapshotEnabled {
				return persistMgr.Save()
			}
			return persistMgr.CompactAOF()
		})
	}
	tcpServer.SetReplication(replMgr)

	logger.Info(
		"cachex-server initialized",
		"phase", "11",
		"configured_address", cfg.Address(),
		"auth_enabled", authMgr.Enabled(),
		"tls_enabled", cfg.TLSEnabled,
		"max_memory_bytes", cfg.MaxMemoryBytes,
		"eviction_policy", string(policy),
		"aof_enabled", cfg.AOFEnabled,
		"snapshot_enabled", cfg.SnapshotEnabled,
		"repl_role", string(replRole),
		"repl_primary_addr", cfg.ReplPrimaryAddr,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	components := []server.Component{persistMgr, replMgr, expWorker, tcpServer}
	if cfg.MgmtEnabled {
		mgmtSrv := mgmt.NewServer(mgmt.Dependencies{
			Config:      cfg,
			Store:       store,
			Engine:      eng,
			TCPServer:   tcpServer,
			Persistence: persistMgr,
			Replication: replMgr,
			Auth:        authMgr,
			Logger:      logger,
			StaticDir:   "web/dist",
		})
		components = append(components, mgmtSrv)
	}

	lifecycle := server.NewLifecycle(cfg, logger, components...)
	return lifecycle.Run(ctx)
}
