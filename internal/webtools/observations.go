package webtools

import (
	"container/list"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
)

const (
	MaxObservationsPerSession = 8
	maxObservations           = 200
)

// ObservationStore belongs to one web client and uses conversation IDs as
// namespaces. Entries are immutable snapshots once handed to a reader.
type ObservationStore struct {
	mu       sync.Mutex
	sessions map[string]map[string]*list.Element
	order    list.List
}

type storedPage struct {
	session string
	page    Page
}

func (s *ObservationStore) Put(session string, page Page) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pages := s.sessions[session]
	for id, element := range pages {
		current := element.Value.(storedPage).page
		if current.URL != "" && page.URL == current.URL {
			page.PageID, page.Revision = id, current.Revision+1
			element.Value = storedPage{session: session, page: page}
			s.order.MoveToBack(element)
			return id, page.Revision
		}
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", 0
	}
	if len(pages) >= MaxObservationsPerSession {
		for element := s.order.Front(); element != nil; element = element.Next() {
			if element.Value.(storedPage).session == session {
				s.evict(element)
				break
			}
		}
	}
	if s.order.Len() >= maxObservations {
		s.evict(s.order.Front())
	}
	if s.sessions == nil {
		s.sessions = make(map[string]map[string]*list.Element)
	}
	pages = s.sessions[session]
	if pages == nil {
		pages = make(map[string]*list.Element)
		s.sessions[session] = pages
	}
	page.PageID, page.Revision = "p"+hex.EncodeToString(random[:]), 1
	pages[page.PageID] = s.order.PushBack(storedPage{session: session, page: page})
	return page.PageID, page.Revision
}

func (s *ObservationStore) evict(element *list.Element) {
	entry := s.order.Remove(element).(storedPage)
	pages := s.sessions[entry.session]
	delete(pages, entry.page.PageID)
	if len(pages) == 0 {
		delete(s.sessions, entry.session)
	}
}

func (s *ObservationStore) Get(session, id string) (Page, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element := s.sessions[session][id]
	if element == nil {
		return Page{}, false
	}
	s.order.MoveToBack(element)
	return element.Value.(storedPage).page, true
}

func (s *ObservationStore) Count(session string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions[session])
}

func PageCitation(id string, revision int) string {
	return id + "@" + strconv.Itoa(revision)
}

func PageReference(id string, revision int, local string) string {
	return PageCitation(id, revision) + "." + local
}

func SplitPageReference(value string) (string, int, string, bool) {
	id, rest, found := strings.Cut(value, "@")
	version, local, hasLocal := strings.Cut(rest, ".")
	revision, err := strconv.Atoi(version)
	if !found || len(id) < 2 || !hasLocal || local == "" || err != nil || revision < 1 {
		return "", 0, "", false
	}
	return id, revision, local, true
}
