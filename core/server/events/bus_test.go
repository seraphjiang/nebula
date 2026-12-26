package events

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBusIsTenantAndTopicScoped(t *testing.T) {
	b := New()
	a, cancelA := b.Subscribe("A", "x.y", 4)
	defer cancelA()
	bb, cancelB := b.Subscribe("B", "x.y", 4)
	defer cancelB()
	other, cancelO := b.Subscribe("A", "other", 4)
	defer cancelO()
	if err := b.Publish(context.Background(), "A", "x.y", json.RawMessage(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-a:
		if ev.Tenant != "A" || string(ev.Payload) != `{"n":1}` {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("A did not receive")
	}
	for name, ch := range map[string]<-chan Event{"tenant B": bb, "other topic": other} {
		select {
		case ev := <-ch:
			t.Fatalf("%s received %+v", name, ev)
		default:
		}
	}
}

func TestBusNeverBlocksAndValidates(t *testing.T) {
	b := New()
	_, cancel := b.Subscribe("A", "t", 1)
	defer cancel()
	for i := 0; i < 5; i++ {
		if err := b.Publish(context.Background(), "A", "t", nil); err != nil {
			t.Fatal(err)
		}
	}
	if b.Dropped() != 4 {
		t.Fatalf("dropped = %d", b.Dropped())
	}
	if b.Publish(context.Background(), "", "t", nil) == nil ||
		b.Publish(context.Background(), "A", "", nil) == nil ||
		b.Publish(context.Background(), "A", strings.Repeat("x", MaxTopicLen+1), nil) == nil ||
		b.Publish(context.Background(), "A", "t", make([]byte, MaxPayload+1)) == nil {
		t.Fatal("invalid publish accepted")
	}
}
