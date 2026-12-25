package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	channelstore "chat-agent/internal/channel"
	astrbotwire "chat-agent/internal/channel/astrbot"
	"chat-agent/internal/probe"
)

func newAstrBotAckFixture(t *testing.T) (*Server, *httptest.Server, string, string) {
	t.Helper()
	const (
		secret = "astrbot-ack-fixture-secret-over-32-characters"
		token  = "astrbot-ack-owner-token-over-32-characters"
	)
	agent := probe.DefaultConfig()
	agent.Demo = true
	app, err := New(Config{Agent: agent, DataDir: t.TempDir(), AccessToken: token, AstrBot: AstrBotConfig{
		Enabled: true, Secret: secret, RoleID: "companion", ClaimTimeout: 10 * time.Second,
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		server.Close()
		_ = app.Close(context.Background())
	})
	record, _, err := app.astrbot.store.CreateDelivery(channelstore.DeliveryIntent{
		Platform: "aiocqhttp", AccountID: "bot-1", ConversationKind: "private",
		SessionID: "session-one", RequestID: "request-one", TargetID: "friend-one",
		Text: "一\n\n二\n\n三",
	})
	if err != nil {
		t.Fatal(err)
	}
	return app, server, secret, record.DeliveryID
}

func postAstrBotAck(t *testing.T, server *httptest.Server, secret, deliveryID string, body map[string]any) int {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, server.URL+"/hooks/astrbot/v1/deliveries/"+deliveryID+"/ack", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Chat-Agent-Signature", astrbotwire.Signature(secret, raw))
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

// The ACK must accept the same bubble ceiling the renderer and the planner use, and
// reject exactly one past it instead of keeping a private copy of the number.
func TestAstrBotAckDeliveryAllowsConfiguredPlannedCount(t *testing.T) {
	app, server, secret, id := newAstrBotAckFixture(t)
	if _, ok, err := app.astrbot.store.ClaimPending(); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	limit := channelstore.MaxReplyBubbles
	code := postAstrBotAck(t, server, secret, id, map[string]any{
		"delivery_id": id, "state": "sent", "confirmed_bubbles": limit, "planned_bubbles": limit,
	})
	if code != http.StatusOK {
		t.Fatalf("planned=%d at the shared bubble limit was refused with HTTP %d", limit, code)
	}
	over := postAstrBotAck(t, server, secret, id, map[string]any{
		"delivery_id": id, "state": "sent", "confirmed_bubbles": limit + 1, "planned_bubbles": limit + 1,
	})
	if over != http.StatusConflict {
		t.Fatalf("planned=%d past the shared bubble limit returned HTTP %d, want 409", limit+1, over)
	}
	record, _ := app.astrbot.store.Outbox(id)
	if record.State != "sent" || record.Confirmed != limit || record.Planned != limit {
		t.Fatalf("counts at the limit were not recorded: %+v", record)
	}
}

// Let ClaimTimeout mark the delivery unknown, then deliver a signed receipt with the
// real counts. Progress and settlement land in one lock, the row stays unknown and is
// never requeued, and repeating the settled ACK is idempotent instead of a conflict.
func TestAstrBotAckDeliveryAtomicWithClaimTimeout(t *testing.T) {
	app, server, secret, id := newAstrBotAckFixture(t)
	if _, ok, err := app.astrbot.store.ClaimPending(); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	// Exactly what the ClaimTimeout timer does when the endpoint is too slow.
	if err := app.astrbot.store.SetOutboxState(id, "unknown"); err != nil {
		t.Fatal(err)
	}
	partial := map[string]any{
		"delivery_id": id, "state": "unknown", "confirmed_bubbles": 2, "planned_bubbles": 3,
	}
	if code := postAstrBotAck(t, server, secret, id, partial); code != http.StatusOK {
		t.Fatalf("progress receipt after a lapsed claim: HTTP %d", code)
	}
	record, ok := app.astrbot.store.Outbox(id)
	if !ok || record.State != "unknown" || record.Confirmed != 2 || record.Planned != 3 {
		t.Fatalf("progress and state were not recorded together: %+v", record)
	}
	for _, verdict := range []string{"sent", "failed"} {
		if code := postAstrBotAck(t, server, secret, id, map[string]any{"delivery_id": id, "state": verdict}); code != http.StatusConflict {
			t.Fatalf("legacy %q contradicted a partial receipt: HTTP %d", verdict, code)
		}
	}
	if _, claimed, err := app.astrbot.store.ClaimPending(); err != nil || claimed {
		t.Fatal("an uncertain delivery was requeued")
	}
	if code := postAstrBotAck(t, server, secret, id, partial); code != http.StatusOK {
		t.Fatalf("repeated progress receipt: HTTP %d", code)
	}
	settled := map[string]any{"delivery_id": id, "state": "sent", "confirmed_bubbles": 3, "planned_bubbles": 3}
	if code := postAstrBotAck(t, server, secret, id, settled); code != http.StatusOK {
		t.Fatalf("settlement after the lapsed claim: HTTP %d", code)
	}
	if code := postAstrBotAck(t, server, secret, id, settled); code != http.StatusOK {
		t.Fatalf("repeated settlement with counts: HTTP %d, want idempotent 200", code)
	}
	record, _ = app.astrbot.store.Outbox(id)
	if record.State != "sent" || record.Confirmed != 3 || record.Planned != 3 {
		t.Fatalf("final record = %+v", record)
	}
}

// An old gateway sends only the state. Missing counts mean "no new progress", not
// zero: a legacy ACK after a counted 3/3 must not reset the confirmed prefix.
func TestAstrBotLegacyAckWithoutCountsKeepsConfirmedProgress(t *testing.T) {
	app, server, secret, id := newAstrBotAckFixture(t)
	if _, ok, err := app.astrbot.store.ClaimPending(); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	counted := map[string]any{"delivery_id": id, "state": "sent", "confirmed_bubbles": 3, "planned_bubbles": 3}
	if code := postAstrBotAck(t, server, secret, id, counted); code != http.StatusOK {
		t.Fatalf("counted settlement: HTTP %d", code)
	}
	legacy := map[string]any{"delivery_id": id, "state": "sent"}
	if code := postAstrBotAck(t, server, secret, id, legacy); code != http.StatusOK {
		t.Fatalf("legacy ACK without counts: HTTP %d, want idempotent 200", code)
	}
	record, _ := app.astrbot.store.Outbox(id)
	if record.State != "sent" || record.Confirmed != 3 || record.Planned != 3 {
		t.Fatalf("legacy ACK reset the counts: %+v", record)
	}
	// The planned total is fixed and confirmed never goes backwards.
	changedPlan := map[string]any{"delivery_id": id, "state": "sent", "confirmed_bubbles": 2, "planned_bubbles": 2}
	if code := postAstrBotAck(t, server, secret, id, changedPlan); code != http.StatusConflict {
		t.Fatalf("changing the planned total or lowering confirmed: HTTP %d, want 409", code)
	}
}
