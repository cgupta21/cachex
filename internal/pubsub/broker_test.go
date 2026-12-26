package pubsub

import (
	"bytes"
	"reflect"
	"testing"
)

func TestMatchPattern(t *testing.T) {
	cases := []struct {
		pat  string
		str  string
		want bool
	}{
		{"news.*", "news.sports", true},
		{"news.*", "news.sports.nba", true},
		{"news.*", "weather.us", false},
		{"h?llo", "hello", true},
		{"h?llo", "hllo", false},
		{"h[ae]llo", "hallo", true},
		{"h[ae]llo", "hillo", false},
		{"h[^e]llo", "hallo", true},
		{"h[^e]llo", "hello", false},
		{`a\*b`, "a*b", true},
		{`a\*b`, "axxxb", false},
		{"bin\x00*", "bin\x00\xff\x01", true},
	}
	for _, tc := range cases {
		if got := MatchPattern(tc.pat, tc.str); got != tc.want {
			t.Fatalf("MatchPattern(%q, %q) = %v, want %v", tc.pat, tc.str, got, tc.want)
		}
	}
}

func TestBrokerSubscribePublishAndBackpressure(t *testing.T) {
	b := NewBroker(2)
	slow := b.NewSubscriber()
	fast := NewBroker(16).NewSubscriber()
	_ = fast
	// Register a normal subscriber on the same broker to test backpressure isolation.
	other := b.NewSubscriber()

	if counts := b.Subscribe(slow, "ch\x001"); !reflect.DeepEqual(counts, []int{1}) {
		t.Fatalf("unexpected subscribe counts: %v", counts)
	}
	b.PSubscribe(other, "ch\x00*")

	if chans := b.Channels("ch\x00*"); !reflect.DeepEqual(chans, []string{"ch\x001"}) {
		t.Fatalf("unexpected Channels: %v", chans)
	}
	if ns := b.NumSub("ch\x001", "none"); ns[0].Count != 1 || ns[1].Count != 0 {
		t.Fatalf("unexpected NumSub: %+v", ns)
	}
	if np := b.NumPat(); np != 1 {
		t.Fatalf("expected NumPat 1, got %d", np)
	}

	// Publish 6 messages without reading from slow (queue size = 2).
	payload := []byte("msg\x00\xff")
	for i := 0; i < 6; i++ {
		if n := b.Publish("ch\x001", payload); n != 2 {
			t.Fatalf("expected 2 matching subscribers, got %d", n)
		}
	}
	if dropped := slow.Dropped.Load(); dropped != 4 {
		t.Fatalf("expected slow subscriber to drop 4 messages, got %d", dropped)
	}
	msg := <-slow.Queue
	if msg.Kind != "message" || msg.Channel != "ch\x001" || !bytes.Equal(msg.Payload, payload) {
		t.Fatalf("unexpected delivered message: %+v", msg)
	}
	pmsg := <-other.Queue
	if pmsg.Kind != "pmessage" || pmsg.Pattern != "ch\x00*" || pmsg.Channel != "ch\x001" {
		t.Fatalf("unexpected delivered pmessage: %+v", pmsg)
	}

	// Cleanup removes channels and patterns and closes queues.
	b.RemoveSubscriber(slow)
	b.RemoveSubscriber(other)
	if len(b.Channels("")) != 0 || b.NumPat() != 0 {
		t.Fatalf("expected empty broker after cleanup")
	}
}

func FuzzMatchPattern(f *testing.F) {
	f.Add("news.*", "news.tech")
	f.Add("h[a-z]?*", "hello")
	f.Add(`\*`, "*")
	f.Fuzz(func(t *testing.T, pat, s string) {
		_ = MatchPattern(pat, s)
	})
}

func BenchmarkPublish(b *testing.B) {
	brk := NewBroker(64)
	sub := brk.NewSubscriber()
	brk.Subscribe(sub, "events")
	go func() {
		for range sub.Queue {
		}
	}()
	payload := []byte("benchmark-payload")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		brk.Publish("events", payload)
	}
	b.StopTimer()
	brk.RemoveSubscriber(sub)
}
