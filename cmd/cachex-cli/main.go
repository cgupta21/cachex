package main

import (
	"flag"
	"fmt"
	"os"

	"cachex/internal/config"
	"cachex/internal/protocol"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "cachex-cli: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("cachex-cli", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to optional JSON configuration file")
	host := fs.String("host", "", "override target server host")
	port := fs.Int("port", 0, "override target server port")
	useTLS := fs.Bool("tls", false, "enable TLS connection with certificate verification")
	tlsCA := fs.String("tls-ca", "", "path to CA certificate PEM file for TLS verification")
	user := fs.String("user", "admin", "username for AUTH")
	pass := fs.String("password", "", "password for AUTH (prefer CACHEX_CLI_PASSWORD env var)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	if *host != "" {
		cfg.Host = *host
	}
	if *port != 0 {
		cfg.Port = *port
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid target configuration: %w", err)
	}

	password := *pass
	if password == "" {
		password = os.Getenv("CACHEX_CLI_PASSWORD")
	}

	opts := dialOptions{
		TLSEnabled: *useTLS || cfg.TLSEnabled,
		TLSCAFile:  *tlsCA,
		Username:   *user,
		Password:   password,
		Timeout:    cfg.ReadTimeout.Duration,
	}
	limits := protocol.Limits{
		MaxRequestBytes:  cfg.MaxRequestBytes,
		MaxBulkBytes:     cfg.MaxBulkBytes,
		MaxArrayElements: cfg.MaxArrayElements,
		MaxNestingDepth:  cfg.MaxNestingDepth,
	}

	cmdArgs := fs.Args()
	if len(cmdArgs) > 0 {
		val, err := executeOnceWithOptions(cfg.Address(), cmdArgs, limits, opts)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, formatValue(val))
		return nil
	}

	return runInteractiveWithOptions(cfg.Address(), limits, opts, os.Stdin, os.Stdout, os.Stderr)
}
