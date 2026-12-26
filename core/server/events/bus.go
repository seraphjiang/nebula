// Package events is a small in-process, tenant-scoped publish/subscribe bus. Extensions publish through the wasm
// host (events:<topic> permission); server code subscribes. Delivery is best effort and never blocks a publisher:
// a subscriber whose buffer is full loses the event (and the drop is counted).
package events

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Event is one published message. Tenant is set by the bus from the caller, never by the publisher's payload.
type Event struct {
	Tenant  string          `json:"tenant"`
	Topic   string          `json:"topic"`
	Source  string          `json:"source,omitempty"`
	Time    time.Time       `json:"time"`
	Payload json.RawMessage `json:"payload"`
}

const (
	MaxTopicLen   = 128
	MaxPayload    = 64 << 10
	defaultBuffer = 64
)

type sub struct {
	tenant, topic string
	ch            chan Event
}

type Bus struct {
	mu      sync.RWMutex
	subs    map[*sub]struct{}
	dropped atomic.Int64
	now     func() time.Time
}

func New() *Bus { return &Bus{subs: map[*sub]struct{}{}, now: time.Now} }

// Dropped is the number of events lost to slow subscribers.
func (b *Bus) Dropped() int64 { return b.dropped.Load() }

// Publish delivers to subscribers of the same tenant and exact topic.
func (b *Bus) Publish(_ context.Context, tenant, topic string, payload json.RawMessage) error {
	if tenant == "" {
		return errors.New("events: no tenant")
	}
	if topic == "" || len(topic) > MaxTopicLen {
		return errors.New("events: invalid topic")
	}
	if len(payload) > MaxPayload {
		return errors.New("events: payload too large")
	}
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	ev := Event{Tenant: tenant, Topic: topic, Time: b.now().UTC(), Payload: append(json.RawMessage(nil), payload...)}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for s := range b.subs {
		if s.tenant != tenant || s.topic != topic {
			continue
		}
		select {
		case s.ch <- ev:
		default:
			b.dropped.Add(1)
		}
	}
	return nil
}

// Subscribe returns a channel of events for one tenant and topic, and a cancel function that closes it.
func (b *Bus) Subscribe(tenant, topic string, buffer int) (<-chan Event, func()) {
	if buffer <= 0 {
		buffer = defaultBuffer
	}
	s := &sub{tenant: tenant, topic: topic, ch: make(chan Event, buffer)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	return s.ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, s)
			b.mu.Unlock()
			close(s.ch)
		})
	}
}
