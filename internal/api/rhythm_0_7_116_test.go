package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/companion"
)

func TestSessionRhythmAPIRoundTripConflictAndReset(t *testing.T) {
	s := qqTestServer(t)
	id := surfaceTestSession(t, s)
	path := "/api/sessions/" + id + "/rhythm"

	w := surfaceActionRequest(t, s, "GET", path, "")
	if w.Code != 200 {
		t.Fatalf("GET rhythm: %d %s", w.Code, w.Body.String())
	}
	var view rhythmView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Revision != 0 || view.MaxBubbles != nil || view.Proactive != nil || view.SessionID != id {
		t.Fatalf("unexpected default view: %+v", view)
	}

	w = surfaceActionRequest(t, s, "PUT", path, `{"revision":0,"proactive":false,"quiet_start":"22:00","quiet_end":"08:00","max_bubbles":2,"stickers":false,"voice":true}`)
	if w.Code != 200 {
		t.Fatalf("PUT rhythm: %d %s", w.Code, w.Body.String())
	}
	view = rhythmView{}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Revision != 1 || view.MaxBubbles == nil || *view.MaxBubbles != 2 ||
		view.Proactive == nil || *view.Proactive || view.QuietStart != "22:00" ||
		view.Stickers == nil || *view.Stickers || view.Voice == nil || !*view.Voice {
		t.Fatalf("unexpected saved view: %+v", view)
	}

	w = surfaceActionRequest(t, s, "PUT", path, `{"revision":0}`)
	if w.Code != 409 {
		t.Fatalf("stale PUT: %d %s", w.Code, w.Body.String())
	}
	w = surfaceActionRequest(t, s, "PUT", path, `{"revision":1,"max_bubbles":5}`)
	if w.Code != 400 {
		t.Fatalf("out-of-range PUT: %d %s", w.Code, w.Body.String())
	}

	w = surfaceActionRequest(t, s, "DELETE", path+"?revision=0", "")
	if w.Code != 409 {
		t.Fatalf("stale DELETE: %d %s", w.Code, w.Body.String())
	}
	w = surfaceActionRequest(t, s, "DELETE", path+"?revision=1", "")
	if w.Code != 200 {
		t.Fatalf("DELETE rhythm: %d %s", w.Code, w.Body.String())
	}
	w = surfaceActionRequest(t, s, "GET", path, "")
	view = rhythmView{}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Revision != 0 || view.MaxBubbles != nil || view.QuietStart != "" {
		t.Fatalf("override survived reset: %+v", view)
	}
}

func TestSessionRhythmCapsBubblesAndBlocksProactive(t *testing.T) {
	s := qqTestServer(t)
	id := surfaceTestSession(t, s)
	two, off := 2, false
	if _, err := s.rhythm.Set(id, 0, companion.SessionRhythm{MaxBubbles: &two, Proactive: &off}); err != nil {
		t.Fatal(err)
	}
	record := channelstore.OutboxRecord{SessionID: id, Text: "甲|||乙|||丙"}
	parts := s.replyBubbles(record)
	if len(parts) != 2 {
		t.Fatalf("max bubbles 2 produced %d parts: %q", len(parts), parts)
	}
	if parts[0] != "甲" || !strings.Contains(parts[1], "乙") || !strings.Contains(parts[1], "丙") {
		t.Fatalf("bubble merge lost words: %q", parts)
	}
	if !s.rhythmBlocksProactive(id, time.Now()) {
		t.Fatal("proactive=false did not block the session")
	}

	// A quiet window override blocks only inside the window.
	other := surfaceTestSession(t, s)
	now := time.Now().In(s.location)
	start := now.Add(-time.Hour)
	end := now.Add(time.Hour)
	window := fmt.Sprintf("%02d:%02d", start.Hour(), start.Minute())
	windowEnd := fmt.Sprintf("%02d:%02d", end.Hour(), end.Minute())
	if _, err := s.rhythm.Set(other, 0, companion.SessionRhythm{QuietStart: window, QuietEnd: windowEnd}); err != nil {
		t.Fatal(err)
	}
	if !s.rhythmBlocksProactive(other, time.Now()) {
		t.Fatal("quiet window did not block the session")
	}
	// Without an override the session is never blocked.
	plain := surfaceTestSession(t, s)
	if s.rhythmBlocksProactive(plain, time.Now()) {
		t.Fatal("session without override was blocked")
	}
}
