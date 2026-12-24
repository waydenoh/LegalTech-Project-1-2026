package main

import (
	"fmt"
	"sync"
	"sync/atomic"
)

// docxSessionStore retains recently uploaded original .docx archive bytes in memory
// so format-preserving exports can perform in-place XML patching while capping RAM usage.
type docxSessionStore struct {
	mu      sync.RWMutex
	maxKeep int
	order   []string
	blobs   map[string][]byte
	seq     atomic.Uint64
}

func newDOCXSessionStore(maxKeep int) *docxSessionStore {
	if maxKeep <= 0 {
		maxKeep = 5
	}
	return &docxSessionStore{
		maxKeep: maxKeep,
		blobs:   make(map[string][]byte, maxKeep),
	}
}

func (s *docxSessionStore) Put(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)

	id := fmt.Sprintf("doc_%d", s.seq.Add(1))

	s.mu.Lock()
	defer s.mu.Unlock()

	s.blobs[id] = cp
	s.order = append(s.order, id)
	for len(s.order) > s.maxKeep {
		evict := s.order[0]
		s.order = s.order[1:]
		delete(s.blobs, evict)
	}
	return id
}

func (s *docxSessionStore) Get(id string) []byte {
	if id == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.blobs[id]
}
