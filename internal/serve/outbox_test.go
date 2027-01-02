package serve

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// outboxHandler is unlockedHandler plus three DM outbox entries: one pending,
// one failed and one pending with five retries.
func outboxHandler(t *testing.T) (*handler, *vault) {
	t.Helper()
	h, v := unlockedHandler(t)
	now := time.Now().Unix()
	entry := func(id, status string, retries int) types.OutboxEntry {
		return types.OutboxEntry{ID: strings.Repeat(id, 64), EventJSON: "{}", RecipientNpub: bobNpub, Status: status,
			RetryCount: retries, MaxRetries: 10, CreatedAt: now}
	}
	if err := messaging.SaveOutbox(&types.Outbox{Entries: []types.OutboxEntry{
		entry("a", "pending", 0), entry("b", "failed", 10), entry("c", "pending", 5),
	}}); err != nil {
		t.Fatal(err)
	}
	return h, v
}

func runOutboxCases(t *testing.T, cases []apiCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, v := outboxHandler(t)
			if c.locked {
				v.mu.Lock()
				v.ks, v.password = nil, ""
				v.mu.Unlock()
			}
			code, body := call(t, h, c.method, c.path, c.ctype, c.auth, c.body)
			if code != c.status || !strings.Contains(body, c.want) {
				t.Fatalf("%s %s = %d %s; want %d containing %s", c.method, c.path, code, body, c.status, c.want)
			}
		})
	}
}

func TestOutboxListEndpoint(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	runOutboxCases(t, []apiCase{
		{name: "all", method: "GET", path: "/v1/outbox", status: 200, want: `{"ok":true,"data":[{"id":"` + a + `"`},
		{name: "failed only", method: "GET", path: "/v1/outbox?failed_only=true", status: 200, want: `{"ok":true,"data":[{"id":"` + b + `"`},
		{name: "while locked", method: "GET", path: "/v1/outbox", locked: true, status: 200, want: `"status":"pending"`},
		{name: "bad bool", method: "GET", path: "/v1/outbox?failed_only=maybe", status: 400, want: `failed_only must be true or false`},
		{name: "no bearer", method: "GET", path: "/v1/outbox", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "PUT", path: "/v1/outbox", status: 405, want: `"user_error"`},
	})
	h, _ := outboxHandler(t)
	for _, failedOnly := range []bool{false, true} {
		path := map[bool]string{false: "/v1/outbox", true: "/v1/outbox?failed_only=1"}[failedOnly]
		want, err := messaging.OutboxListData(failedOnly)
		if err != nil {
			t.Fatal(err)
		}
		if _, body := call(t, h, "GET", path, "", "", ""); body != cliData(t, want) {
			t.Fatalf("shape differs from the CLI: %s", body)
		}
	}
	if _, body := call(t, h, "GET", "/v1/outbox?failed_only=true", "", "", ""); strings.Contains(body, `"id":"`+a+`"`) {
		t.Fatalf("pending entry listed as failed: %s", body)
	}
}

func TestOutboxClearEndpoint(t *testing.T) {
	runOutboxCases(t, []apiCase{
		{name: "default threshold", method: "DELETE", path: "/v1/outbox?failed=true", status: 200, want: `{"ok":true,"data":{"remaining":1,"removed":2}}`},
		{name: "higher threshold", method: "DELETE", path: "/v1/outbox?failed=true&min_failures=6", status: 200, want: `{"remaining":2,"removed":1}`},
		{name: "while locked", method: "DELETE", path: "/v1/outbox?failed=true", locked: true, status: 200, want: `"removed":2`},
		{name: "failed missing", method: "DELETE", path: "/v1/outbox", status: 400, want: `failed=true is required`},
		{name: "failed false", method: "DELETE", path: "/v1/outbox?failed=false", status: 400, want: `failed=true is required`},
		{name: "min 0", method: "DELETE", path: "/v1/outbox?failed=true&min_failures=0", status: 400, want: `min_failures must be`},
		{name: "min text", method: "DELETE", path: "/v1/outbox?failed=true&min_failures=x", status: 400, want: `min_failures must be`},
		{name: "no bearer", method: "DELETE", path: "/v1/outbox?failed=true", auth: "-", status: 401, want: `"auth_error"`},
	})
	h, _ := outboxHandler(t)
	call(t, h, "DELETE", "/v1/outbox?failed=true", "", "", "")
	if _, body := call(t, h, "DELETE", "/v1/outbox?failed=true", "", "", ""); body != `{"ok":true,"data":{"remaining":1,"removed":0}}` {
		t.Fatalf("second clear: %s", body)
	}
}

func TestOutboxRetryEndpoint(t *testing.T) {
	runOutboxCases(t, []apiCase{
		{name: "no such entry", method: "POST", path: "/v1/outbox/" + strings.Repeat("d", 64) + "/retry", status: 400, want: `no outbox entry with id`},
		{name: "no bearer", method: "POST", path: "/v1/outbox/x/retry", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: "/v1/outbox/x/retry", status: 405, want: `"user_error"`},
	})

	h, v, _ := messageHandler(t)
	sk, err := identity.GetSecretKey(v.ks, "alice")
	if err != nil {
		t.Fatal(err)
	}
	event, err := messaging.BuildAgentMessageEvent(sk, bobPK, "queued", nostr.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := messaging.AddToOutbox(nil, event, bobNpub, nil); err != nil {
		t.Fatal(err)
	}
	path := "/v1/outbox/" + event.ID.Hex() + "/retry"

	req := httptest.NewRequest("POST", path, nil)
	req.Host, req.Header["Authorization"], req.Header["Origin"] = "127.0.0.1:4321", []string{"Bearer s3cret"}, []string{"https://evil.example"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "browser") {
		t.Fatalf("browser request: %d %s", rec.Code, rec.Body)
	}

	// The entry has no relays of its own, so the configured one is used.
	useRelay(t)
	code, body := call(t, h, "POST", path, "", "", "")
	want := fmt.Sprintf(`{"ok":true,"data":{"event_id":%q,"attempted":true,"sent":true,"queued":false,"marked_failed":false,"history_stored":true,"superseded":false,"queue_state_unknown":false}}`, event.ID.Hex())
	if code != 200 || body != want {
		t.Fatalf("retry = %d %s", code, body)
	}
	if code, body := call(t, h, "POST", path, "", "", ""); code != 400 || !strings.Contains(body, "no outbox entry") {
		t.Fatalf("second retry = %d %s", code, body)
	}
}
