package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Host != "127.0.0.1" {
		t.Fatalf("expected default host 127.0.0.1, got %q", cfg.Host)
	}
	if cfg.Port != 6380 {
		t.Fatalf("expected default port 6380, got %d", cfg.Port)
	}
	if cfg.LogLevel != "info" {
		t.Fatalf("expected default log_level info, got %q", cfg.LogLevel)
	}
	if cfg.LogFormat != "text" {
		t.Fatalf("expected default log_format text, got %q", cfg.LogFormat)
	}
	if cfg.ShutdownTimeout.Duration != 5*time.Second {
		t.Fatalf("expected default shutdown_timeout 5s, got %s", cfg.ShutdownTimeout.Duration)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected default config to be valid, got %v", err)
	}
}

func TestAddress(t *testing.T) {
	tests := []struct {
		name string
		host string
		port int
		want string
	}{
		{name: "ipv4", host: "127.0.0.1", port: 6380, want: "127.0.0.1:6380"},
		{name: "localhost", host: "localhost", port: 7000, want: "localhost:7000"},
		{name: "ipv6", host: "::1", port: 6380, want: "[::1]:6380"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Host: tc.host, Port: tc.port}
			if got := cfg.Address(); got != tc.want {
				t.Fatalf("expected address %q, got %q", tc.want, got)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{
			name:   "valid defaults",
			mutate: func(c *Config) {},
		},
		{
			name:    "empty host",
			mutate:  func(c *Config) { c.Host = "   " },
			wantErr: true,
		},
		{
			name:    "port zero",
			mutate:  func(c *Config) { c.Port = 0 },
			wantErr: true,
		},
		{
			name:    "port negative",
			mutate:  func(c *Config) { c.Port = -1 },
			wantErr: true,
		},
		{
			name:    "port too high",
			mutate:  func(c *Config) { c.Port = 65536 },
			wantErr: true,
		},
		{
			name:    "invalid log level",
			mutate:  func(c *Config) { c.LogLevel = "trace" },
			wantErr: true,
		},
		{
			name:    "invalid log format",
			mutate:  func(c *Config) { c.LogFormat = "yaml" },
			wantErr: true,
		},
		{
			name:    "zero shutdown timeout",
			mutate:  func(c *Config) { c.ShutdownTimeout = Duration{Duration: 0} },
			wantErr: true,
		},
		{
			name:    "negative shutdown timeout",
			mutate:  func(c *Config) { c.ShutdownTimeout = Duration{Duration: -time.Second} },
			wantErr: true,
		},
		{
			name:    "excessive shutdown timeout",
			mutate:  func(c *Config) { c.ShutdownTimeout = Duration{Duration: MaxShutdownTimeout + time.Second} },
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected validation error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}

func TestLoadFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cachex.json")

	content := `{
		"host": "localhost",
		"port": 6390,
		"log_level": "DEBUG",
		"log_format": "JSON",
		"shutdown_timeout": "10s"
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}

	cfg, err := loadWithEnv(path, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("load config file: %v", err)
	}

	if cfg.Host != "localhost" || cfg.Port != 6390 {
		t.Fatalf("unexpected address: %s", cfg.Address())
	}
	if cfg.LogLevel != "debug" || cfg.LogFormat != "json" {
		t.Fatalf("expected normalized lowercase logging fields, got level=%q format=%q", cfg.LogLevel, cfg.LogFormat)
	}
	if cfg.ShutdownTimeout.Duration != 10*time.Second {
		t.Fatalf("expected shutdown timeout 10s, got %s", cfg.ShutdownTimeout.Duration)
	}
}

func TestLoadFromFileErrors(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		_, err := loadWithEnv(filepath.Join(dir, "missing.json"), func(string) (string, bool) { return "", false })
		if err == nil {
			t.Fatal("expected error for missing file")
		}
	})

	t.Run("unknown field", func(t *testing.T) {
		path := filepath.Join(dir, "unknown.json")
		if err := os.WriteFile(path, []byte(`{"unknown_field": true}`), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := loadWithEnv(path, func(string) (string, bool) { return "", false })
		if err == nil {
			t.Fatal("expected error for unknown field")
		}
	})

	t.Run("invalid duration", func(t *testing.T) {
		path := filepath.Join(dir, "bad_duration.json")
		if err := os.WriteFile(path, []byte(`{"shutdown_timeout": "not-a-duration"}`), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := loadWithEnv(path, func(string) (string, bool) { return "", false })
		if err == nil {
			t.Fatal("expected error for invalid duration")
		}
	})

	t.Run("non-string duration", func(t *testing.T) {
		path := filepath.Join(dir, "int_duration.json")
		if err := os.WriteFile(path, []byte(`{"shutdown_timeout": 5000}`), 0o600); err != nil {
			t.Fatalf("write file: %v", err)
		}
		_, err := loadWithEnv(path, func(string) (string, bool) { return "", false })
		if err == nil {
			t.Fatal("expected error for non-string duration")
		}
	})
}

func TestLoadEnvOverrides(t *testing.T) {
	env := map[string]string{
		envHost:            "0.0.0.0",
		envPort:            "7380",
		envLogLevel:        "warn",
		envLogFormat:       "json",
		envShutdownTimeout: "12s",
	}

	lookup := func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}

	cfg, err := loadWithEnv("", lookup)
	if err != nil {
		t.Fatalf("loadWithEnv: %v", err)
	}

	if cfg.Host != "0.0.0.0" || cfg.Port != 7380 {
		t.Fatalf("unexpected address: %s", cfg.Address())
	}
	if cfg.LogLevel != "warn" || cfg.LogFormat != "json" {
		t.Fatalf("unexpected logging settings: level=%q format=%q", cfg.LogLevel, cfg.LogFormat)
	}
	if cfg.ShutdownTimeout.Duration != 12*time.Second {
		t.Fatalf("expected 12s shutdown timeout, got %s", cfg.ShutdownTimeout.Duration)
	}
}

func TestLoadInvalidEnvValues(t *testing.T) {
	t.Run("invalid port", func(t *testing.T) {
		_, err := loadWithEnv("", func(k string) (string, bool) {
			if k == envPort {
				return "abc", true
			}
			return "", false
		})
		if err == nil {
			t.Fatal("expected error for non-numeric port")
		}
	})

	t.Run("invalid timeout", func(t *testing.T) {
		_, err := loadWithEnv("", func(k string) (string, bool) {
			if k == envShutdownTimeout {
				return "bad", true
			}
			return "", false
		})
		if err == nil {
			t.Fatal("expected error for invalid shutdown timeout")
		}
	})
}

func TestNewLogger(t *testing.T) {
	t.Run("text format", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := DefaultConfig()
		cfg.LogLevel = "debug"
		cfg.LogFormat = "text"

		logger, err := NewLogger(cfg, &buf)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}

		logger.Debug("hello text", "port", cfg.Port)
		out := buf.String()
		if !strings.Contains(out, "hello text") || !strings.Contains(out, "port=6380") {
			t.Fatalf("unexpected text log output: %q", out)
		}
	})

	t.Run("json format", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := DefaultConfig()
		cfg.LogLevel = "info"
		cfg.LogFormat = "json"

		logger, err := NewLogger(cfg, &buf)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}

		logger.Info("hello json", "host", cfg.Host)

		var payload map[string]any
		if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
			t.Fatalf("expected valid json log line, got %q: %v", buf.String(), err)
		}
		if payload["msg"] != "hello json" {
			t.Fatalf("unexpected msg field: %v", payload["msg"])
		}
		if payload["host"] != "127.0.0.1" {
			t.Fatalf("unexpected host field: %v", payload["host"])
		}
	})

	t.Run("unsupported format", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.LogFormat = "xml"
		if _, err := NewLogger(cfg, &bytes.Buffer{}); err == nil {
			t.Fatal("expected error for unsupported log format")
		}
	})
}
