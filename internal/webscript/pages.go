package webscript

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"

	"chat-agent/internal/webtools"
)

// A page identity has to outlive the call that opened it, or "continue where you
// left off" is impossible: the model would re-fetch, the address would be a new
// observation, and every reference it held would be invalid. The store therefore
// belongs to the conversation, not to the call.
//
// The bounds are the same shape the existing web_open/web_read tools use, on
// purpose: a model that has learned "keep at most a handful of pages and re-open
// when a reference goes stale" behaves identically in both readers. This is a
// second store because the search plugin's one is private to that plugin; unifying
// them needs a shared owner in internal/webtools, which is outside this change.
const (
	maxPagesPerSession = 8
	maxPageHandles     = 200
	maxPageSessions    = 256
)

// observed is one fetched document together with the revision this store gave it.
type observed struct {
	page     webtools.Page
	revision int
}

type sessionPages struct {
	pages map[string]observed
	// order is insertion order, oldest first, used as the eviction queue.
	order []string
}

type pageStore struct {
	mu       sync.Mutex
	sessions map[string]*sessionPages
	// sessionOrder evicts the least recently used conversation once the total bound
	// is reached, so one long-lived process cannot accumulate every session ever.
	sessionOrder []string
	total        int
}

func newPageStore() *pageStore {
	return &pageStore{sessions: map[string]*sessionPages{}}
}

func (s *pageStore) session(name string) *sessionPages {
	if s.sessions[name] == nil {
		s.sessions[name] = &sessionPages{pages: map[string]observed{}}
		s.sessionOrder = append(s.sessionOrder, name)
		// Evict the least recently used conversations, never the one being created:
		// losing the handle you just asked for would be a strange way to start. Two
		// bounds apply because either alone leaves a hole: many conversations with one
		// page each, or one conversation that keeps every handle it ever had.
		for (s.total > maxPageHandles || len(s.sessionOrder) > maxPageSessions) && len(s.sessionOrder) > 1 {
			oldest := s.sessionOrder[0]
			s.sessionOrder = s.sessionOrder[1:]
			if pages := s.sessions[oldest]; pages != nil {
				s.total -= len(pages.pages)
				delete(s.sessions, oldest)
			}
		}
	}
	return s.sessions[name]
}

// touch moves a conversation to the back of the eviction queue.
func (s *pageStore) touch(name string) {
	for index, existing := range s.sessionOrder {
		if existing != name {
			continue
		}
		s.sessionOrder = append(s.sessionOrder[:index], s.sessionOrder[index+1:]...)
		s.sessionOrder = append(s.sessionOrder, name)
		return
	}
}

// put keeps one observation and returns its handle and revision.
//
// Re-opening an address this conversation already holds reuses the handle and bumps
// the revision instead of creating a second entry. Two entries for one address would
// let a reference to the older observation resolve against the newer content, which
// is exactly the confusion a revision exists to prevent.
func (s *pageStore) put(sessionName string, page webtools.Page) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.session(sessionName)
	s.touch(sessionName)
	for id, entry := range session.pages {
		if entry.page.URL == "" || entry.page.URL != page.URL {
			continue
		}
		entry.page = page
		entry.revision++
		session.pages[id] = entry
		return id, entry.revision
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", 0
	}
	id := "p" + hex.EncodeToString(random[:])
	session.pages[id] = observed{page: page, revision: 1}
	session.order = append(session.order, id)
	s.total++
	// The oldest page of the same conversation is dropped once the bound is reached,
	// because a model that keeps opening pages instead of reading them should feel
	// the budget: the error says to open it again, and that is cheap.
	for len(session.order) > maxPagesPerSession {
		oldest := session.order[0]
		session.order = session.order[1:]
		delete(session.pages, oldest)
		s.total--
	}
	return id, 1
}

func (s *pageStore) get(sessionName, id string) (observed, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[sessionName]
	if session == nil {
		return observed{}, false
	}
	entry, ok := session.pages[id]
	return entry, ok
}

func (s *pageStore) count(sessionName string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.sessions[sessionName]; session != nil {
		return len(session.pages)
	}
	return 0
}

// reference names one link or table inside one observation.
//
// "<page>@<revision>.<local>" is deliberately opaque: the model copies it and never
// constructs one, so a reference taken before a re-fetch cannot be mistaken for a
// current one. The separators are ones a page id can never contain.
func reference(pageID string, revision int, local string) string {
	return pageID + "@" + strconv.Itoa(revision) + "." + local
}

func splitReference(value string) (string, int, string, bool) {
	at := strings.Index(value, "@")
	if at < 2 {
		return "", 0, "", false
	}
	pageID := value[:at]
	rest := value[at+1:]
	dot := strings.Index(rest, ".")
	if dot <= 0 {
		return "", 0, "", false
	}
	revision, err := strconv.Atoi(rest[:dot])
	if err != nil || revision <= 0 {
		return "", 0, "", false
	}
	local := rest[dot+1:]
	if local == "" {
		return "", 0, "", false
	}
	return pageID, revision, local, true
}

// errPageGone is the failure for a handle this conversation no longer holds. It is
// not a reason to fetch again silently: the caller named a page that is not here.
func errPageGone() *Failure {
	return &Failure{
		Stage:   StageOperation,
		Code:    CodeUnknownRef,
		Message: "that page handle is unknown or no longer kept for this conversation; open the address again with page.open",
	}
}

// errStaleRef refuses a reference from an earlier observation of the same address.
func errStaleRef() *Failure {
	return &Failure{
		Stage:   StageOperation,
		Code:    CodeStaleRef,
		Message: "that reference came from an earlier observation of this page and the page has been fetched again since; ask for the links or tables again and use the new references",
	}
}
