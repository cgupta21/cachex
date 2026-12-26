package server

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

func (s *TCPServer) buildInfo(section string) string {
	want := strings.ToLower(strings.TrimSpace(section))
	all := want == "" || want == "all" || want == "default"

	var sb strings.Builder
	writeSection := func(name string, body func()) {
		if !all && want != strings.ToLower(name) {
			return
		}
		if sb.Len() > 0 {
			sb.WriteString("\r\n")
		}
		fmt.Fprintf(&sb, "# %s\r\n", name)
		body()
	}

	writeSection("Server", func() {
		uptime := int64(time.Since(s.startedAt).Seconds())
		if uptime < 0 {
			uptime = 0
		}
		fmt.Fprintf(&sb, "cachex_version:0.11.0\r\n")
		fmt.Fprintf(&sb, "phase:11\r\n")
		fmt.Fprintf(&sb, "go_version:%s\r\n", runtime.Version())
		fmt.Fprintf(&sb, "os:%s\r\n", runtime.GOOS)
		fmt.Fprintf(&sb, "arch:%s\r\n", runtime.GOARCH)
		fmt.Fprintf(&sb, "uptime_in_seconds:%d\r\n", uptime)
		fmt.Fprintf(&sb, "tcp_addr:%s\r\n", s.Addr())
	})

	writeSection("Clients", func() {
		fmt.Fprintf(&sb, "connected_clients:%d\r\n", s.ActiveConnections())
		fmt.Fprintf(&sb, "max_connections:%d\r\n", s.cfg.MaxConnections)
		fmt.Fprintf(&sb, "pubsub_clients:%d\r\n", s.pubsubClients.Load())
	})

	writeSection("Memory", func() {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		var logical int64
		if s.store != nil {
			logical = s.store.MemoryUsage()
		}
		fmt.Fprintf(&sb, "used_memory_logical:%d\r\n", logical)
		fmt.Fprintf(&sb, "maxmemory:%d\r\n", s.cfg.MaxMemoryBytes)
		fmt.Fprintf(&sb, "eviction_policy:%s\r\n", s.cfg.EvictionPolicy)
		fmt.Fprintf(&sb, "go_heap_alloc_bytes:%d\r\n", ms.HeapAlloc)
		fmt.Fprintf(&sb, "go_sys_bytes:%d\r\n", ms.Sys)
	})

	writeSection("Persistence", func() {
		s.mu.Lock()
		guard := s.writeGuard
		lastSaveFn := s.lastSaveFn
		s.mu.Unlock()

		var lastSave int64
		if lastSaveFn != nil {
			lastSave = lastSaveFn()
		}
		errLatched := false
		if guard != nil && guard() != nil {
			errLatched = true
		}
		fmt.Fprintf(&sb, "aof_enabled:%t\r\n", s.cfg.AOFEnabled)
		fmt.Fprintf(&sb, "snapshot_enabled:%t\r\n", s.cfg.SnapshotEnabled)
		fmt.Fprintf(&sb, "last_save_time:%d\r\n", lastSave)
		fmt.Fprintf(&sb, "persistence_error_latched:%t\r\n", errLatched)
	})

	writeSection("Stats", func() {
		var hits, misses, expired, evicted int64
		if s.store != nil {
			snap := s.store.Metrics().Snapshot()
			hits = snap.CacheHits
			misses = snap.CacheMisses
			expired = snap.ExpiredKeys
			evicted = snap.EvictedKeys
		}
		fmt.Fprintf(&sb, "total_commands_processed:%d\r\n", s.totalCommands.Load())
		fmt.Fprintf(&sb, "keyspace_hits:%d\r\n", hits)
		fmt.Fprintf(&sb, "keyspace_misses:%d\r\n", misses)
		fmt.Fprintf(&sb, "expired_keys:%d\r\n", expired)
		fmt.Fprintf(&sb, "evicted_keys:%d\r\n", evicted)
		fmt.Fprintf(&sb, "rejected_rate_limit:%d\r\n", s.rateLimited.Load())
		fmt.Fprintf(&sb, "auth_failures:%d\r\n", s.auth.Failures())
		fmt.Fprintf(&sb, "pubsub_dropped_messages:%d\r\n", s.pubsubDropped.Load())
	})

	writeSection("CPU", func() {
		fmt.Fprintf(&sb, "num_cpu:%d\r\n", runtime.NumCPU())
		fmt.Fprintf(&sb, "num_goroutine:%d\r\n", runtime.NumGoroutine())
	})

	writeSection("Keyspace", func() {
		if s.store != nil {
			fmt.Fprintf(&sb, "db0:keys=%d,expires_heap=%d\r\n", s.store.Size(), s.store.ExpHeapSize())
		}
	})

	writeSection("Security", func() {
		loopback := ensureLoopbackHost(s.cfg.Host) == nil
		fmt.Fprintf(&sb, "auth_enabled:%t\r\n", s.auth.Enabled())
		fmt.Fprintf(&sb, "tls_enabled:%t\r\n", s.tlsCfg != nil)
		fmt.Fprintf(&sb, "loopback_only:%t\r\n", loopback)
	})

	writeSection("Replication", func() {
		if s.repl == nil {
			fmt.Fprintf(&sb, "role:primary\r\n")
			fmt.Fprintf(&sb, "connected_slaves:0\r\n")
			return
		}
		st := s.repl.Status()
		fmt.Fprintf(&sb, "role:%s\r\n", st.Role)
		fmt.Fprintf(&sb, "run_id:%s\r\n", st.RunID)
		fmt.Fprintf(&sb, "master_repl_offset:%d\r\n", st.MasterReplOffset)
		fmt.Fprintf(&sb, "repl_backlog_first_byte_offset:%d\r\n", st.BacklogFirstOffset)
		fmt.Fprintf(&sb, "repl_backlog_size:%d\r\n", st.BacklogSize)
		fmt.Fprintf(&sb, "repl_backlog_bytes:%d\r\n", st.BacklogBytes)
		fmt.Fprintf(&sb, "repl_backlog_max_bytes:%d\r\n", st.BacklogMaxBytes)
		fmt.Fprintf(&sb, "connected_replicas:%d\r\n", len(st.ConnectedReplicas))
		if st.Role == "replica" {
			fmt.Fprintf(&sb, "primary_addr:%s\r\n", st.PrimaryAddr)
			fmt.Fprintf(&sb, "primary_link_status:%s\r\n", st.LinkStatus)
			fmt.Fprintf(&sb, "sync_state:%s\r\n", st.SyncState)
			fmt.Fprintf(&sb, "sync_progress:%d\r\n", st.SyncProgress)
			fmt.Fprintf(&sb, "repl_offset:%d\r\n", st.ReplOffset)
			fmt.Fprintf(&sb, "primary_offset:%d\r\n", st.PrimaryOffset)
			fmt.Fprintf(&sb, "repl_lag:%d\r\n", st.Lag)
			fmt.Fprintf(&sb, "full_syncs:%d\r\n", st.FullSyncs)
			fmt.Fprintf(&sb, "partial_syncs:%d\r\n", st.PartialSyncs)
			fmt.Fprintf(&sb, "reconnects:%d\r\n", st.Reconnects)
		}
		for i, r := range st.ConnectedReplicas {
			fmt.Fprintf(&sb, "replica%d:id=%s,addr=%s,state=%s,offset=%d,lag=%d\r\n", i, r.ID, r.Addr, r.State, r.Offset, r.Lag)
		}
	})

	return sb.String()
}
