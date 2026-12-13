package api

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"chat-agent/internal/presentation"
)

// The panel document retains user pins and legacy cards. Each new per-turn
// view is its own revisioned document so it cannot fill the pin budget.
func turnCardID(kind presentation.Surface, request string) string {
	digest := sha256.Sum256([]byte(request))
	return fmt.Sprintf("%s-%x", kind, digest[:16])
}

func (s surfaceStore) cardDir(session string) string {
	return filepath.Join(s.dir, "turns", session)
}

func (s surfaceStore) forCard(session, id string) surfaceStore {
	return surfaceStore{dir: s.cardDir(session), cardID: id}
}

func (s surfaceStore) byID(session, role, id string) (surfaceStore, surfaceDocument, error) {
	doc, err := s.load(session, role)
	if err != nil {
		return s, doc, err
	}
	for _, item := range doc.Items {
		if item.ID == id {
			return s, doc, nil
		}
	}
	store := s.forCard(session, id)
	doc, err = store.load(session, role)
	return store, doc, err
}

func (s surfaceStore) turnPage(session, role, before string) ([]persistentSurface, string, error) {
	entries, err := os.ReadDir(s.cardDir(session))
	if os.IsNotExist(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	type ref struct {
		id string
		at time.Time
	}
	var refs []ref
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !validID(id) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, "", err
		}
		refs = append(refs, ref{id, info.ModTime()})
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].at.Equal(refs[j].at) {
			return refs[i].id > refs[j].id
		}
		return refs[i].at.After(refs[j].at)
	})
	if before != "" {
		found := false
		for i, r := range refs {
			if r.id == before {
				refs = refs[i+1:]
				found = true
				break
			}
		}
		if !found {
			return nil, "", errSurfaceConflict
		}
	}
	const pageSize = 32
	next := ""
	if len(refs) > pageSize {
		next = refs[pageSize-1].id
		refs = refs[:pageSize]
	}
	var cards []persistentSurface
	for _, r := range refs {
		doc, err := s.forCard(session, r.id).load(session, role)
		if err != nil {
			continue
		} // isolate a single unreadable card from the session
		cards = append(cards, doc.Items...)
	}
	return cards, next, nil
}

func (s surfaceStore) removeTurns(session, role string, requests []string) error {
	removed := map[string]bool{}
	for _, id := range requests {
		removed[id] = true
		for _, kind := range []presentation.Surface{presentation.Panel, presentation.Strip} {
			path := s.forCard(session, turnCardID(kind, id)).path(session)
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	doc, err := s.load(session, role)
	if err != nil {
		return err
	}
	kept := doc.Items[:0]
	for _, item := range doc.Items {
		if !removed[item.View.TurnID] {
			kept = append(kept, item)
		}
	}
	if len(kept) != len(doc.Items) {
		doc.Items = kept
		return s.save(doc)
	}
	return nil
}

func pinCount(doc surfaceDocument) int {
	count := 0
	for _, item := range doc.Items {
		if item.View.TurnID == "" {
			count++
		}
	}
	return count
}
