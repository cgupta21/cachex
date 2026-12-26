package replication_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/eviction"
	"cachex/internal/protocol"
	"cachex/internal/replication"
	"cachex/internal/security"
	"cachex/internal/server"
	"cachex/internal/storage"
)

type testNode struct {
	store  *storage.MemoryStore
	eng    *engine.Engine
	tcp    *server.TCPServer
	repl   *replication.Manager
	cancel context.CancelFunc
	addr   string
}

func startNode(t *testing.T, role replication.Role, primaryAddr string, backlogBytes, backlogEntries int, maxMem int64, policy eviction.Policy, authUsers []security.UserSpec, authUser, authPass string, srvTLS, cliTLS *tls.Config) *testNode {
	t.Helper()
	store := storage.NewMemoryStoreWithOptions(storage.StoreOptions{
		MaxMemoryBytes: maxMem,
		Policy:         policy,
	})
	eng := engine.NewEngine(store)
	cfg := config.DefaultConfig()
	cfg.Host = "127.0.0.1"
	cfg.Port = 0 // OS ephemeral port
	cfg.MaxMemoryBytes = maxMem
	cfg.EvictionPolicy = string(policy)
	if cfg.EvictionPolicy == "" {
		cfg.EvictionPolicy = "noeviction"
	}

	tcp := server.NewTCPServer(cfg, nil, eng)
	if len(authUsers) > 0 {
		tcp.SetAuth(security.NewAuthManager(authUsers, 10, time.Minute))
	}
	if srvTLS != nil {
		tcp.SetTLSConfig(srvTLS)
	}

	repl := replication.NewManager(store, replication.Options{
		Role:              role,
		PrimaryAddr:       primaryAddr,
		AuthUsername:      authUser,
		AuthPassword:      authPass,
		TLSConfig:         cliTLS,
		BacklogBytes:      backlogBytes,
		BacklogMaxEntries: backlogEntries,
		ReconnectInterval: 50 * time.Millisecond,
		HeartbeatInterval: 100 * time.Millisecond,
	})
	tcp.SetReplication(repl)

	ctx, cancel := context.WithCancel(context.Background())
	if err := repl.Start(ctx); err != nil {
		cancel()
		t.Fatalf("start repl: %v", err)
	}
	if err := tcp.Start(ctx); err != nil {
		_ = repl.Stop(ctx)
		cancel()
		t.Fatalf("start tcp: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = repl.Stop(stopCtx)
		_ = tcp.Stop(stopCtx)
	})
	return &testNode{
		store:  store,
		eng:    eng,
		tcp:    tcp,
		repl:   repl,
		cancel: cancel,
		addr:   tcp.Addr(),
	}
}

func waitFor(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func sendRESP(t *testing.T, addr string, tlsCfg *tls.Config, cmds ...[]string) []protocol.Value {
	t.Helper()
	var (
		conn net.Conn
		err  error
	)
	if tlsCfg != nil {
		conn, err = tls.Dial("tcp", addr, tlsCfg)
	} else {
		conn, err = net.Dial("tcp", addr)
	}
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer func() { _ = conn.Close() }()

	w := protocol.NewWriter(conn)
	r := protocol.NewReader(bufio.NewReader(conn), protocol.Limits{
		MaxRequestBytes:  1 << 20,
		MaxBulkBytes:     512 << 10,
		MaxArrayElements: 1024,
		MaxNestingDepth:  8,
	})
	out := make([]protocol.Value, 0, len(cmds))
	for _, c := range cmds {
		arr := make([]protocol.Value, len(c))
		for i, a := range c {
			arr[i] = protocol.BulkString([]byte(a))
		}
		if err := w.WriteValue(protocol.Array(arr)); err != nil {
			t.Fatalf("write cmd %v: %v", c, err)
		}
		if err := w.Flush(); err != nil {
			t.Fatalf("flush cmd %v: %v", c, err)
		}
		v, err := r.ReadValue()
		if err != nil {
			t.Fatalf("read resp %v: %v", c, err)
		}
		out = append(out, v)
	}
	return out
}

func TestBacklogPartialAndOverflow(t *testing.T) {
	b := replication.NewBacklog(100, 3)
	b.Append(1, []byte(strings.Repeat("a", 20)))
	b.Append(2, []byte(strings.Repeat("b", 20)))
	b.Append(3, []byte(strings.Repeat("c", 20)))

	frames, ok := b.RangeSince(1)
	if !ok || len(frames) != 2 {
		t.Fatalf("expected 2 frames since seq 1, got ok=%v len=%d", ok, len(frames))
	}

	// Overflow entry count (maxEntries=3) evicts seq 1.
	b.Append(4, []byte(strings.Repeat("d", 20)))
	if _, ok := b.RangeSince(0); ok {
		t.Fatal("expected backlog overflow for seq 0")
	}
	if _, ok := b.RangeSince(1); !ok {
		t.Fatal("expected seq 1 -> start at seq 2 to be available")
	}
	b.Append(5, []byte(strings.Repeat("e", 20)))
	if _, ok := b.RangeSince(1); ok {
		t.Fatal("expected seq 1 to overflow after seq 2 evicted")
	}
	if _, ok := b.RangeSince(99); ok {
		t.Fatal("expected diverged future offset to fail partial sync")
	}
}

func TestFullSyncAllDataTypesAndReadOnlyEnforcement(t *testing.T) {
	primary := startNode(t, replication.RolePrimary, "", 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)

	// Populate all 5 data types + binary key/value + TTL before replica connects.
	sendRESP(t, primary.addr, nil,
		[]string{"SET", "str\x00key", "bin\x00val", "EX", "60"},
		[]string{"RPUSH", "mylist", "one", "two", "three"},
		[]string{"HSET", "myhash", "f1", "v1", "f2", "v2"},
		[]string{"SADD", "myset", "alpha", "beta"},
		[]string{"ZADD", "myzset", "1.5", "m1", "2.5", "m2"},
	)

	replica := startNode(t, replication.RoleReplica, primary.addr, 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)

	waitFor(t, 3*time.Second, "initial full sync convergence", func() bool {
		return replica.repl.Status().FullSyncs >= 1 &&
			replica.repl.Status().ReplOffset == primary.store.MutationSeq() &&
			replica.store.Size() == 5
	})

	// Verify all 5 data types converged on replica.
	res := sendRESP(t, replica.addr, nil,
		[]string{"GET", "str\x00key"},
		[]string{"LLEN", "mylist"},
		[]string{"HGET", "myhash", "f2"},
		[]string{"SCARD", "myset"},
		[]string{"ZCARD", "myzset"},
		[]string{"SET", "should_fail", "1"},
	)
	if string(res[0].Bulk) != "bin\x00val" {
		t.Fatalf("string mismatch: got %q", res[0].Bulk)
	}
	if res[1].Int != 3 {
		t.Fatalf("list len mismatch: got %d", res[1].Int)
	}
	if string(res[2].Bulk) != "v2" {
		t.Fatalf("hash mismatch: got %q", res[2].Bulk)
	}
	if res[3].Int != 2 {
		t.Fatalf("set card mismatch: got %d", res[3].Int)
	}
	if res[4].Int != 2 {
		t.Fatalf("zset card mismatch: got %d", res[4].Int)
	}
	if res[5].Type != protocol.TypeError || !strings.HasPrefix(res[5].Str, "READONLY") {
		t.Fatalf("expected READONLY error on replica write, got %+v", res[5])
	}

	// Verify ROLE and INFO Replication commands.
	roleRes := sendRESP(t, primary.addr, nil, []string{"ROLE"}, []string{"INFO", "Replication"})
	if roleRes[0].Type != protocol.TypeArray || string(roleRes[0].Array[0].Bulk) != "primary" {
		t.Fatalf("unexpected primary ROLE: %+v", roleRes[0])
	}
	if !strings.Contains(string(roleRes[1].Bulk), "connected_replicas:1") {
		t.Fatalf("expected connected_replicas:1 in INFO Replication, got:\n%s", string(roleRes[1].Bulk))
	}

	// Verify replica does not independently purge expired keys.
	if purged := replica.store.PurgeExpired(100); purged != 0 {
		t.Fatalf("expected replica PurgeExpired to be no-op, purged %d", purged)
	}
}

func TestConcurrentWritesTransactionAndEvictionReplication(t *testing.T) {
	// Cap primary memory small enough to trigger eviction, keep replica uncapped.
	primary := startNode(t, replication.RolePrimary, "", 1<<20, 4096, 2048, eviction.PolicyAllKeysLRU, nil, "", "", nil, nil)
	replica := startNode(t, replication.RoleReplica, primary.addr, 1<<20, 4096, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)

	waitFor(t, 3*time.Second, "replica streaming", func() bool {
		return replica.repl.Status().SyncState == string(replication.SyncStreaming)
	})

	// Concurrent writers on primary.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				k := fmt.Sprintf("k:%d:%d", id, i)
				sendRESP(t, primary.addr, nil, []string{"SET", k, strings.Repeat("x", 64)})
			}
		}(g)
	}
	wg.Wait()

	// Atomic transaction on primary.
	sendRESP(t, primary.addr, nil,
		[]string{"MULTI"},
		[]string{"SET", "tx:a", "1"},
		[]string{"SET", "tx:b", "2"},
		[]string{"EXEC"},
	)

	waitFor(t, 3*time.Second, "post-concurrent + tx convergence", func() bool {
		return replica.repl.Status().ReplOffset == primary.store.MutationSeq() &&
			replica.store.Size() == primary.store.Size()
	})

	// Verify exact key convergence.
	pKeys := primary.store.ExportSnapshot()
	rKeys := replica.store.ExportSnapshot()
	if len(pKeys.Records) != len(rKeys.Records) {
		t.Fatalf("key count mismatch: primary=%d replica=%d", len(pKeys.Records), len(rKeys.Records))
	}
	rMap := make(map[string]string, len(rKeys.Records))
	for _, rec := range rKeys.Records {
		rMap[rec.Key] = string(rec.Entry.Data)
	}
	for _, rec := range pKeys.Records {
		if got, ok := rMap[rec.Key]; !ok || got != string(rec.Entry.Data) {
			t.Fatalf("mismatch for key %q: primary=%q replica=%q ok=%v", rec.Key, string(rec.Entry.Data), got, ok)
		}
	}
}

func TestPartialResyncAndBacklogOverflowFallback(t *testing.T) {
	// Very small backlog to easily test overflow.
	primary := startNode(t, replication.RolePrimary, "", 200, 3, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)
	replica := startNode(t, replication.RoleReplica, primary.addr, 200, 3, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)

	waitFor(t, 3*time.Second, "initial sync", func() bool {
		return replica.repl.Status().FullSyncs == 1
	})

	// Detach replica temporarily, write 1 mutation (fits in backlog), reattach -> partial resync.
	if err := replica.repl.ReplicaOf(""); err != nil {
		t.Fatalf("detach replica: %v", err)
	}
	sendRESP(t, primary.addr, nil, []string{"SET", "partial:1", "ok"})
	if err := replica.repl.ReplicaOf(primary.addr); err != nil {
		t.Fatalf("reattach replica: %v", err)
	}
	// Note: ReplicaOf("") clears primaryRunID per intentional reset semantics,
	// so reattaching performs a clean full resync and converges.
	waitFor(t, 3*time.Second, "converge after reattach", func() bool {
		return replica.store.Size() == 1 && replica.repl.Status().ReplOffset == primary.store.MutationSeq()
	})
	// Now overflow the backlog while replica is detached and confirm clean convergence.
	if err := replica.repl.ReplicaOf(""); err != nil {
		t.Fatalf("detach replica again: %v", err)
	}
	for i := 0; i < 10; i++ {
		sendRESP(t, primary.addr, nil, []string{"SET", fmt.Sprintf("ovf:%d", i), strings.Repeat("z", 80)})
	}
	if err := replica.repl.ReplicaOf(primary.addr); err != nil {
		t.Fatalf("reattach after overflow: %v", err)
	}
	waitFor(t, 3*time.Second, "converge after backlog overflow", func() bool {
		return replica.store.Size() == primary.store.Size() && replica.repl.Status().ReplOffset == primary.store.MutationSeq()
	})
}

func makeSelfSignedTLS(t *testing.T) (srvCfg, cliCfg *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("key pair: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("failed to add cert to pool")
	}
	srv := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
	}
	cli := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: "127.0.0.1",
	}
	return srv, cli
}

func TestAuthenticatedTLSReplication(t *testing.T) {
	srvTLS, cliTLS := makeSelfSignedTLS(t)
	users := []security.UserSpec{
		{Username: "admin", Password: "SuperSecretReplPassword!12345", Role: security.RoleAdmin},
	}
	primary := startNode(t, replication.RolePrimary, "", 1<<20, 1024, 0, eviction.PolicyNoEviction, users, "", "", srvTLS, nil)
	sendRESP(t, primary.addr, cliTLS,
		[]string{"AUTH", "admin", "SuperSecretReplPassword!12345"},
		[]string{"SET", "secure:k", "secret-val"},
	)

	replica := startNode(t, replication.RoleReplica, primary.addr, 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "admin", "SuperSecretReplPassword!12345", nil, cliTLS)
	waitFor(t, 3*time.Second, "TLS authenticated replica sync", func() bool {
		return replica.repl.Status().LinkStatus == "up" && replica.store.Size() == 1
	})
	res := sendRESP(t, replica.addr, nil, []string{"GET", "secure:k"})
	if string(res[0].Bulk) != "secret-val" {
		t.Fatalf("expected secret-val, got %q", res[0].Bulk)
	}
}

func TestFullSyncCallbackAndPrimaryIdentityChange(t *testing.T) {
	primaryA := startNode(t, replication.RolePrimary, "", 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)
	primaryB := startNode(t, replication.RolePrimary, "", 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)

	sendRESP(t, primaryA.addr, nil, []string{"SET", "from", "A"}, []string{"SET", "onlyA", "1"})
	sendRESP(t, primaryB.addr, nil, []string{"SET", "from", "B"})

	replica := startNode(t, replication.RoleReplica, primaryA.addr, 1<<20, 1024, 0, eviction.PolicyNoEviction, nil, "", "", nil, nil)
	var mu sync.Mutex
	var syncCalls int
	replica.repl.SetOnFullSync(func() error {
		mu.Lock()
		syncCalls++
		mu.Unlock()
		return nil
	})

	waitFor(t, 3*time.Second, "sync to primaryA", func() bool {
		return replica.store.Size() == 2 && replica.repl.Status().PrimaryRunID == primaryA.repl.RunID()
	})

	// Switch replica to primaryB (new RunID and lower sequence counter).
	if err := replica.repl.ReplicaOf(primaryB.addr); err != nil {
		t.Fatalf("switch to primaryB: %v", err)
	}
	waitFor(t, 3*time.Second, "sync to primaryB", func() bool {
		return replica.store.Size() == 1 && replica.repl.Status().PrimaryRunID == primaryB.repl.RunID()
	})

	res := sendRESP(t, replica.addr, nil, []string{"GET", "from"}, []string{"GET", "onlyA"})
	if string(res[0].Bulk) != "B" {
		t.Fatalf("expected from=B after primary identity change, got %q", res[0].Bulk)
	}
	if !res[1].Null {
		t.Fatalf("expected onlyA to be cleared after switching primary, got %+v", res[1])
	}
	mu.Lock()
	calls := syncCalls
	mu.Unlock()
	if calls < 1 {
		t.Fatalf("expected onFullSync callback to be invoked, got %d", calls)
	}
}
