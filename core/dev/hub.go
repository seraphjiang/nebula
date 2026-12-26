// Package dev is the `nebula dev` supervisor: it watches the source tree, decides with the build graph what is
// stale, rebuilds only that, and applies the matching reaction (restart the server, hot-swap an extension, reload).
package dev

import (
	"sync"
	"time"
)

// Event is what the browser (and tests) learn about the dev loop.
type Event struct {
	Type      string    `json:"type"` // ready | build-start | build-ok | build-error | server-restarted | reload-shell | hot-swap | swap-wasm | refresh-boot | supervisor-stale | warning
	Target    string    `json:"target,omitempty"`
	Extension string    `json:"extension,omitempty"`
	Message   string    `json:"message,omitempty"`
	Time      time.Time `json:"time"`
}

// Hub fans events out to subscribers. A slow subscriber loses events instead of blocking the build loop.
type Hub struct {
	mu     sync.Mutex
	subs   map[int]chan Event
	next   int
	recent []Event
}

func NewHub() *Hub { return &Hub{subs: map[int]chan Event{}} }

const recentMax = 100

func (h *Hub) Publish(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recent = append(h.recent, e)
	if len(h.recent) > recentMax {
		h.recent = h.recent[len(h.recent)-recentMax:]
	}
	for _, c := range h.subs {
		select {
		case c <- e:
		default: // subscriber is behind: drop rather than stall the build loop
		}
	}
}

// Subscribe returns a channel of future events and a function that ends the subscription.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.next
	h.next++
	c := make(chan Event, 64)
	h.subs[id] = c
	return c, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(c)
		}
	}
}

// Recent returns the last events, oldest first, so a page that loads late still sees the current error.
func (h *Hub) Recent() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Event(nil), h.recent...)
}

// LastError returns the most recent build-error that has not been followed by a build-ok for the same target.
func (h *Hub) LastErrors() map[string]Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]Event{}
	for _, e := range h.recent {
		switch e.Type {
		case "build-error":
			out[e.Target] = e
		case "build-ok":
			delete(out, e.Target)
		}
	}
	return out
}
