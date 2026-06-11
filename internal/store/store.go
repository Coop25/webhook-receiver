package store

import (
	"encoding/json"
	"sync"

	"webhook-reciver/internal/models"
)

const maxEvents = 250

type Store struct {
	mu          sync.RWMutex
	events      []models.Event
	subscribers map[chan models.Event]struct{}
}

func New() *Store {
	return &Store{
		subscribers: make(map[chan models.Event]struct{}),
	}
}

func (s *Store) Append(event models.Event) {
	s.mu.Lock()
	if len(s.subscribers) == 0 {
		s.mu.Unlock()
		return
	}

	s.events = append(s.events, event)
	if len(s.events) > maxEvents {
		s.events = append([]models.Event(nil), s.events[len(s.events)-maxEvents:]...)
	}

	subscribers := make([]chan models.Event, 0, len(s.subscribers))
	for subscriber := range s.subscribers {
		subscribers = append(subscribers, subscriber)
	}
	s.mu.Unlock()

	for _, subscriber := range subscribers {
		select {
		case subscriber <- event:
		default:
		}
	}
}

func (s *Store) List(limit int) []models.Event {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || limit > len(s.events) {
		limit = len(s.events)
	}

	start := len(s.events) - limit
	if start < 0 {
		start = 0
	}

	selected := append([]models.Event(nil), s.events[start:]...)
	for left, right := 0, len(selected)-1; left < right; left, right = left+1, right-1 {
		selected[left], selected[right] = selected[right], selected[left]
	}
	return selected
}

func (s *Store) Get(id string) (models.Event, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].ID == id {
			return s.events[i], true
		}
	}
	return models.Event{}, false
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.events)
}

func (s *Store) SubscriberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.subscribers)
}

func (s *Store) Subscribe() (<-chan models.Event, func()) {
	ch := make(chan models.Event, 32)

	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()

	cancel := func() {
		s.mu.Lock()
		delete(s.subscribers, ch)
		if len(s.subscribers) == 0 {
			s.events = nil
		}
		s.mu.Unlock()
	}

	return ch, cancel
}

func EncodeSSE(event models.Event) ([]byte, error) {
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	return append([]byte("event: webhook\ndata: "), append(payload, []byte("\n\n")...)...), nil
}
