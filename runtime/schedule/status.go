package schedule

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

// DefaultStaleFactor is how many periods a schedule may go without starting a
// fire before it is reported as late.
const DefaultStaleFactor = 3

// JobStatus is a point-in-time view of one registered schedule.
type JobStatus struct {
	Org          uuid.UUID
	Key          string
	Every        time.Duration
	Do           string
	Active       bool // ticker running (scheduler started)
	Running      bool // a fire is in flight right now
	RegisteredAt time.Time
	StartedAt    time.Time
	LastStart    time.Time
	LastFinish   time.Time
	LastError    string
	Runs         int64
	Failures     int64
}

// Reference is the instant lateness is measured from: the last fire start, or,
// when it never fired, the moment its ticker started.
func (j JobStatus) Reference() time.Time {
	if !j.LastStart.IsZero() {
		return j.LastStart
	}
	return j.StartedAt
}

// Late reports whether the job has gone more than factor periods without
// starting a fire (a fire stuck in flight counts: it is why the next never
// starts). factor <= 0 uses DefaultStaleFactor.
func (j JobStatus) Late(now time.Time, factor int) bool {
	if !j.Active || j.Reference().IsZero() {
		return false
	}
	if factor <= 0 {
		factor = DefaultStaleFactor
	}
	return now.Sub(j.Reference()) > time.Duration(factor)*j.Every
}

// Status returns every registered schedule, ordered by (org, key).
func (s *Scheduler) Status() []JobStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statMu.Lock()
	defer s.statMu.Unlock()
	out := make([]JobStatus, 0, len(s.jobs))
	for k, j := range s.jobs {
		out = append(out, JobStatus{
			Org: k.org, Key: k.key, Every: j.every, Do: j.do,
			Active: j.ticker != nil, Running: j.running,
			RegisteredAt: j.registeredAt, StartedAt: j.startedAt,
			LastStart: j.lastStart, LastFinish: j.lastFinish, LastError: j.lastErr,
			Runs: j.runs, Failures: j.failures,
		})
	}
	sort.Slice(out, func(a, b int) bool {
		if x, y := out[a].Org.String(), out[b].Org.String(); x != y {
			return x < y
		}
		return out[a].Key < out[b].Key
	})
	return out
}

// ActiveCount is how many schedules currently have a running ticker. Hosts log it
// after boot/upgrade so "0 active" is visible instead of silent.
func (s *Scheduler) ActiveCount() int {
	n := 0
	for _, j := range s.Status() {
		if j.Active {
			n++
		}
	}
	return n
}

// Late returns the schedules that have gone more than factor periods without
// starting a fire, as of now.
func (s *Scheduler) Late(factor int) []JobStatus {
	now := s.clockNow()
	var late []JobStatus
	for _, j := range s.Status() {
		if j.Late(now, factor) {
			late = append(late, j)
		}
	}
	return late
}

// Transition is the edge-triggered result of one watchdog check.
type Transition struct {
	NowLate   []JobStatus // became late since the previous check
	Recovered []JobStatus // were late, fire again
	Late      []JobStatus // all currently late
}

// Watchdog tracks lateness across checks so a host notifies once per incident,
// not on every poll.
type Watchdog struct {
	s      *Scheduler
	factor int
	late   map[jobKey]bool
}

// NewWatchdog builds a watchdog over s. factor <= 0 uses DefaultStaleFactor.
func NewWatchdog(s *Scheduler, factor int) *Watchdog {
	return &Watchdog{s: s, factor: factor, late: map[jobKey]bool{}}
}

// Check evaluates the scheduler now and returns what changed since the last Check.
func (w *Watchdog) Check() Transition {
	var t Transition
	cur := map[jobKey]bool{}
	now := w.s.clockNow()
	for _, j := range w.s.Status() {
		k := jobKey{org: j.Org, key: j.Key}
		if j.Late(now, w.factor) {
			cur[k] = true
			t.Late = append(t.Late, j)
			if !w.late[k] {
				t.NowLate = append(t.NowLate, j)
			}
		} else if w.late[k] {
			t.Recovered = append(t.Recovered, j)
		}
	}
	w.late = cur
	return t
}

// Run checks every interval until ctx is done, calling onChange when a schedule
// goes late or recovers. The interval is the host's choice (no default here).
func (w *Watchdog) Run(ctx context.Context, interval time.Duration, onChange func(Transition)) {
	if interval <= 0 || onChange == nil {
		return
	}
	tk := w.s.clock.NewTicker(interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.Chan():
			if t := w.Check(); len(t.NowLate) > 0 || len(t.Recovered) > 0 {
				onChange(t)
			}
		}
	}
}
