package stock

import "sync"

type Store struct {
	mu    sync.Mutex
	items map[string]int
}

func New(initial map[string]int) *Store {
	s := &Store{items: make(map[string]int)}
	for k, v := range initial {
		s.items[k] = v
	}
	return s
}

func (s *Store) Take(sku string, qty int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if qty <= 0 || qty > s.items[sku] {
		return false
	}
	s.items[sku] -= qty
	return true
}

func (s *Store) Left(sku string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.items[sku]
}
