package core

import (
	"sync"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
)

// Bus delivers change events to watchers, such as the desktop's Settings
// or "ut watch".  A watcher that falls behind misses events rather than
// slowing down changes.
type Bus struct {
	mu   sync.Mutex
	next int
	subs map[int]subscriber
}

type subscriber struct {
	area string
	ch   chan protocol.Event
}

func NewBus() *Bus {
	return &Bus{subs: map[int]subscriber{}}
}

// Subscribe returns a channel of events for one area, or all areas if
// area is empty, and a function that ends the subscription.
func (b *Bus) Subscribe(area string) (<-chan protocol.Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.next
	b.next++
	ch := make(chan protocol.Event, 64)
	b.subs[id] = subscriber{area: area, ch: ch}
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if s, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(s.ch)
		}
	}
}

// Publish sends an event from an area to its watchers.
func (b *Bus) Publish(area string, ev protocol.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.subs {
		if s.area != "" && s.area != area {
			continue
		}
		select {
		case s.ch <- ev:
		default:
		}
	}
}
