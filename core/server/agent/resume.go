package agent

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// maxFrames bounds the replay buffer of one run; a reader that fell further behind gets 409 resume_gap and reads the session instead.
const maxFrames = 2000

// maxFrameBytes bounds the same buffer by size (R106-03): tool results of 32 KiB would otherwise let one run hold about 64 MiB. The oldest frames go first.
const maxFrameBytes = 4 << 20

type frame struct {
	id  int
	raw []byte // the whole SSE frame, ready to write
}

// runState is the live run of a session: the cancel function and the events it emitted (M2b.6, SSE Last-Event-ID resume).
// The primary stream (the POST that started the run) and any number of resume streams read the same buffer. When the primary stream is lost the run
// is cancelled after `grace` unless a resume stream is attached (grace 0: at once).
type runState struct {
	cancel context.CancelFunc
	grace  time.Duration

	mu        sync.Mutex
	frames    []frame
	base      int // ids of this run start after base; base is the last id of the session's earlier turns (R106-02)
	last      int // id of the newest frame
	bytes     int // size of the frames kept
	closed    bool
	wake      chan struct{} // closed and replaced on every change
	followers int
	lost      bool
	timer     *time.Timer
}

// newRunState starts a run whose event ids continue after base, so an id of an earlier turn is never valid for this one.
func newRunState(cancel context.CancelFunc, grace time.Duration, base int) *runState {
	return &runState{cancel: cancel, grace: grace, wake: make(chan struct{}), base: base, last: base}
}

func (r *runState) signal() { close(r.wake); r.wake = make(chan struct{}) }

// append records one event and returns its SSE frame.
func (r *runState) append(typ string, data []byte) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last++
	raw := []byte(fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", r.last, typ, data))
	r.frames = append(r.frames, frame{id: r.last, raw: raw})
	r.bytes += len(raw)
	drop := 0
	for len(r.frames)-drop > 1 && (len(r.frames)-drop > maxFrames || r.bytes > maxFrameBytes) {
		r.bytes -= len(r.frames[drop].raw)
		drop++
	}
	if drop > 0 {
		r.frames = append([]frame(nil), r.frames[drop:]...)
	}
	r.signal()
	return raw
}

func (r *runState) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
	}
	r.signal()
}

// primaryLost is called when the stream that started the run is gone.
func (r *runState) primaryLost() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lost = true
	r.armLocked()
}

func (r *runState) armLocked() {
	if r.closed || !r.lost || r.followers > 0 || r.timer != nil {
		return
	}
	if r.grace <= 0 {
		go r.cancel()
		return
	}
	r.timer = time.AfterFunc(r.grace, r.cancel)
}

func (r *runState) attach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.followers++
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

func (r *runState) detach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.followers--
	r.armLocked()
}

// since returns the frames after id and the id of the newest of them, whether the buffer still reaches back that far, whether the run is over, and the channel that signals more.
func (r *runState) since(id int) (out [][]byte, newest int, ok bool, closed bool, wake <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ok = len(r.frames) == 0 || id >= r.frames[0].id-1
	if !ok {
		return nil, id, false, r.closed, r.wake
	}
	newest = id
	for _, f := range r.frames {
		if f.id > id {
			out = append(out, f.raw)
			newest = f.id
		}
	}
	return out, newest, true, r.closed, r.wake
}

// resumeRun is GET /v1/agent/sessions/{id}/events: it replays the events of the running turn after Last-Event-ID (header, or the lastEventId query for
// clients that cannot set it) and follows it to its end. It needs the session owner, like every other route of the session, and carries only what the
// first stream carried.
func (s *Service) resumeRun(ctx context.Context, r *httpapi.Request) (any, error) {
	sess, err := s.session(ctx, r.Path["id"])
	if err != nil {
		return nil, err
	}
	last := -1 // no id: from the start of the running turn
	v := r.LastEventID
	if v == "" {
		v = r.Query.Get("lastEventId")
	}
	if v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, apierr.Validation("Last-Event-ID must be the number of the last event received", "")
		}
		last = n
	}
	s.mu.Lock()
	rs := s.running[sess.ID]
	s.mu.Unlock()
	if rs == nil {
		return nil, apierr.Conflict("no_active_run", "this session is not answering a message", "Read the session with getAgentSession.")
	}
	if last <= 0 {
		last = rs.base // 0 or none: the whole turn
	}
	if _, _, ok, _, _ := rs.since(last); !ok {
		return nil, apierr.Conflict("resume_gap", "too many events passed to resume the stream", "Read the session with getAgentSession.")
	}
	rs.attach()
	return httpapi.Streamed(func(w http.ResponseWriter) {
		defer rs.detach()
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush() // the client has its headers before the first event
		}
		tick := time.NewTicker(s.cfg.KeepAlive)
		defer tick.Stop()
		for {
			out, newest, ok, closed, wake := rs.since(last)
			if !ok {
				return
			}
			for _, raw := range out {
				if _, err := w.Write(raw); err != nil {
					return
				}
			}
			if len(out) > 0 {
				last = newest
				if fl != nil {
					fl.Flush()
				}
			}
			if closed {
				return
			}
			select {
			case <-wake:
			case <-tick.C:
				if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			case <-ctx.Done():
				return
			}
		}
	}), nil
}

func (r *runState) lastID() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

// maxLastIDs caps Service.lastID. Event ids are int64-safe and stay below 2^53 (JS safe integers): the boot epoch is the start time in seconds
// shifted by 20 bits, so each second of boot time leaves room for about a million events before the next boot's ids could overlap.
const (
	maxLastIDs = 4096
	epochShift = 20
)

// bootEpoch is the first id base of a process: a later start always has a higher one, so an id kept from before a restart is below
// the buffer of every run of the new process and a resume with it gets 409 resume_gap (R107-03).
func bootEpoch(now time.Time) int { return int(now.Unix()) << epochShift }

// idBase is where the next turn of a session starts counting; the caller holds s.mu.
func (s *Service) idBase(sid string) int {
	if n, ok := s.lastID[sid]; ok && n > s.idFloor {
		return n
	}
	return s.idFloor
}

// keepLastID remembers where a session's turn ended; the caller holds s.mu. A full map is dropped and its highest id becomes the floor for every
// session, so ids still only grow and the map stays bounded.
func (s *Service) keepLastID(sid string, last int) {
	if len(s.lastID) >= maxLastIDs {
		for _, n := range s.lastID {
			if n > s.idFloor {
				s.idFloor = n
			}
		}
		s.lastID = map[string]int{}
	}
	if last > s.idFloor {
		s.lastID[sid] = last
	}
}
