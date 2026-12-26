package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"cachex/internal/eviction"
	"cachex/internal/persistence"
)

const (
	// DefaultHost is the default bind address for CACHEX.
	DefaultHost = "127.0.0.1"
	// DefaultPort is the default TCP port for CACHEX (avoids Redis default 6379).
	DefaultPort = 6380
	// DefaultLogLevel is the default structured logging level.
	DefaultLogLevel = "info"
	// DefaultLogFormat is the default structured logging format.
	DefaultLogFormat = "text"
	// DefaultShutdownTimeout is the default graceful shutdown deadline.
	DefaultShutdownTimeout = 5 * time.Second
	// MaxShutdownTimeout is the maximum allowed graceful shutdown deadline.
	MaxShutdownTimeout = 5 * time.Minute
	// DefaultMaxConnections is the default concurrent TCP client limit.
	DefaultMaxConnections = 128
	// DefaultReadTimeout is the default per-command TCP read deadline.
	DefaultReadTimeout = 30 * time.Second
	// DefaultWriteTimeout is the default per-command TCP write deadline.
	DefaultWriteTimeout = 10 * time.Second
	// DefaultMaxRequestBytes is the default maximum size of a single RESP2 request.
	DefaultMaxRequestBytes = 1 << 20
	// DefaultMaxBulkBytes is the default maximum size of a single RESP2 bulk string.
	DefaultMaxBulkBytes = 512 << 10
	// DefaultMaxArrayElements is the default maximum number of elements in a RESP2 array.
	DefaultMaxArrayElements = 1024
	// DefaultMaxNestingDepth is the default maximum nesting depth for RESP2 arrays.
	DefaultMaxNestingDepth = 8
	// DefaultMaxMemoryBytes is the default logical memory cap (0 = unlimited).
	DefaultMaxMemoryBytes int64 = 0
	// DefaultEvictionPolicy is the default eviction policy.
	DefaultEvictionPolicy = "noeviction"
	// DefaultExpirationInterval is the default background expiration sweep interval.
	DefaultExpirationInterval = 100 * time.Millisecond
	// DefaultExpirationBatchSize is the default max expired keys removed per sweep.
	DefaultExpirationBatchSize = 64
	// DefaultAOFFsync is the default AOF fsync policy.
	DefaultAOFFsync = "everysec"
	// DefaultSnapshotInterval is the default automatic snapshot interval.
	DefaultSnapshotInterval = 5 * time.Minute
	// DefaultMaxPersistRecordBytes is the default max size of one AOF/snapshot record.
	DefaultMaxPersistRecordBytes = 4 << 20
	// DefaultMaxAuthAttempts is the default max failed AUTH attempts per window.
	DefaultMaxAuthAttempts = 5
	// DefaultAuthWindow is the default AUTH rate-limit window.
	DefaultAuthWindow = time.Minute
	// DefaultMaxTxQueueBytes is the default max queued bytes per transaction.
	DefaultMaxTxQueueBytes = 256 << 10
	// DefaultMaxResponseBytes is the default max serialized response bytes.
	DefaultMaxResponseBytes = 4 << 20
	// DefaultMaxSubscriptions is the default max Pub/Sub subscriptions per client.
	DefaultMaxSubscriptions = 64
	// DefaultMgmtHost is the default loopback-only HTTP management API host.
	DefaultMgmtHost = "127.0.0.1"
	// DefaultMgmtPort is the default HTTP management API port.
	DefaultMgmtPort = 6381
	// DefaultReplicationRole is the default replication role.
	DefaultReplicationRole = "primary"
	// DefaultReplicationBacklogBytes is the default replication backlog cap.
	DefaultReplicationBacklogBytes = 4 << 20
	// DefaultReplicationBacklogMaxEntries is the default max backlog records.
	DefaultReplicationBacklogMaxEntries = 4096
	// DefaultReplicationReconnectInterval is the default replica reconnect delay.
	DefaultReplicationReconnectInterval = 1 * time.Second
	// DefaultReplicationHeartbeatInterval is the default heartbeat interval.
	DefaultReplicationHeartbeatInterval = 1 * time.Second
)

const (
	envHost                  = "CACHEX_HOST"
	envPort                  = "CACHEX_PORT"
	envLogLevel              = "CACHEX_LOG_LEVEL"
	envLogFormat             = "CACHEX_LOG_FORMAT"
	envShutdownTimeout       = "CACHEX_SHUTDOWN_TIMEOUT"
	envMaxConnections        = "CACHEX_MAX_CONNECTIONS"
	envReadTimeout           = "CACHEX_READ_TIMEOUT"
	envWriteTimeout          = "CACHEX_WRITE_TIMEOUT"
	envMaxRequestBytes       = "CACHEX_MAX_REQUEST_BYTES"
	envMaxBulkBytes          = "CACHEX_MAX_BULK_BYTES"
	envMaxArrayElements      = "CACHEX_MAX_ARRAY_ELEMENTS"
	envMaxNestingDepth       = "CACHEX_MAX_NESTING_DEPTH"
	envMaxMemoryBytes        = "CACHEX_MAX_MEMORY_BYTES"
	envEvictionPolicy        = "CACHEX_EVICTION_POLICY"
	envExpirationInterval    = "CACHEX_EXPIRATION_INTERVAL"
	envExpirationBatchSize   = "CACHEX_EXPIRATION_BATCH_SIZE"
	envDataDir               = "CACHEX_DATA_DIR"
	envAOFEnabled            = "CACHEX_AOF_ENABLED"
	envAOFFsync              = "CACHEX_AOF_FSYNC"
	envSnapshotEnabled       = "CACHEX_SNAPSHOT_ENABLED"
	envSnapshotInterval      = "CACHEX_SNAPSHOT_INTERVAL"
	envMaxPersistRecordBytes = "CACHEX_MAX_PERSIST_RECORD_BYTES"
	envTLSEnabled            = "CACHEX_TLS_ENABLED"
	envTLSCertFile           = "CACHEX_TLS_CERT_FILE"
	envTLSKeyFile            = "CACHEX_TLS_KEY_FILE"
	envTLSClientCAFile       = "CACHEX_TLS_CLIENT_CA_FILE"
	envAuthAdminPassword     = "CACHEX_AUTH_ADMIN_PASSWORD"
	envAuthRWPassword        = "CACHEX_AUTH_RW_PASSWORD"
	envAuthROPassword        = "CACHEX_AUTH_RO_PASSWORD"
	envMaxAuthAttempts       = "CACHEX_MAX_AUTH_ATTEMPTS"
	envAuthWindow            = "CACHEX_AUTH_WINDOW"
	envMaxRequestsPerSec     = "CACHEX_MAX_REQUESTS_PER_SEC"
	envMaxTxQueueBytes       = "CACHEX_MAX_TX_QUEUE_BYTES"
	envMaxResponseBytes      = "CACHEX_MAX_RESPONSE_BYTES"
	envMaxSubscriptions      = "CACHEX_MAX_SUBSCRIPTIONS"
	envMgmtEnabled           = "CACHEX_MGMT_ENABLED"
	envMgmtHost              = "CACHEX_MGMT_HOST"
	envMgmtPort              = "CACHEX_MGMT_PORT"
	envReplRole              = "CACHEX_REPL_ROLE"
	envReplPrimaryAddr       = "CACHEX_REPL_PRIMARY_ADDR"
	envReplAuthUsername      = "CACHEX_REPL_AUTH_USERNAME"
	envReplAuthPassword      = "CACHEX_REPL_AUTH_PASSWORD"
	envReplTLSEnabled        = "CACHEX_REPL_TLS_ENABLED"
	envReplTLSCAFile         = "CACHEX_REPL_TLS_CA_FILE"
	envReplBacklogBytes      = "CACHEX_REPL_BACKLOG_BYTES"
	envReplBacklogMaxEntries = "CACHEX_REPL_BACKLOG_MAX_ENTRIES"
	envReplReconnectInterval = "CACHEX_REPL_RECONNECT_INTERVAL"
	envReplHeartbeatInterval = "CACHEX_REPL_HEARTBEAT_INTERVAL"
)

// Duration wraps time.Duration so JSON configuration files can use readable
// Go duration strings such as "5s" or "500ms".
type Duration struct {
	time.Duration
}

// MarshalJSON encodes the duration as a quoted string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.Duration.String())
}

// UnmarshalJSON decodes a duration from a JSON string (e.g. "5s").
func (d *Duration) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("duration must be a string: %w", err)
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	d.Duration = parsed
	return nil
}

// Config holds runtime configuration for CACHEX.
type Config struct {
	Host                  string   `json:"host"`
	Port                  int      `json:"port"`
	LogLevel              string   `json:"log_level"`
	LogFormat             string   `json:"log_format"`
	ShutdownTimeout       Duration `json:"shutdown_timeout"`
	MaxConnections        int      `json:"max_connections"`
	ReadTimeout           Duration `json:"read_timeout"`
	WriteTimeout          Duration `json:"write_timeout"`
	MaxRequestBytes       int      `json:"max_request_bytes"`
	MaxBulkBytes          int      `json:"max_bulk_bytes"`
	MaxArrayElements      int      `json:"max_array_elements"`
	MaxNestingDepth       int      `json:"max_nesting_depth"`
	MaxMemoryBytes        int64    `json:"max_memory_bytes"`
	EvictionPolicy        string   `json:"eviction_policy"`
	ExpirationInterval    Duration `json:"expiration_interval"`
	ExpirationBatchSize   int      `json:"expiration_batch_size"`
	DataDir               string   `json:"data_dir"`
	AOFEnabled            bool     `json:"aof_enabled"`
	AOFFsync              string   `json:"aof_fsync"`
	SnapshotEnabled       bool     `json:"snapshot_enabled"`
	SnapshotInterval      Duration `json:"snapshot_interval"`
	MaxPersistRecordBytes int      `json:"max_persist_record_bytes"`
	TLSEnabled            bool     `json:"tls_enabled"`
	TLSCertFile           string   `json:"tls_cert_file"`
	TLSKeyFile            string   `json:"tls_key_file"`
	TLSClientCAFile       string   `json:"tls_client_ca_file"`
	AuthAdminPassword     string   `json:"-"`
	AuthReadWritePassword string   `json:"-"`
	AuthReadOnlyPassword  string   `json:"-"`
	MaxAuthAttempts       int      `json:"max_auth_attempts"`
	AuthWindow            Duration `json:"auth_window"`
	MaxRequestsPerSec     int      `json:"max_requests_per_sec"`
	MaxTxQueueBytes       int      `json:"max_tx_queue_bytes"`
	MaxResponseBytes      int      `json:"max_response_bytes"`
	MaxSubscriptions      int      `json:"max_subscriptions"`
	MgmtEnabled           bool     `json:"mgmt_enabled"`
	MgmtHost              string   `json:"mgmt_host"`
	MgmtPort              int      `json:"mgmt_port"`
	ReplRole              string   `json:"repl_role"`
	ReplPrimaryAddr       string   `json:"repl_primary_addr"`
	ReplAuthUsername      string   `json:"repl_auth_username"`
	ReplAuthPassword      string   `json:"-"`
	ReplTLSEnabled        bool     `json:"repl_tls_enabled"`
	ReplTLSCAFile         string   `json:"repl_tls_ca_file"`
	ReplBacklogBytes      int      `json:"repl_backlog_bytes"`
	ReplBacklogMaxEntries int      `json:"repl_backlog_max_entries"`
	ReplReconnectInterval Duration `json:"repl_reconnect_interval"`
	ReplHeartbeatInterval Duration `json:"repl_heartbeat_interval"`
}

// DefaultConfig returns a Config populated with safe defaults.
func DefaultConfig() Config {
	return Config{
		Host:                  DefaultHost,
		Port:                  DefaultPort,
		LogLevel:              DefaultLogLevel,
		LogFormat:             DefaultLogFormat,
		ShutdownTimeout:       Duration{Duration: DefaultShutdownTimeout},
		MaxConnections:        DefaultMaxConnections,
		ReadTimeout:           Duration{Duration: DefaultReadTimeout},
		WriteTimeout:          Duration{Duration: DefaultWriteTimeout},
		MaxRequestBytes:       DefaultMaxRequestBytes,
		MaxBulkBytes:          DefaultMaxBulkBytes,
		MaxArrayElements:      DefaultMaxArrayElements,
		MaxNestingDepth:       DefaultMaxNestingDepth,
		MaxMemoryBytes:        DefaultMaxMemoryBytes,
		EvictionPolicy:        DefaultEvictionPolicy,
		ExpirationInterval:    Duration{Duration: DefaultExpirationInterval},
		ExpirationBatchSize:   DefaultExpirationBatchSize,
		DataDir:               "",
		AOFEnabled:            false,
		AOFFsync:              DefaultAOFFsync,
		SnapshotEnabled:       false,
		SnapshotInterval:      Duration{Duration: DefaultSnapshotInterval},
		MaxPersistRecordBytes: DefaultMaxPersistRecordBytes,
		MaxAuthAttempts:       DefaultMaxAuthAttempts,
		AuthWindow:            Duration{Duration: DefaultAuthWindow},
		MaxRequestsPerSec:     0,
		MaxTxQueueBytes:       DefaultMaxTxQueueBytes,
		MaxResponseBytes:      DefaultMaxResponseBytes,
		MaxSubscriptions:      DefaultMaxSubscriptions,
		MgmtEnabled:           false,
		MgmtHost:              DefaultMgmtHost,
		MgmtPort:              DefaultMgmtPort,
		ReplRole:              DefaultReplicationRole,
		ReplBacklogBytes:      DefaultReplicationBacklogBytes,
		ReplBacklogMaxEntries: DefaultReplicationBacklogMaxEntries,
		ReplReconnectInterval: Duration{Duration: DefaultReplicationReconnectInterval},
		ReplHeartbeatInterval: Duration{Duration: DefaultReplicationHeartbeatInterval},
	}
}

// Address returns the formatted host:port network address.
func (c Config) Address() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// Load builds a validated Config using the following precedence order:
// defaults -> optional JSON file -> CACHEX_* environment variables.
func Load(path string) (Config, error) {
	return loadWithEnv(path, os.LookupEnv)
}

func loadWithEnv(path string, lookupEnv func(string) (string, bool)) (Config, error) {
	cfg := DefaultConfig()

	if path != "" {
		if err := applyFile(&cfg, path); err != nil {
			return Config{}, err
		}
	}

	if err := applyEnv(&cfg, lookupEnv); err != nil {
		return Config{}, err
	}

	cfg.normalize()

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func applyFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config file %q: %w", path, err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return fmt.Errorf("parse config file %q: %w", path, err)
	}
	return nil
}

func applyEnv(cfg *Config, lookupEnv func(string) (string, bool)) error {
	if v, ok := lookupEnv(envHost); ok {
		cfg.Host = v
	}

	if v, ok := lookupEnv(envPort); ok {
		port, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envPort, v, err)
		}
		cfg.Port = port
	}

	if v, ok := lookupEnv(envLogLevel); ok {
		cfg.LogLevel = v
	}

	if v, ok := lookupEnv(envLogFormat); ok {
		cfg.LogFormat = v
	}

	if v, ok := lookupEnv(envShutdownTimeout); ok {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envShutdownTimeout, v, err)
		}
		cfg.ShutdownTimeout = Duration{Duration: d}
	}

	if err := applyEnvInt(lookupEnv, envMaxConnections, &cfg.MaxConnections); err != nil {
		return err
	}
	if err := applyEnvDuration(lookupEnv, envReadTimeout, &cfg.ReadTimeout); err != nil {
		return err
	}
	if err := applyEnvDuration(lookupEnv, envWriteTimeout, &cfg.WriteTimeout); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxRequestBytes, &cfg.MaxRequestBytes); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxBulkBytes, &cfg.MaxBulkBytes); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxArrayElements, &cfg.MaxArrayElements); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxNestingDepth, &cfg.MaxNestingDepth); err != nil {
		return err
	}
	if v, ok := lookupEnv(envMaxMemoryBytes); ok {
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envMaxMemoryBytes, v, err)
		}
		cfg.MaxMemoryBytes = parsed
	}
	if v, ok := lookupEnv(envEvictionPolicy); ok {
		cfg.EvictionPolicy = v
	}
	if err := applyEnvDuration(lookupEnv, envExpirationInterval, &cfg.ExpirationInterval); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envExpirationBatchSize, &cfg.ExpirationBatchSize); err != nil {
		return err
	}
	if v, ok := lookupEnv(envDataDir); ok {
		cfg.DataDir = v
	}
	if v, ok := lookupEnv(envAOFEnabled); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envAOFEnabled, v, err)
		}
		cfg.AOFEnabled = b
	}
	if v, ok := lookupEnv(envAOFFsync); ok {
		cfg.AOFFsync = v
	}
	if v, ok := lookupEnv(envSnapshotEnabled); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envSnapshotEnabled, v, err)
		}
		cfg.SnapshotEnabled = b
	}
	if err := applyEnvDuration(lookupEnv, envSnapshotInterval, &cfg.SnapshotInterval); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxPersistRecordBytes, &cfg.MaxPersistRecordBytes); err != nil {
		return err
	}
	if v, ok := lookupEnv(envTLSEnabled); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envTLSEnabled, v, err)
		}
		cfg.TLSEnabled = b
	}
	if v, ok := lookupEnv(envTLSCertFile); ok {
		cfg.TLSCertFile = v
	}
	if v, ok := lookupEnv(envTLSKeyFile); ok {
		cfg.TLSKeyFile = v
	}
	if v, ok := lookupEnv(envTLSClientCAFile); ok {
		cfg.TLSClientCAFile = v
	}
	if v, ok := lookupEnv(envAuthAdminPassword); ok {
		cfg.AuthAdminPassword = v
	}
	if v, ok := lookupEnv(envAuthRWPassword); ok {
		cfg.AuthReadWritePassword = v
	}
	if v, ok := lookupEnv(envAuthROPassword); ok {
		cfg.AuthReadOnlyPassword = v
	}
	if err := applyEnvInt(lookupEnv, envMaxAuthAttempts, &cfg.MaxAuthAttempts); err != nil {
		return err
	}
	if err := applyEnvDuration(lookupEnv, envAuthWindow, &cfg.AuthWindow); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxRequestsPerSec, &cfg.MaxRequestsPerSec); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxTxQueueBytes, &cfg.MaxTxQueueBytes); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxResponseBytes, &cfg.MaxResponseBytes); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envMaxSubscriptions, &cfg.MaxSubscriptions); err != nil {
		return err
	}
	if v, ok := lookupEnv(envMgmtEnabled); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envMgmtEnabled, v, err)
		}
		cfg.MgmtEnabled = b
	}
	if v, ok := lookupEnv(envMgmtHost); ok {
		cfg.MgmtHost = v
	}
	if err := applyEnvInt(lookupEnv, envMgmtPort, &cfg.MgmtPort); err != nil {
		return err
	}
	if v, ok := lookupEnv(envReplRole); ok {
		cfg.ReplRole = v
	}
	if v, ok := lookupEnv(envReplPrimaryAddr); ok {
		cfg.ReplPrimaryAddr = v
	}
	if v, ok := lookupEnv(envReplAuthUsername); ok {
		cfg.ReplAuthUsername = v
	}
	if v, ok := lookupEnv(envReplAuthPassword); ok {
		cfg.ReplAuthPassword = v
	}
	if v, ok := lookupEnv(envReplTLSEnabled); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid %s value %q: %w", envReplTLSEnabled, v, err)
		}
		cfg.ReplTLSEnabled = b
	}
	if v, ok := lookupEnv(envReplTLSCAFile); ok {
		cfg.ReplTLSCAFile = v
	}
	if err := applyEnvInt(lookupEnv, envReplBacklogBytes, &cfg.ReplBacklogBytes); err != nil {
		return err
	}
	if err := applyEnvInt(lookupEnv, envReplBacklogMaxEntries, &cfg.ReplBacklogMaxEntries); err != nil {
		return err
	}
	if err := applyEnvDuration(lookupEnv, envReplReconnectInterval, &cfg.ReplReconnectInterval); err != nil {
		return err
	}
	if err := applyEnvDuration(lookupEnv, envReplHeartbeatInterval, &cfg.ReplHeartbeatInterval); err != nil {
		return err
	}

	return nil
}

func applyEnvInt(lookupEnv func(string) (string, bool), key string, dst *int) error {
	v, ok := lookupEnv(key)
	if !ok {
		return nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return fmt.Errorf("invalid %s value %q: %w", key, v, err)
	}
	*dst = parsed
	return nil
}

func applyEnvDuration(lookupEnv func(string) (string, bool), key string, dst *Duration) error {
	v, ok := lookupEnv(key)
	if !ok {
		return nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return fmt.Errorf("invalid %s value %q: %w", key, v, err)
	}
	*dst = Duration{Duration: d}
	return nil
}

func (c *Config) normalize() {
	c.Host = strings.TrimSpace(c.Host)
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	c.LogFormat = strings.ToLower(strings.TrimSpace(c.LogFormat))
	c.EvictionPolicy = strings.ToLower(strings.TrimSpace(c.EvictionPolicy))
	c.DataDir = strings.TrimSpace(c.DataDir)
	c.AOFFsync = strings.ToLower(strings.TrimSpace(c.AOFFsync))
	c.ReplRole = strings.ToLower(strings.TrimSpace(c.ReplRole))
	if c.ReplRole == "" {
		c.ReplRole = DefaultReplicationRole
	}
	c.ReplPrimaryAddr = strings.TrimSpace(c.ReplPrimaryAddr)
}

// Validate checks that all configuration values are within allowed bounds.
func (c Config) Validate() error {
	var errs []error

	if strings.TrimSpace(c.Host) == "" {
		errs = append(errs, errors.New("host must not be empty"))
	}

	if c.Port < 1 || c.Port > 65535 {
		errs = append(errs, fmt.Errorf("port must be between 1 and 65535, got %d", c.Port))
	}

	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log_level must be one of debug, info, warn, error; got %q", c.LogLevel))
	}

	switch strings.ToLower(strings.TrimSpace(c.LogFormat)) {
	case "text", "json":
	default:
		errs = append(errs, fmt.Errorf("log_format must be one of text, json; got %q", c.LogFormat))
	}

	if c.ShutdownTimeout.Duration <= 0 {
		errs = append(errs, fmt.Errorf("shutdown_timeout must be positive, got %s", c.ShutdownTimeout.Duration))
	} else if c.ShutdownTimeout.Duration > MaxShutdownTimeout {
		errs = append(errs, fmt.Errorf("shutdown_timeout must not exceed %s, got %s", MaxShutdownTimeout, c.ShutdownTimeout.Duration))
	}

	if c.MaxConnections < 1 {
		errs = append(errs, fmt.Errorf("max_connections must be positive, got %d", c.MaxConnections))
	}
	if c.ReadTimeout.Duration <= 0 {
		errs = append(errs, fmt.Errorf("read_timeout must be positive, got %s", c.ReadTimeout.Duration))
	}
	if c.WriteTimeout.Duration <= 0 {
		errs = append(errs, fmt.Errorf("write_timeout must be positive, got %s", c.WriteTimeout.Duration))
	}
	if c.MaxRequestBytes < 1 {
		errs = append(errs, fmt.Errorf("max_request_bytes must be positive, got %d", c.MaxRequestBytes))
	}
	if c.MaxBulkBytes < 1 {
		errs = append(errs, fmt.Errorf("max_bulk_bytes must be positive, got %d", c.MaxBulkBytes))
	}
	if c.MaxArrayElements < 1 {
		errs = append(errs, fmt.Errorf("max_array_elements must be positive, got %d", c.MaxArrayElements))
	}
	if c.MaxNestingDepth < 1 {
		errs = append(errs, fmt.Errorf("max_nesting_depth must be positive, got %d", c.MaxNestingDepth))
	}
	if c.MaxMemoryBytes < 0 {
		errs = append(errs, fmt.Errorf("max_memory_bytes must be non-negative, got %d", c.MaxMemoryBytes))
	}
	if _, err := eviction.ParsePolicy(c.EvictionPolicy); err != nil {
		errs = append(errs, err)
	}
	if c.ExpirationInterval.Duration <= 0 {
		errs = append(errs, fmt.Errorf("expiration_interval must be positive, got %s", c.ExpirationInterval.Duration))
	}
	if c.ExpirationBatchSize < 1 {
		errs = append(errs, fmt.Errorf("expiration_batch_size must be positive, got %d", c.ExpirationBatchSize))
	}
	if _, err := persistence.ParseFsyncPolicy(c.AOFFsync); err != nil {
		errs = append(errs, err)
	}
	if c.SnapshotInterval.Duration < 0 {
		errs = append(errs, fmt.Errorf("snapshot_interval must be non-negative, got %s", c.SnapshotInterval.Duration))
	}
	if c.MaxPersistRecordBytes < 1 {
		errs = append(errs, fmt.Errorf("max_persist_record_bytes must be positive, got %d", c.MaxPersistRecordBytes))
	}
	if (c.AOFEnabled || c.SnapshotEnabled) && c.DataDir == "" {
		errs = append(errs, errors.New("data_dir must not be empty when aof_enabled or snapshot_enabled is true"))
	}
	if c.TLSEnabled && (c.TLSCertFile == "" || c.TLSKeyFile == "") {
		errs = append(errs, errors.New("tls_cert_file and tls_key_file must be set when tls_enabled is true"))
	}
	if c.MaxAuthAttempts < 1 {
		errs = append(errs, fmt.Errorf("max_auth_attempts must be positive, got %d", c.MaxAuthAttempts))
	}
	if c.AuthWindow.Duration <= 0 {
		errs = append(errs, fmt.Errorf("auth_window must be positive, got %s", c.AuthWindow.Duration))
	}
	if c.MaxRequestsPerSec < 0 {
		errs = append(errs, fmt.Errorf("max_requests_per_sec must be non-negative, got %d", c.MaxRequestsPerSec))
	}
	if c.MaxTxQueueBytes < 1 {
		errs = append(errs, fmt.Errorf("max_tx_queue_bytes must be positive, got %d", c.MaxTxQueueBytes))
	}
	if c.MaxResponseBytes < 1 {
		errs = append(errs, fmt.Errorf("max_response_bytes must be positive, got %d", c.MaxResponseBytes))
	}
	if c.MaxSubscriptions < 1 {
		errs = append(errs, fmt.Errorf("max_subscriptions must be positive, got %d", c.MaxSubscriptions))
	}
	if c.MgmtEnabled {
		if strings.TrimSpace(c.MgmtHost) == "" {
			errs = append(errs, errors.New("mgmt_host must not be empty when mgmt_enabled is true"))
		}
		if c.MgmtPort < 1 || c.MgmtPort > 65535 {
			errs = append(errs, fmt.Errorf("mgmt_port must be between 1 and 65535, got %d", c.MgmtPort))
		}
	}
	switch c.ReplRole {
	case "primary", "replica":
	default:
		errs = append(errs, fmt.Errorf("repl_role must be primary or replica, got %q", c.ReplRole))
	}
	if c.ReplRole == "replica" && c.ReplPrimaryAddr != "" {
		if _, _, err := net.SplitHostPort(c.ReplPrimaryAddr); err != nil {
			errs = append(errs, fmt.Errorf("invalid repl_primary_addr %q: %w", c.ReplPrimaryAddr, err))
		}
	}
	if c.ReplBacklogBytes < 1 {
		errs = append(errs, fmt.Errorf("repl_backlog_bytes must be positive, got %d", c.ReplBacklogBytes))
	}
	if c.ReplBacklogMaxEntries < 1 {
		errs = append(errs, fmt.Errorf("repl_backlog_max_entries must be positive, got %d", c.ReplBacklogMaxEntries))
	}
	if c.ReplReconnectInterval.Duration <= 0 {
		errs = append(errs, fmt.Errorf("repl_reconnect_interval must be positive, got %s", c.ReplReconnectInterval.Duration))
	}
	if c.ReplHeartbeatInterval.Duration <= 0 {
		errs = append(errs, fmt.Errorf("repl_heartbeat_interval must be positive, got %s", c.ReplHeartbeatInterval.Duration))
	}

	return errors.Join(errs...)
}
