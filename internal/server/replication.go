package server

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"cachex/internal/protocol"
	"cachex/internal/replication"
)

func (s *TCPServer) handleReplicationCommand(cs *connState, upper string, args [][]byte, flush bool) (bool, error) {
	switch upper {
	case "REPLSYNC":
		if s.repl == nil {
			err := cs.writeValue(protocol.ErrorValue("ERR replication not enabled"), flush)
			return true, err
		}
		if len(args) != 2 {
			err := cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'REPLSYNC' command"), flush)
			return true, err
		}
		runID := string(args[0])
		off, perr := strconv.ParseUint(string(args[1]), 10, 64)
		if perr != nil {
			err := cs.writeValue(protocol.ErrorValue("ERR invalid replication offset"), flush)
			return true, err
		}
		// Hijack this connection for the binary replication stream.
		_ = s.repl.HandleREPLSYNC(cs.conn, runID, off)
		return true, fmt.Errorf("replication stream closed")

	case "REPLICAOF":
		if s.repl == nil {
			err := cs.writeValue(protocol.ErrorValue("ERR replication not enabled"), flush)
			return true, err
		}
		if len(args) != 2 {
			err := cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'REPLICAOF' command"), flush)
			return true, err
		}
		host := strings.TrimSpace(string(args[0]))
		port := strings.TrimSpace(string(args[1]))
		if strings.EqualFold(host, "NO") && strings.EqualFold(port, "ONE") {
			if err := s.repl.ReplicaOf(""); err != nil {
				return true, cs.writeValue(protocol.ErrorValue("ERR "+sanitizeHeader(err.Error())), flush)
			}
			return true, cs.writeValue(protocol.SimpleString("OK"), flush)
		}
		addr := net.JoinHostPort(host, port)
		if err := s.repl.ReplicaOf(addr); err != nil {
			return true, cs.writeValue(protocol.ErrorValue("ERR "+sanitizeHeader(err.Error())), flush)
		}
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "ROLE":
		if s.repl == nil {
			resp := protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("primary")),
				protocol.Integer(0),
				protocol.Array(nil),
			})
			return true, cs.writeValue(resp, flush)
		}
		st := s.repl.Status()
		if st.Role == string(replication.RoleReplica) {
			host, portStr, _ := net.SplitHostPort(st.PrimaryAddr)
			port, _ := strconv.ParseInt(portStr, 10, 64)
			resp := protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("replica")),
				protocol.BulkString([]byte(host)),
				protocol.Integer(port),
				protocol.BulkString([]byte(st.LinkStatus)),
				protocol.Integer(int64(st.ReplOffset)),
			})
			return true, cs.writeValue(resp, flush)
		}
		reps := make([]protocol.Value, 0, len(st.ConnectedReplicas))
		for _, r := range st.ConnectedReplicas {
			host, portStr, _ := net.SplitHostPort(r.Addr)
			reps = append(reps, protocol.Array([]protocol.Value{
				protocol.BulkString([]byte(host)),
				protocol.BulkString([]byte(portStr)),
				protocol.BulkString([]byte(strconv.FormatUint(r.Offset, 10))),
			}))
		}
		resp := protocol.Array([]protocol.Value{
			protocol.BulkString([]byte("primary")),
			protocol.Integer(int64(st.MasterReplOffset)),
			protocol.Array(reps),
		})
		return true, cs.writeValue(resp, flush)

	default:
		return false, nil
	}
}
