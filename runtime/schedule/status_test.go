package schedule

import (
	"context"
	"io"
	"log"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type blockDispatcher struct{ started chan struct{} }

func (d blockDispatcher) Dispatch(ctx context.Context, _ uuid.UUID, _ string, _ map[string]any) error {
	d.started <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func newTestSched(d Dispatcher) (*Scheduler, *fakeClock, *atomic.Int64) {
	fc := &fakeClock{}
	s := New(fc, map[string]Dispatcher{"wasm": d}, log.New(io.Discard, "", 0))
	var ns atomic.Int64
	base := time.Unix(1_800_000_000, 0)
	s.SetNow(func() time.Time { return base.Add(time.Duration(ns.Load())) })
	return s, fc, &ns
}

// Re-registering the same spec (what the host's boot/upgrade loop does) must not
// reset the ticker, or a schedule re-registered more often than its period never fires.
func TestRegisterSameSpecKeepsTicker(t *testing.T) {
	d := newRecordingDispatcher()
	s, fc, _ := newTestSched(d)
	org := uuid.New()
	sc := Schedule{Key: "poll", Every: "15m", Do: "wasm:x"}
	if err := s.Register(org, sc); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()
	for i := 0; i < 5; i++ {
		if err := s.Register(org, sc); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(fc.tickers); got != 1 {
		t.Fatalf("tickers created = %d, want 1 (same spec must not recreate)", got)
	}
	fc.tickAll()
	<-d.fired
}

// A restart (Stop, new Start) keeps every registration and fires them again.
func TestSchedulesSurviveRestart(t *testing.T) {
	d := newRecordingDispatcher()
	s, fc, _ := newTestSched(d)
	o1, o2 := uuid.New(), uuid.New()
	for _, o := range []uuid.UUID{o1, o2} {
		_ = s.Register(o, Schedule{Key: "poll", Every: "15m", Do: "wasm:x"})
		_ = s.Register(o, Schedule{Key: "sync", Every: "30m", Do: "wasm:y"})
	}
	s.Start()
	if n := s.ActiveCount(); n != 4 {
		t.Fatalf("active after start = %d, want 4", n)
	}
	s.Stop()
	if n := s.ActiveCount(); n != 0 {
		t.Fatalf("active after stop = %d, want 0", n)
	}
	s.Start()
	if n := s.ActiveCount(); n != 4 {
		t.Fatalf("active after restart = %d, want 4", n)
	}
	fc.tickAll()
	for i := 0; i < 4; i++ {
		<-d.fired
	}
}

// A hung handler is cancelled by the fire timeout, so the job keeps firing.
func TestFireTimeoutUnsticksJob(t *testing.T) {
	d := blockDispatcher{started: make(chan struct{}, 4)}
	s, fc, _ := newTestSched(d)
	s.SetFireTimeout(20 * time.Millisecond)
	_ = s.Register(uuid.New(), Schedule{Key: "poll", Every: "1m", Do: "wasm:x"})
	s.Start()
	defer s.Stop()
	fc.tickAll()
	<-d.started
	time.Sleep(80 * time.Millisecond)
	fc.tickAll()
	select {
	case <-d.started:
	case <-time.After(2 * time.Second):
		t.Fatal("second fire never started: the hung first fire froze the job")
	}
	if st := s.Status()[0]; st.Failures < 1 {
		t.Fatalf("failures = %d, want >=1 (timeout)", st.Failures)
	}
}

func TestWatchdogLateAndRecovered(t *testing.T) {
	d := newRecordingDispatcher()
	s, fc, ns := newTestSched(d)
	_ = s.Register(uuid.New(), Schedule{Key: "poll", Every: "15m", Do: "wasm:x"})
	s.Start()
	defer s.Stop()
	w := NewWatchdog(s, 3)

	if tr := w.Check(); len(tr.Late) != 0 {
		t.Fatalf("late right after start: %+v", tr.Late)
	}
	ns.Store(int64(46 * time.Minute)) // > 3 * 15m with no fire
	tr := w.Check()
	if len(tr.NowLate) != 1 || len(tr.Late) != 1 {
		t.Fatalf("want 1 late, got %+v", tr)
	}
	if tr2 := w.Check(); len(tr2.NowLate) != 0 || len(tr2.Late) != 1 {
		t.Fatalf("second check must not re-announce: %+v", tr2)
	}
	fc.tickAll()
	<-d.fired
	deadline := time.Now().Add(2 * time.Second)
	for s.Status()[0].Runs == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if tr3 := w.Check(); len(tr3.Recovered) != 1 || len(tr3.Late) != 0 {
		t.Fatalf("want recovered, got %+v", tr3)
	}
}
