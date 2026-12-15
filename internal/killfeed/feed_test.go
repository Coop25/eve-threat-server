package killfeed

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

var t0 = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

type fakeNamer struct{}

func (fakeNamer) Name(_ context.Context, kms []killmail.Killmail) []Kill {
	out := make([]Kill, len(kms))
	for i, km := range kms {
		out[i] = FromKillmail(km)
		out[i].Victim.CharacterName = "Named"
	}
	return out
}

func newFeed() *Feed {
	return New(fakeNamer{}, func(id int32) bool { return id == 30000142 }, func() time.Time { return t0 })
}

func km(id int64) killmail.Killmail {
	return killmail.Killmail{ID: id, Time: t0.Add(-time.Minute), SystemID: 30000142, AttackerCount: 2, Labels: []string{"ganked"}, TotalValue: 5}
}

func start(t *testing.T, f *Feed) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func recv(t *testing.T, s *Sub) Kill {
	t.Helper()
	select {
	case k, ok := <-s.Events():
		if !ok {
			t.Fatal("channel closed")
		}
		return k
	case <-time.After(2 * time.Second):
		t.Fatal("timeout")
	}
	return Kill{}
}

func expectNone(t *testing.T, s *Sub) {
	t.Helper()
	select {
	case k := <-s.Events():
		t.Fatalf("unexpected kill %+v", k)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestPublishFansOut(t *testing.T) {
	f := newFeed()
	a, b := f.Subscribe(), f.Subscribe()
	start(t, f)
	f.Publish(km(1))
	for _, s := range []*Sub{a, b} {
		k := recv(t, s)
		if k.KillmailID != 1 || !k.Ganked || len(k.Labels) != 1 || k.Victim.CharacterName != "Named" || k.SystemID != 30000142 {
			t.Fatalf("bad kill %+v", k)
		}
	}
}

func TestPublishFiltersOffMap(t *testing.T) {
	f := newFeed()
	s := f.Subscribe()
	start(t, f)
	k := km(1)
	k.SystemID = 31000005
	f.Publish(k)
	expectNone(t, s)
}

func TestPublishFiltersNPCAndPadding(t *testing.T) {
	f := newFeed()
	s := f.Subscribe()
	start(t, f)
	n := km(1)
	n.NPC = true
	p := km(2)
	p.Labels = []string{"padding"}
	f.Publish(n)
	f.Publish(p)
	expectNone(t, s)
}

func TestPublishFiltersOld(t *testing.T) {
	f := newFeed()
	s := f.Subscribe()
	start(t, f)
	k := km(1)
	k.Time = t0.Add(-61 * time.Minute)
	f.Publish(k)
	expectNone(t, s)
}

func TestPublishNeverBlocks(t *testing.T) {
	f := newFeed()
	start1 := time.Now()
	for i := 0; i < 1000; i++ {
		f.Publish(km(int64(i)))
	}
	if d := time.Since(start1); d > 100*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	if f.Dropped() != 1000-queueBuffer {
		t.Fatalf("dropped %d", f.Dropped())
	}
}

func TestSlowSubscriberDropped(t *testing.T) {
	f := newFeed()
	slow, fast := f.Subscribe(), f.Subscribe()
	start(t, f)
	got := 0
	done := make(chan struct{})
	go func() {
		for range fast.Events() {
			got++
			if got == 100 {
				close(done)
				return
			}
		}
	}()
	for i := 0; i < 100; i++ {
		f.Publish(km(int64(i)))
		time.Sleep(time.Millisecond) // keep the queue from overflowing
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("fast sub got %d", got)
	}
	n := 0
	for range slow.Events() { // must terminate: channel was closed
		n++
	}
	if n != subBuffer {
		t.Fatalf("slow sub buffered %d, want %d", n, subBuffer)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	f := newFeed()
	s := f.Subscribe()
	s.Close()
	s.Close()
	if _, ok := <-s.Events(); ok {
		t.Fatal("expected closed")
	}
}

func TestRunCancelClosesSubs(t *testing.T) {
	f := newFeed()
	s := f.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- f.Run(ctx) }()
	cancel()
	if err := <-errc; err != context.Canceled {
		t.Fatalf("err %v", err)
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("expected closed")
	}
	if _, ok := <-f.Subscribe().Events(); ok {
		t.Fatal("subscribe after Run should be closed")
	}
}

func TestFromKillmailEmptyLabelsNotNil(t *testing.T) {
	k := FromKillmail(killmail.Killmail{ID: 1})
	if k.Labels == nil || len(k.Labels) != 0 {
		t.Fatalf("Labels = %#v, want empty non-nil", k.Labels)
	}
}
