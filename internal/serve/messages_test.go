package serve

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/relay"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
	"github.com/iDoris-ai/hyphae/internal/storage"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// messageHandler is contactHandler plus three messages from bob to alice and
// one from alice to bob, in the data directory's own SQLite store.
func messageHandler(t *testing.T) (*handler, *vault, string) {
	t.Helper()
	h, v := contactHandler(t)
	messaging.ResetStoreForTest()
	t.Cleanup(messaging.ResetStoreForTest)
	ks, err := identity.LoadKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	alice := ks.Identities["alice"].Npub
	store, err := messaging.GetStore()
	if err != nil {
		t.Fatal(err)
	}
	msgs := []types.StoredMessage{
		{ID: "m1", SenderNpub: bobNpub, RecipientNpub: alice, Plaintext: "one", CreatedAt: 30, IsIncoming: true},
		{ID: "m2", SenderNpub: alice, RecipientNpub: bobNpub, Plaintext: "out", CreatedAt: 31},
		{ID: "m3", SenderNpub: bobNpub, RecipientNpub: alice, Plaintext: "two", CreatedAt: 20, IsIncoming: true},
		{ID: "m4", SenderNpub: bobNpub, RecipientNpub: alice, Plaintext: "three", CreatedAt: 10, IsIncoming: true},
	}
	for i := range msgs {
		if err := store.StoreMessage(&msgs[i]); err != nil {
			t.Fatal(err)
		}
	}
	return h, v, alice
}

func runMessageCases(t *testing.T, cases []apiCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, v, _ := messageHandler(t)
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

func TestInboxEndpoint(t *testing.T) {
	runMessageCases(t, []apiCase{
		{name: "ok", method: "GET", path: "/v1/inbox", status: 200, want: `"seq":1,"id":"m1"`},
		{name: "readable while locked", method: "GET", path: "/v1/inbox?limit=1", locked: true, status: 200, want: `"next_after":1}`},
		{name: "unknown identity", method: "GET", path: "/v1/inbox?identity=nobody", status: 404, want: `{"ok":false,"error":"identity_not_found","message":"identity 'nobody' not found"}`},
		{name: "limit 0", method: "GET", path: "/v1/inbox?limit=0", status: 400, want: `limit must be an integer from 1 to 200`},
		{name: "limit 201", method: "GET", path: "/v1/inbox?limit=201", status: 400, want: `"user_error"`},
		{name: "after negative", method: "GET", path: "/v1/inbox?after=-1", status: 400, want: `after must be`},
		{name: "after text", method: "GET", path: "/v1/inbox?after=x", status: 400, want: `after must be`},
		{name: "order invalid", method: "GET", path: "/v1/inbox?order=newest", status: 400, want: `order must be asc or desc`},
		{name: "order case", method: "GET", path: "/v1/inbox?order=DESC", status: 400, want: `"user_error"`},
		{name: "before 0", method: "GET", path: "/v1/inbox?before=0", status: 400, want: `before must be an integer from 1`},
		{name: "before text", method: "GET", path: "/v1/inbox?order=desc&before=x", status: 400, want: `before must be`},
		{name: "no bearer", method: "GET", path: "/v1/inbox", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "POST", path: "/v1/inbox", status: 405, want: `"user_error"`},
	})

	h, _, alice := messageHandler(t)
	var page struct {
		Data struct {
			Messages  []storage.SeqMessage
			NextAfter int64 `json:"next_after"`
		}
	}
	get := func(path string) {
		t.Helper()
		code, body := call(t, h, "GET", path, "", "", "")
		page.Data.Messages = nil
		if code != 200 || json.Unmarshal([]byte(body), &page) != nil {
			t.Fatalf("%s = %d %s", path, code, body)
		}
	}
	// Arrival order, not created_at; only messages to alice; paging by after.
	get("/v1/inbox?limit=2")
	if len(page.Data.Messages) != 2 || page.Data.Messages[0].ID != "m1" || page.Data.Messages[1].ID != "m3" || page.Data.NextAfter != page.Data.Messages[1].Seq {
		t.Fatalf("first page: %+v", page.Data)
	}
	get(fmt.Sprintf("/v1/inbox?after=%d&identity=alice", page.Data.NextAfter))
	if len(page.Data.Messages) != 1 || page.Data.Messages[0].ID != "m4" || page.Data.Messages[0].RecipientNpub != alice {
		t.Fatalf("second page: %+v", page.Data)
	}
	last := page.Data.NextAfter
	get(fmt.Sprintf("/v1/inbox?after=%d", last))
	if len(page.Data.Messages) != 0 || page.Data.NextAfter != last {
		t.Fatalf("empty page: %+v", page.Data)
	}
	if _, body := call(t, h, "GET", fmt.Sprintf("/v1/inbox?after=%d", last), "", "", ""); body != fmt.Sprintf(`{"ok":true,"data":{"messages":[],"next_after":%d}}`, last) {
		t.Fatalf("empty page body: %s", body)
	}
}

func TestConversationEndpoint(t *testing.T) {
	runMessageCases(t, []apiCase{
		{name: "ok", method: "GET", path: "/v1/history/conversation?with=bob", status: 200, want: `{"ok":true,"data":[{"id":"m2"`},
		{name: "readable while locked", method: "GET", path: "/v1/history/conversation?with=bob&limit=1", locked: true, status: 200, want: `"id":"m2"`},
		{name: "npub", method: "GET", path: "/v1/history/conversation?with=" + bobNpub, status: 200, want: `"id":"m2"`},
		{name: "with missing", method: "GET", path: "/v1/history/conversation", status: 400, want: `with is required`},
		{name: "unknown contact", method: "GET", path: "/v1/history/conversation?with=zed", status: 400, want: `not a known nickname`},
		{name: "unknown identity", method: "GET", path: "/v1/history/conversation?with=bob&identity=zed", status: 404, want: `"error":"identity_not_found","message":"identity 'zed' not found"`},
		{name: "limit", method: "GET", path: "/v1/history/conversation?with=bob&limit=0", status: 400, want: `limit must be`},
		{name: "no bearer", method: "GET", path: "/v1/history/conversation?with=bob", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "DELETE", path: "/v1/history/conversation", status: 405, want: `"user_error"`},
	})

	h, _, _ := messageHandler(t)
	ks, _ := identity.LoadKeyStore()
	want, err := messaging.ConversationData(ks, "", "bob", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, body := call(t, h, "GET", "/v1/history/conversation?with=bob&limit=2", "", "", ""); body != cliData(t, want) {
		t.Fatalf("shape differs from the CLI: %s", body)
	}
}

// useRelay points the data directory at an in-process relay.
func useRelay(t *testing.T) string {
	t.Helper()
	handler, cleanup, err := relay.New(relay.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(func() { srv.Close(); cleanup() })
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	r, err := relayconfig.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Set([]string{url}); err != nil {
		t.Fatal(err)
	}
	return url
}

func TestSendEndpoint(t *testing.T) {
	const ct = "application/json"
	runMessageCases(t, []apiCase{
		{name: "locked", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":"bob","content":"hi"}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "content type", method: "POST", path: "/v1/messages", body: `{"to":"bob","content":"hi"}`, status: 415, want: `"user_error"`},
		{name: "unknown field", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":"bob","content":"hi","from":"alice"}`, status: 400, want: `"user_error"`},
		{name: "no recipient", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":" ","content":"hi"}`, status: 400, want: `recipient is required`},
		{name: "no content", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":"bob"}`, status: 400, want: `message content is required`},
		{name: "unknown sender", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":"bob","content":"hi","identity":"zed"}`, status: 404, want: `"error":"identity_not_found","message":"sender not found: identity 'zed' not found"`},
		{name: "unknown recipient", method: "POST", path: "/v1/messages", ctype: ct, body: `{"to":"zed","content":"hi"}`, status: 400, want: `not a known nickname`},
		{name: "no bearer", method: "POST", path: "/v1/messages", ctype: ct, auth: "-", body: `{}`, status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: "/v1/messages", status: 405, want: `"user_error"`},
	})

	for _, encrypt := range []string{``, `,"encrypt":false`} {
		h, _, alice := messageHandler(t)
		url := useRelay(t)
		code, body := call(t, h, "POST", "/v1/messages", ct, "", `{"to":"bob","content":"hello bob","identity":"alice"`+encrypt+`}`)
		if code != 200 {
			t.Fatalf("send = %d %s", code, body)
		}
		var env struct {
			Data map[string]any
		}
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatal(err)
		}
		d := env.Data
		if d["from"] != "alice" || d["to"] != "bob" || d["encrypted"] != (encrypt == "") || d["published_to"] != 1.0 || d["relay_count"] != 1.0 ||
			d["queued_for_retry"] != false || d["history_stored"] != true || len(d) != 11 {
			t.Fatalf("result: %s", body)
		}
		if relays := d["relays"].([]any); relays[0].(map[string]any)["url"] != url {
			t.Fatalf("relays: %v", relays)
		}
		got, err := messaging.ConversationData(mustKeystore(t), "alice", "bob", 10)
		if err != nil || got[0].ID != d["event_id"] || got[0].Plaintext != "hello bob" || got[0].SenderNpub != alice {
			t.Fatalf("history: %v %+v", err, got)
		}
	}
}

func mustKeystore(t *testing.T) *types.KeyStore {
	t.Helper()
	ks, err := identity.LoadKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	return ks
}

// Paging by order and before over alice's inbox, seqs 1 (m1), 3 (m3), 4 (m4):
// the default stays after/ascending; desc gives the newest first; before
// bounds the window from above; next_after is the highest seq returned.
func TestInboxPaging(t *testing.T) {
	h, _, _ := messageHandler(t)
	for _, c := range []struct {
		query string
		ids   string
		next  int64
	}{
		{"", "m1 m3 m4", 4},
		{"?order=asc", "m1 m3 m4", 4},
		{"?limit=2", "m1 m3", 3},
		{"?order=desc", "m4 m3 m1", 4},
		{"?order=desc&limit=2", "m4 m3", 4},
		{"?order=desc&limit=2&before=3", "m1", 1},
		{"?order=desc&before=4", "m3 m1", 3},
		{"?order=desc&before=1", "", 0},
		{"?order=desc&after=1", "m4 m3", 4},
		{"?order=desc&after=1&before=4", "m3", 3},
		{"?order=desc&after=4", "", 4},
		{"?before=4&limit=1", "m1", 1},
		{"?after=1&before=4", "m3", 3},
		{"?after=3&before=3", "", 3},
	} {
		var page struct {
			Data struct {
				Messages  []storage.SeqMessage
				NextAfter int64 `json:"next_after"`
			}
		}
		code, body := call(t, h, "GET", "/v1/inbox"+c.query, "", "", "")
		if code != 200 || json.Unmarshal([]byte(body), &page) != nil {
			t.Fatalf("%s = %d %s", c.query, code, body)
		}
		ids := make([]string, len(page.Data.Messages))
		for i, m := range page.Data.Messages {
			ids[i] = m.ID
		}
		if strings.Join(ids, " ") != c.ids || page.Data.NextAfter != c.next {
			t.Errorf("%q: got %v next_after %d; want %q next_after %d", c.query, ids, page.Data.NextAfter, c.ids, c.next)
		}
	}
}

// With no identity given and no default identity, the reads answer 409
// no_identity instead of the CLI's other_error for an empty nickname.
func TestNoDefaultIdentity(t *testing.T) {
	useDataDir(t)
	h := newHandler(4321, "s3cret", "dev", newVault(newFakeKeychain(), "acct"))
	for _, path := range []string{"/v1/inbox", "/v1/history/conversation?with=bob"} {
		code, body := call(t, h, "GET", path, "", "", "")
		if code != 409 || body != `{"ok":false,"error":"no_identity","message":"no default identity; create one first"}` {
			t.Errorf("%s = %d %s", path, code, body)
		}
	}
	if code, body := call(t, h, "GET", "/v1/inbox?identity=zed", "", "", ""); code != 404 || !strings.Contains(body, `"identity_not_found"`) {
		t.Errorf("named = %d %s", code, body)
	}
}
