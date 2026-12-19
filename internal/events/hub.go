// Package events is a tiny in-process pub/sub used to push live updates to
// open dashboards.
package events

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// ErrTooManySubscribers means the hub already holds its maximum of open
// streams.
var ErrTooManySubscribers = errors.New("too many subscribers")

// Hub fans out JSON messages to every subscriber.
type Hub struct {
	mu     sync.Mutex
	subs   map[int]chan []byte
	nextID int
	max    int
}

// NewHub creates an empty hub. maxSubscribers bounds how many event streams
// may be open at once; zero uses the default.
func NewHub(maxSubscribers int) *Hub {
	if maxSubscribers <= 0 {
		maxSubscribers = 32
	}
	return &Hub{subs: make(map[int]chan []byte), max: maxSubscribers}
}

// Publish sends one message to all subscribers. Slow subscribers are skipped
// instead of blocking the publisher.
func (h *Hub) Publish(event string, payload any) {
	msg, err := json.Marshal(struct {
		Event string `json:"event"`
		Data  any    `json:"data"`
		At    int64  `json:"at"`
	}{event, payload, time.Now().Unix()})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

// Subscribe returns a channel of messages and a function to unsubscribe. It
// fails when the hub is full, so one logged-in client cannot open an
// unbounded number of streams.
func (h *Hub) Subscribe() (<-chan []byte, func(), error) {
	ch := make(chan []byte, 16)
	h.mu.Lock()
	if len(h.subs) >= h.max {
		h.mu.Unlock()
		return nil, nil, ErrTooManySubscribers
	}
	id := h.nextID
	h.nextID++
	h.subs[id] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if c, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(c)
		}
		h.mu.Unlock()
	}, nil
}

// Subscribers returns the current subscriber count.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}
