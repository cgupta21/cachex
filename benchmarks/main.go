package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/persistence"
	"cachex/internal/protocol"
	"cachex/internal/server"
	"cachex/internal/storage"
)

type benchResult struct {
	Workload   string  `json:"workload"`
	Requests   int     `json:"requests"`
	Clients    int     `json:"clients"`
	Pipeline   int     `json:"pipeline"`
	Payload    int     `json:"payload_bytes"`
	AOFFsync   string  `json:"aof_fsync"`
	DurationMs float64 `json:"duration_ms"`
	OpsPerSec  float64 `json:"ops_per_sec"`
	P50Us      float64 `json:"p50_us"`
	P95Us      float64 `json:"p95_us"`
	P99Us      float64 `json:"p99_us"`
	P999Us     float64 `json:"p999_us"`
}

func main() {
	clients := flag.Int("clients", 4, "concurrent TCP clients")
	requests := flag.Int("requests", 2000, "total requests per workload")
	payloadSize := flag.Int("payload", 64, "value payload size in bytes")
	pipeline := flag.Int("pipeline", 1, "pipeline depth per write")
	workload := flag.String("workload", "all", "workload: set,get,mset,mget,incr,lpush,hset,sadd,zadd,all")
	aofFsync := flag.String("aof-fsync", "none", "none, always, everysec, or no")
	jsonOut := flag.Bool("json", false, "output JSON")
	flag.Parse()

	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	cfg.MaxConnections = *clients + 16
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	store := storage.NewMemoryStore()

	var mgr *persistence.Manager
	if *aofFsync != "none" {
		dir, err := os.MkdirTemp("", "cachex-bench-*")
		if err != nil {
			panic(err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		fp, err := persistence.ParseFsyncPolicy(*aofFsync)
		if err != nil {
			panic(err)
		}
		mgr = persistence.NewManager(store, persistence.Options{
			DataDir:    filepath.Clean(dir),
			AOFEnabled: true,
			AOFFsync:   fp,
			Logger:     logger,
		})
		if err := mgr.Start(context.Background()); err != nil {
			panic(err)
		}
		defer func() { _ = mgr.Stop(context.Background()) }()
	}

	srv := server.NewTCPServer(cfg, logger, engine.NewEngine(store))
	if err := srv.Start(context.Background()); err != nil {
		panic(err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	workloads := []string{"set", "get", "mset", "mget", "incr", "lpush", "hset", "sadd", "zadd"}
	if *workload != "all" {
		workloads = strings.Split(*workload, ",")
	}

	payload := bytes.Repeat([]byte("a"), *payloadSize)
	results := make([]benchResult, 0, len(workloads))
	for _, wl := range workloads {
		res := runWorkload(srv.Addr(), strings.TrimSpace(wl), *clients, *requests, *pipeline, payload, *aofFsync)
		results = append(results, res)
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	if *jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"results":     results,
			"heap_alloc":  ms.HeapAlloc,
			"num_gc":      ms.NumGC,
			"pause_total": ms.PauseTotalNs,
			"go_version":  runtime.Version(),
			"gomaxprocs":  runtime.GOMAXPROCS(0),
		})
		return
	}
	for _, r := range results {
		fmt.Printf("%-6s clients=%-2d pipe=%-2d payload=%-4d aof=%-8s ops/s=%10.1f p50=%7.1fus p95=%7.1fus p99=%7.1fus p99.9=%7.1fus\n",
			r.Workload, r.Clients, r.Pipeline, r.Payload, r.AOFFsync, r.OpsPerSec, r.P50Us, r.P95Us, r.P99Us, r.P999Us)
	}
	fmt.Printf("HeapAlloc=%d B NumGC=%d PauseTotalNs=%d\n", ms.HeapAlloc, ms.NumGC, ms.PauseTotalNs)
}

func runWorkload(addr, wl string, clients, totalReqs, pipeline int, payload []byte, aofFsync string) benchResult {
	if pipeline < 1 {
		pipeline = 1
	}
	perClient := totalReqs / clients
	if perClient < 1 {
		perClient = 1
	}
	actualTotal := perClient * clients

	latencies := make([]int64, actualTotal)
	var wg sync.WaitGroup
	startAll := time.Now()

	wg.Add(clients)
	for c := 0; c < clients; c++ {
		go func(id int) {
			defer wg.Done()
			conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			r := protocol.NewReader(conn, protocol.DefaultLimits())
			w := protocol.NewWriter(conn)
			base := id * perClient

			for i := 0; i < perClient; i += pipeline {
				batch := pipeline
				if i+batch > perClient {
					batch = perClient - i
				}
				t0 := time.Now()
				for j := 0; j < batch; j++ {
					k := []byte("k:" + strconv.Itoa((id*1000+i+j)%512))
					switch wl {
					case "set":
						_ = w.WriteCommand("SET", k, payload)
					case "get":
						_ = w.WriteCommand("GET", k)
					case "mset":
						_ = w.WriteCommand("MSET", k, payload, []byte("k2:"+strconv.Itoa(j)), payload)
					case "mget":
						_ = w.WriteCommand("MGET", k, []byte("k2:"+strconv.Itoa(j)))
					case "incr":
						_ = w.WriteCommand("INCR", []byte("ctr:"+strconv.Itoa(id)))
					case "lpush":
						_ = w.WriteCommand("LPUSH", []byte("list:"+strconv.Itoa(id)), payload)
					case "hset":
						_ = w.WriteCommand("HSET", []byte("hash:"+strconv.Itoa(id)), k, payload)
					case "sadd":
						_ = w.WriteCommand("SADD", []byte("set:"+strconv.Itoa(id)), k)
					case "zadd":
						_ = w.WriteCommand("ZADD", []byte("zset:"+strconv.Itoa(id)), []byte(strconv.Itoa(i+j)), k)
					default:
						_ = w.WriteCommand("PING")
					}
				}
				_ = w.Flush()
				for j := 0; j < batch; j++ {
					_, _ = r.ReadValue()
				}
				elapsed := time.Since(t0).Nanoseconds() / int64(batch)
				for j := 0; j < batch; j++ {
					latencies[base+i+j] = elapsed
				}
			}
		}(c)
	}
	wg.Wait()
	dur := time.Since(startAll)

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	pct := func(p float64) float64 {
		idx := int(p * float64(len(latencies)-1))
		return float64(latencies[idx]) / 1000.0
	}
	return benchResult{
		Workload:   wl,
		Requests:   actualTotal,
		Clients:    clients,
		Pipeline:   pipeline,
		Payload:    len(payload),
		AOFFsync:   aofFsync,
		DurationMs: float64(dur.Microseconds()) / 1000.0,
		OpsPerSec:  float64(actualTotal) / dur.Seconds(),
		P50Us:      pct(0.50),
		P95Us:      pct(0.95),
		P99Us:      pct(0.99),
		P999Us:     pct(0.999),
	}
}
