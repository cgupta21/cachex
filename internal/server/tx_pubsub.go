package server

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"cachex/internal/engine"
	"cachex/internal/protocol"
	"cachex/internal/pubsub"
	"cachex/internal/security"
	"cachex/internal/storage"
)

// DefaultMaxTxQueueLen bounds the number of commands queued inside MULTI.
const DefaultMaxTxQueueLen = 128

type queuedCmd struct {
	name string
	args [][]byte
}

type connState struct {
	id            uint64
	conn          net.Conn
	writer        *protocol.Writer
	writeMu       sync.Mutex
	writeTO       time.Duration
	maxRespBytes  int
	limiter       *security.RateLimiter
	clientKey     string
	authenticated bool
	user          *security.User
	inMulti       bool
	txDirty       bool
	txQueue       []queuedCmd
	txBytes       int
	sub           *pubsub.Subscriber
	pubStop       chan struct{}
	pubWG         sync.WaitGroup
	pubStarted    bool
}

func estimateRespBytes(v protocol.Value) int {
	switch v.Type {
	case protocol.TypeSimpleString, protocol.TypeError:
		return 3 + len(v.Str)
	case protocol.TypeInteger:
		return 24
	case protocol.TypeBulkString:
		if v.Null {
			return 5
		}
		return 16 + len(v.Bulk)
	case protocol.TypeArray:
		if v.Null {
			return 5
		}
		total := 16
		for _, elem := range v.Array {
			total += estimateRespBytes(elem)
		}
		return total
	default:
		return 8
	}
}

func (cs *connState) writeValues(vals []protocol.Value, flush bool) error {
	cs.writeMu.Lock()
	defer cs.writeMu.Unlock()
	if err := cs.conn.SetWriteDeadline(time.Now().Add(cs.writeTO)); err != nil {
		return err
	}
	for _, v := range vals {
		if err := cs.writer.WriteValue(v); err != nil {
			return err
		}
	}
	if flush {
		return cs.writer.Flush()
	}
	return nil
}

func (cs *connState) writeValue(v protocol.Value, flush bool) error {
	if cs.maxRespBytes > 0 && estimateRespBytes(v) > cs.maxRespBytes {
		v = protocol.ErrorValue("ERR response exceeds max_response_bytes")
	}
	cs.writeMu.Lock()
	defer cs.writeMu.Unlock()
	if err := cs.conn.SetWriteDeadline(time.Now().Add(cs.writeTO)); err != nil {
		return err
	}
	if err := cs.writer.WriteValue(v); err != nil {
		return err
	}
	if flush {
		return cs.writer.Flush()
	}
	return nil
}

func (s *TCPServer) startPubSubLoop(cs *connState) {
	if cs.pubStarted {
		return
	}
	cs.sub = s.broker.NewSubscriber()
	cs.pubStop = make(chan struct{})
	cs.pubStarted = true
	s.pubsubClients.Add(1)
	cs.pubWG.Add(1)
	go func() {
		defer cs.pubWG.Done()
		defer s.pubsubClients.Add(-1)
		for {
			select {
			case <-cs.pubStop:
				return
			case msg, ok := <-cs.sub.Queue:
				if !ok {
					return
				}
				var frame protocol.Value
				if msg.Kind == "pmessage" {
					frame = protocol.Array([]protocol.Value{
						protocol.BulkString([]byte("pmessage")),
						protocol.BulkString([]byte(msg.Pattern)),
						protocol.BulkString([]byte(msg.Channel)),
						protocol.BulkString(msg.Payload),
					})
				} else {
					frame = protocol.Array([]protocol.Value{
						protocol.BulkString([]byte("message")),
						protocol.BulkString([]byte(msg.Channel)),
						protocol.BulkString(msg.Payload),
					})
				}
				if err := cs.writeValue(frame, true); err != nil {
					_ = cs.conn.Close()
					return
				}
			}
		}
	}()
}

func (s *TCPServer) cleanupConnState(cs *connState) {
	if s.store != nil {
		s.store.UnwatchConn(cs.id)
	}
	if cs.pubStarted {
		if cs.sub != nil {
			s.pubsubDropped.Add(cs.sub.Dropped.Load())
		}
		s.broker.RemoveSubscriber(cs.sub)
		close(cs.pubStop)
		cs.pubWG.Wait()
	}
}

func (s *TCPServer) handleSecurityAndInfo(cs *connState, upper string, args [][]byte, flush bool) (bool, error) {
	switch upper {
	case "AUTH":
		var username, password string
		switch len(args) {
		case 1:
			username = "admin"
			password = string(args[0])
		case 2:
			username = string(args[0])
			password = string(args[1])
		default:
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'auth' command"), flush)
		}
		u, err := s.auth.Authenticate(cs.clientKey, username, password)
		if err != nil {
			return true, cs.writeValue(protocol.ErrorValue(err.Error()), flush)
		}
		cs.authenticated = true
		cs.user = u
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "ACL":
		if s.auth.Enabled() && !cs.authenticated {
			return true, cs.writeValue(protocol.ErrorValue("NOAUTH Authentication required."), flush)
		}
		if len(args) != 1 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'acl' command"), flush)
		}
		sub := strings.ToUpper(string(args[0]))
		switch sub {
		case "WHOAMI":
			return true, cs.writeValue(protocol.BulkString([]byte(cs.user.Username)), flush)
		case "LIST":
			if cs.user.Role != security.RoleAdmin {
				return true, cs.writeValue(protocol.ErrorValue(security.ErrNoPermission.Error()+": acl list"), flush)
			}
			entries := s.auth.ACLList()
			vals := make([]protocol.Value, len(entries))
			for i, e := range entries {
				vals[i] = protocol.BulkString([]byte(e))
			}
			return true, cs.writeValue(protocol.Array(vals), flush)
		default:
			return true, cs.writeValue(protocol.ErrorValue("ERR unknown ACL subcommand '"+sub+"'"), flush)
		}

	case "INFO":
		if s.auth.Enabled() && !cs.authenticated {
			return true, cs.writeValue(protocol.ErrorValue("NOAUTH Authentication required."), flush)
		}
		if err := security.CheckPermission(cs.user.Role, "INFO"); err != nil {
			return true, cs.writeValue(protocol.ErrorValue(err.Error()), flush)
		}
		if len(args) > 1 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'info' command"), flush)
		}
		sec := ""
		if len(args) == 1 {
			sec = string(args[0])
		}
		return true, cs.writeValue(protocol.BulkString([]byte(s.buildInfo(sec))), flush)

	default:
		return false, nil
	}
}

func (s *TCPServer) inPubSubMode(cs *connState) bool {
	return cs.sub != nil && s.broker.SubscriptionCount(cs.sub) > 0
}

func (s *TCPServer) handleSpecialCommand(cs *connState, name string, args [][]byte, flush bool) (handled bool, err error) {
	upper := strings.ToUpper(strings.TrimSpace(name))

	// Enforce Redis Pub/Sub command restriction when actively subscribed.
	if s.inPubSubMode(cs) {
		switch upper {
		case "SUBSCRIBE", "UNSUBSCRIBE", "PSUBSCRIBE", "PUNSUBSCRIBE", "PING", "QUIT":
		default:
			return true, cs.writeValue(protocol.ErrorValue("ERR Can't execute '"+strings.ToLower(upper)+"': only (P)SUBSCRIBE / (P)UNSUBSCRIBE / PING / QUIT are allowed in this context"), flush)
		}
	}

	switch upper {
	case "SUBSCRIBE":
		if len(args) < 1 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'subscribe' command"), flush)
		}
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR SUBSCRIBE inside MULTI is not allowed"), flush)
		}
		if cs.sub != nil && s.broker.SubscriptionCount(cs.sub)+len(args) > s.maxSubs {
			return true, cs.writeValue(protocol.ErrorValue("ERR max subscriptions limit reached"), flush)
		}
		s.startPubSubLoop(cs)
		chans := argsToStrings(args)
		counts := s.broker.Subscribe(cs.sub, chans...)
		vals := make([]protocol.Value, len(chans))
		for i, ch := range chans {
			vals[i] = protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("subscribe")),
				protocol.BulkString([]byte(ch)),
				protocol.Integer(int64(counts[i])),
			})
		}
		return true, cs.writeValues(vals, true)

	case "UNSUBSCRIBE":
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR UNSUBSCRIBE inside MULTI is not allowed"), flush)
		}
		if cs.sub == nil {
			return true, cs.writeValue(protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("unsubscribe")),
				protocol.NullBulkString(),
				protocol.Integer(0),
			}), true)
		}
		chans, counts := s.broker.Unsubscribe(cs.sub, argsToStrings(args)...)
		vals := make([]protocol.Value, len(chans))
		for i, ch := range chans {
			var chVal protocol.Value
			if ch == "" && len(args) == 0 {
				chVal = protocol.NullBulkString()
			} else {
				chVal = protocol.BulkString([]byte(ch))
			}
			vals[i] = protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("unsubscribe")),
				chVal,
				protocol.Integer(int64(counts[i])),
			})
		}
		return true, cs.writeValues(vals, true)

	case "PSUBSCRIBE":
		if len(args) < 1 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'psubscribe' command"), flush)
		}
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR PSUBSCRIBE inside MULTI is not allowed"), flush)
		}
		if cs.sub != nil && s.broker.SubscriptionCount(cs.sub)+len(args) > s.maxSubs {
			return true, cs.writeValue(protocol.ErrorValue("ERR max subscriptions limit reached"), flush)
		}
		s.startPubSubLoop(cs)
		pats := argsToStrings(args)
		counts := s.broker.PSubscribe(cs.sub, pats...)
		vals := make([]protocol.Value, len(pats))
		for i, pat := range pats {
			vals[i] = protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("psubscribe")),
				protocol.BulkString([]byte(pat)),
				protocol.Integer(int64(counts[i])),
			})
		}
		return true, cs.writeValues(vals, true)

	case "PUNSUBSCRIBE":
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR PUNSUBSCRIBE inside MULTI is not allowed"), flush)
		}
		if cs.sub == nil {
			return true, cs.writeValue(protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("punsubscribe")),
				protocol.NullBulkString(),
				protocol.Integer(0),
			}), true)
		}
		pats, counts := s.broker.PUnsubscribe(cs.sub, argsToStrings(args)...)
		vals := make([]protocol.Value, len(pats))
		for i, pat := range pats {
			var patVal protocol.Value
			if pat == "" && len(args) == 0 {
				patVal = protocol.NullBulkString()
			} else {
				patVal = protocol.BulkString([]byte(pat))
			}
			vals[i] = protocol.Array([]protocol.Value{
				protocol.BulkString([]byte("punsubscribe")),
				patVal,
				protocol.Integer(int64(counts[i])),
			})
		}
		return true, cs.writeValues(vals, true)

	case "PUBLISH":
		if cs.inMulti {
			return false, nil
		}
		if len(args) != 2 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'publish' command"), flush)
		}
		n := s.broker.Publish(string(args[0]), args[1])
		return true, cs.writeValue(protocol.Integer(n), flush)

	case "PUBSUB":
		if cs.inMulti {
			return false, nil
		}
		return true, cs.writeValue(s.handlePubSubAdmin(args), flush)

	case "WATCH":
		if len(args) < 1 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'watch' command"), flush)
		}
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR WATCH inside MULTI is not allowed"), flush)
		}
		if s.store != nil {
			s.txMu.RLock()
			s.store.WatchKeys(cs.id, argsToStrings(args)...)
			s.txMu.RUnlock()
		}
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "UNWATCH":
		if len(args) != 0 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'unwatch' command"), flush)
		}
		if cs.inMulti {
			// Inside MULTI, UNWATCH is queued as a normal command in Redis.
			return false, nil
		}
		if s.store != nil {
			s.store.UnwatchConn(cs.id)
		}
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "MULTI":
		if len(args) != 0 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'multi' command"), flush)
		}
		if cs.inMulti {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR MULTI calls can not be nested"), flush)
		}
		cs.inMulti = true
		cs.txDirty = false
		cs.txQueue = cs.txQueue[:0]
		cs.txBytes = 0
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "DISCARD":
		if len(args) != 0 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'discard' command"), flush)
		}
		if !cs.inMulti {
			return true, cs.writeValue(protocol.ErrorValue("ERR DISCARD without MULTI"), flush)
		}
		cs.inMulti = false
		cs.txDirty = false
		cs.txQueue = nil
		cs.txBytes = 0
		if s.store != nil {
			s.store.UnwatchConn(cs.id)
		}
		return true, cs.writeValue(protocol.SimpleString("OK"), flush)

	case "EXEC":
		if len(args) != 0 {
			return true, cs.writeValue(protocol.ErrorValue("ERR wrong number of arguments for 'exec' command"), flush)
		}
		if !cs.inMulti {
			return true, cs.writeValue(protocol.ErrorValue("ERR EXEC without MULTI"), flush)
		}
		queue := cs.txQueue
		dirty := cs.txDirty
		cs.inMulti = false
		cs.txDirty = false
		cs.txQueue = nil
		cs.txBytes = 0

		if dirty {
			if s.store != nil {
				s.store.UnwatchConn(cs.id)
			}
			return true, cs.writeValue(protocol.ErrorValue("EXECABORT Transaction discarded because of previous errors."), flush)
		}

		// Execute atomically under exclusive txMu so no other client can
		// interleave reads or writes during EXEC.
		s.txMu.Lock()
		if s.store != nil && s.store.CheckAndClearWatch(cs.id) {
			s.txMu.Unlock()
			return true, cs.writeValue(protocol.NullArray(), flush)
		}

		s.mu.Lock()
		guard := s.writeGuard
		s.mu.Unlock()

		// Check latched persistence failure before mutating memory.
		hasMutation := false
		for _, q := range queue {
			if !isReadOnlyCommand(q.name) {
				hasMutation = true
				break
			}
		}
		if hasMutation && guard != nil {
			if derr := guard(); derr != nil {
				s.txMu.Unlock()
				return true, cs.writeValue(protocol.ErrorValue("ERR persistence error: "+sanitizeHeader(derr.Error())), flush)
			}
		}

		if s.store != nil {
			s.store.BeginTxBatch()
		}
		results := make([]protocol.Value, len(queue))
		for i, q := range queue {
			qup := strings.ToUpper(strings.TrimSpace(q.name))
			if qup == "UNWATCH" {
				results[i] = protocol.SimpleString("OK")
				continue
			}
			if qup == "PUBLISH" && len(q.args) == 2 {
				results[i] = protocol.Integer(s.broker.Publish(string(q.args[0]), q.args[1]))
				continue
			}
			if qup == "PUBSUB" {
				results[i] = s.handlePubSubAdmin(q.args)
				continue
			}
			res, execErr := s.executor.Execute(q.name, q.args)
			if execErr != nil {
				results[i] = ErrorToValue(execErr)
			} else {
				results[i] = ResultToValue(res)
			}
		}
		if s.store != nil {
			s.store.CommitTxBatch()
		}
		s.txMu.Unlock()

		if hasMutation && guard != nil {
			if derr := guard(); derr != nil {
				return true, cs.writeValue(protocol.ErrorValue("ERR persistence error: "+sanitizeHeader(derr.Error())), flush)
			}
		}
		return true, cs.writeValue(protocol.Array(results), flush)
	}

	// Queue normal commands when inside MULTI with queue-time validation.
	if cs.inMulti {
		if len(cs.txQueue) >= s.maxTxQueue {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR transaction queue limit exceeded"), flush)
		}
		cmdBytes := len(upper)
		for _, a := range args {
			cmdBytes += len(a)
		}
		if cs.txBytes+cmdBytes > s.maxTxBytes {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue("ERR transaction queue byte limit exceeded"), flush)
		}
		if err := security.CheckPermission(cs.user.Role, upper); err != nil {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue(err.Error()), flush)
		}
		if err := s.validateQueueCommand(upper, args); err != nil {
			cs.txDirty = true
			return true, cs.writeValue(protocol.ErrorValue(err.Error()), flush)
		}
		copiedArgs := make([][]byte, len(args))
		for i, a := range args {
			c := make([]byte, len(a))
			copy(c, a)
			copiedArgs[i] = c
		}
		cs.txBytes += cmdBytes
		cs.txQueue = append(cs.txQueue, queuedCmd{name: upper, args: copiedArgs})
		return true, cs.writeValue(protocol.SimpleString("QUEUED"), flush)
	}

	return false, nil
}

func (s *TCPServer) validateQueueCommand(upper string, args [][]byte) error {
	switch upper {
	case "UNWATCH":
		if len(args) != 0 {
			return fmt.Errorf("ERR wrong number of arguments for 'UNWATCH' command")
		}
		return nil
	case "PUBLISH":
		if len(args) != 2 {
			return fmt.Errorf("ERR wrong number of arguments for 'PUBLISH' command")
		}
		return nil
	case "PUBSUB":
		if len(args) < 1 {
			return fmt.Errorf("ERR wrong number of arguments for 'PUBSUB' command")
		}
		return nil
	}

	eng, ok := s.executor.(*engine.Engine)
	if !ok {
		return nil
	}
	cmd, exists := eng.Registry().Lookup(upper)
	if !exists {
		return fmt.Errorf("ERR unknown command '%s'", upper)
	}
	if len(args) < cmd.MinArgs || (cmd.MaxArgs >= 0 && len(args) > cmd.MaxArgs) {
		return fmt.Errorf("ERR wrong number of arguments for '%s' command", upper)
	}
	return nil
}

func (s *TCPServer) handlePubSubAdmin(args [][]byte) protocol.Value {
	if len(args) < 1 {
		return protocol.ErrorValue("ERR wrong number of arguments for 'pubsub' command")
	}
	sub := strings.ToUpper(string(args[0]))
	switch sub {
	case "CHANNELS":
		if len(args) > 2 {
			return protocol.ErrorValue("ERR wrong number of arguments for 'pubsub|channels' command")
		}
		pattern := ""
		if len(args) == 2 {
			pattern = string(args[1])
		}
		chans := s.broker.Channels(pattern)
		vals := make([]protocol.Value, len(chans))
		for i, ch := range chans {
			vals[i] = protocol.BulkString([]byte(ch))
		}
		return protocol.Array(vals)

	case "NUMSUB":
		chans := argsToStrings(args[1:])
		counts := s.broker.NumSub(chans...)
		vals := make([]protocol.Value, 0, len(counts)*2)
		for _, cc := range counts {
			vals = append(vals, protocol.BulkString([]byte(cc.Channel)), protocol.Integer(cc.Count))
		}
		return protocol.Array(vals)

	case "NUMPAT":
		if len(args) != 1 {
			return protocol.ErrorValue("ERR wrong number of arguments for 'pubsub|numpat' command")
		}
		return protocol.Integer(s.broker.NumPat())

	default:
		return protocol.ErrorValue("ERR unknown subcommand '" + sub + "'")
	}
}

func argsToStrings(args [][]byte) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = string(a)
	}
	return out
}

func (s *TCPServer) extractMemoryStore() *storage.MemoryStore {
	if eng, ok := s.executor.(*engine.Engine); ok {
		if ms, ok := eng.Store().(*storage.MemoryStore); ok {
			return ms
		}
	}
	return nil
}
