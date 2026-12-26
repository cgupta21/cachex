package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"cachex/internal/protocol"
)

type dialOptions struct {
	TLSEnabled bool
	TLSCAFile  string
	Username   string
	Password   string
	Timeout    time.Duration
}

func dialCACHEX(addr string, opts dialOptions) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: opts.Timeout}
	if !opts.TLSEnabled {
		return dialer.Dial("tcp", addr)
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if opts.TLSCAFile != "" {
		pemBytes, err := os.ReadFile(opts.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("read TLS CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("parse TLS CA PEM failed")
		}
		tlsCfg.RootCAs = pool
	}
	return tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
}

func maybeAuth(conn net.Conn, reader *protocol.Reader, writer *protocol.Writer, opts dialOptions) error {
	if opts.Password == "" {
		return nil
	}
	user := opts.Username
	if user == "" {
		user = "admin"
	}
	_ = conn.SetWriteDeadline(time.Now().Add(opts.Timeout))
	if err := writer.WriteCommand("AUTH", []byte(user), []byte(opts.Password)); err != nil {
		return fmt.Errorf("send AUTH: %w", err)
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("flush AUTH: %w", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(opts.Timeout))
	val, err := reader.ReadValue()
	if err != nil {
		return fmt.Errorf("read AUTH response: %w", err)
	}
	if val.Type == protocol.TypeError {
		return fmt.Errorf("authentication failed: %s", val.Str)
	}
	return nil
}

func executeOnce(addr string, args []string, limits protocol.Limits, timeout time.Duration) (protocol.Value, error) {
	return executeOnceWithOptions(addr, args, limits, dialOptions{Timeout: timeout})
}

func executeOnceWithOptions(addr string, args []string, limits protocol.Limits, opts dialOptions) (protocol.Value, error) {
	if len(args) == 0 {
		return protocol.Value{}, errors.New("command must not be empty")
	}

	conn, err := dialCACHEX(addr, opts)
	if err != nil {
		return protocol.Value{}, fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	writer := protocol.NewWriter(conn)
	reader := protocol.NewReader(conn, limits)

	if err := maybeAuth(conn, reader, writer, opts); err != nil {
		return protocol.Value{}, err
	}

	rawArgs := make([][]byte, len(args)-1)
	for i := 1; i < len(args); i++ {
		rawArgs[i-1] = []byte(args[i])
	}

	_ = conn.SetWriteDeadline(time.Now().Add(opts.Timeout))
	if err := writer.WriteCommand(args[0], rawArgs...); err != nil {
		return protocol.Value{}, fmt.Errorf("send command: %w", err)
	}
	if err := writer.Flush(); err != nil {
		return protocol.Value{}, fmt.Errorf("flush command: %w", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(opts.Timeout))
	val, err := reader.ReadValue()
	if err != nil {
		return protocol.Value{}, fmt.Errorf("read response: %w", err)
	}
	return val, nil
}

func runInteractive(addr string, limits protocol.Limits, timeout time.Duration, in io.Reader, out io.Writer, errOut io.Writer) error {
	return runInteractiveWithOptions(addr, limits, dialOptions{Timeout: timeout}, in, out, errOut)
}

func runInteractiveWithOptions(addr string, limits protocol.Limits, opts dialOptions, in io.Reader, out io.Writer, errOut io.Writer) error {
	conn, err := dialCACHEX(addr, opts)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	writer := protocol.NewWriter(conn)
	reader := protocol.NewReader(conn, limits)
	if err := maybeAuth(conn, reader, writer, opts); err != nil {
		return err
	}

	scanner := bufio.NewScanner(in)
	fmt.Fprintf(out, "Connected to CACHEX at %s (type 'quit' or 'exit' to leave)\n", addr)

	for {
		fmt.Fprintf(out, "cachex %s> ", addr)
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("read input: %w", err)
			}
			fmt.Fprintln(out)
			return nil
		}

		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		args, err := splitArgs(line)
		if err != nil {
			fmt.Fprintf(errOut, "(error) %v\n", err)
			continue
		}
		if len(args) == 0 {
			continue
		}

		if len(args) == 1 && (strings.EqualFold(args[0], "quit") || strings.EqualFold(args[0], "exit")) {
			return nil
		}

		rawArgs := make([][]byte, len(args)-1)
		for i := 1; i < len(args); i++ {
			rawArgs[i-1] = []byte(args[i])
		}

		_ = conn.SetWriteDeadline(time.Now().Add(opts.Timeout))
		if err := writer.WriteCommand(args[0], rawArgs...); err != nil {
			return fmt.Errorf("send command: %w", err)
		}
		if err := writer.Flush(); err != nil {
			return fmt.Errorf("flush command: %w", err)
		}

		_ = conn.SetReadDeadline(time.Now().Add(opts.Timeout))
		val, err := reader.ReadValue()
		if err != nil {
			return fmt.Errorf("read response: %w", err)
		}
		fmt.Fprintln(out, formatValue(val))
	}
}

func formatValue(v protocol.Value) string {
	switch v.Type {
	case protocol.TypeSimpleString:
		return v.Str
	case protocol.TypeError:
		return "(error) " + v.Str
	case protocol.TypeInteger:
		return fmt.Sprintf("(integer) %d", v.Int)
	case protocol.TypeBulkString:
		if v.Null {
			return "(nil)"
		}
		return strconv.Quote(string(v.Bulk))
	case protocol.TypeArray:
		if v.Null {
			return "(nil)"
		}
		if len(v.Array) == 0 {
			return "(empty array)"
		}
		var sb strings.Builder
		for i, elem := range v.Array {
			if i > 0 {
				sb.WriteByte('\n')
			}
			fmt.Fprintf(&sb, "%d) %s", i+1, formatValue(elem))
		}
		return sb.String()
	default:
		return fmt.Sprintf("(unknown type %q)", v.Type)
	}
}

// splitArgs tokenizes a CLI input line supporting single quotes, double quotes,
// and backslash escapes (\n, \r, \t, \\, \", \', \xHH).
func splitArgs(line string) ([]string, error) {
	var args []string
	var current strings.Builder
	inArg := false
	quote := byte(0)

	for i := 0; i < len(line); i++ {
		ch := line[i]

		if quote == '\'' {
			if ch == '\'' {
				quote = 0
				continue
			}
			current.WriteByte(ch)
			continue
		}

		if ch == '\\' {
			if i+1 >= len(line) {
				return nil, errors.New("trailing backslash escape")
			}
			inArg = true
			i++
			switch line[i] {
			case 'n':
				current.WriteByte('\n')
			case 'r':
				current.WriteByte('\r')
			case 't':
				current.WriteByte('\t')
			case '\\', '"', '\'', ' ':
				current.WriteByte(line[i])
			case 'x':
				if i+2 >= len(line) {
					return nil, errors.New("incomplete \\xHH escape sequence")
				}
				val, err := strconv.ParseUint(line[i+1:i+3], 16, 8)
				if err != nil {
					return nil, fmt.Errorf("invalid hex escape \\x%s", line[i+1:i+3])
				}
				current.WriteByte(byte(val))
				i += 2
			default:
				current.WriteByte(line[i])
			}
			continue
		}

		if quote == '"' {
			if ch == '"' {
				quote = 0
				continue
			}
			current.WriteByte(ch)
			continue
		}

		switch ch {
		case ' ', '\t', '\r', '\n':
			if inArg {
				args = append(args, current.String())
				current.Reset()
				inArg = false
			}
		case '"', '\'':
			quote = ch
			inArg = true
		default:
			current.WriteByte(ch)
			inArg = true
		}
	}

	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inArg {
		args = append(args, current.String())
	}
	return args, nil
}
