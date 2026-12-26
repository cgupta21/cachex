package tests

import (
	"context"
	"testing"

	"cachex/internal/persistence"
	"cachex/internal/pubsub"
	"cachex/internal/storage"
)

func TestTransactionPersistsAtomicBatchAndPubSubIsEphemeral(t *testing.T) {
	dir := t.TempDir()
	store := storage.NewMemoryStore()
	mgr := persistence.NewManager(store, persistence.Options{
		DataDir:    dir,
		AOFEnabled: true,
		AOFFsync:   persistence.FsyncAlways,
	})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("mgr.Start: %v", err)
	}

	// Commit a 2-key transaction; must produce exactly ONE MutationBatch AOF record.
	store.BeginTxBatch()
	store.Set("tx1", storage.StringEntry([]byte("v1")))
	store.Set("tx2", storage.StringEntry([]byte("v2")))
	store.CommitTxBatch()

	// Publish a Pub/Sub message; must NOT be persisted.
	brk := pubsub.NewBroker(8)
	brk.Publish("ephemeral", []byte("secret"))

	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("mgr.Stop: %v", err)
	}

	replay, err := persistence.ReplayAOF(dir+"/"+persistence.AOFFileName, persistence.DefaultMaxRecordBytes, false)
	if err != nil {
		t.Fatalf("ReplayAOF: %v", err)
	}
	if len(replay.Records) != 1 || replay.Records[0].Op != storage.MutationBatch || len(replay.Records[0].Batch) != 2 {
		t.Fatalf("expected exactly 1 atomic MutationBatch(2) record, got %+v", replay.Records)
	}

	// Recover into a fresh store and confirm both transaction keys restored.
	recStore := storage.NewMemoryStore()
	recMgr := persistence.NewManager(recStore, persistence.Options{
		DataDir:    dir,
		AOFEnabled: true,
		AOFFsync:   persistence.FsyncAlways,
	})
	if err := recMgr.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	v1, ok1 := recStore.Get("tx1")
	v2, ok2 := recStore.Get("tx2")
	if !ok1 || !ok2 || string(v1.Data) != "v1" || string(v2.Data) != "v2" {
		t.Fatalf("transaction recovery failed: tx1=%q(%v) tx2=%q(%v)", v1.Data, ok1, v2.Data, ok2)
	}
}
