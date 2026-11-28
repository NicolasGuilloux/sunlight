package events

import "testing"

func TestBroker(t *testing.T) {
	b := NewBroker()
	ch, cancel := b.Subscribe(2)
	b.Publish("a", 1)
	b.Publish("b", 2)
	b.Publish("c", 3) // dropped: buffer full
	if e := <-ch; e.Type != "a" || e.ID != 1 {
		t.Errorf("first = %+v", e)
	}
	if e := <-ch; e.Type != "b" {
		t.Errorf("second = %+v", e)
	}
	select {
	case e := <-ch:
		t.Errorf("unexpected %+v", e)
	default:
	}
	cancel()
	cancel() // idempotent
	if _, ok := <-ch; ok {
		t.Error("channel should be closed")
	}
	if b.Subscribers() != 0 {
		t.Error("subscriber not removed")
	}
	b.Publish("d", nil) // no subscribers, no panic
	var nilBroker *Broker
	nilBroker.Publish("e", nil)
}
