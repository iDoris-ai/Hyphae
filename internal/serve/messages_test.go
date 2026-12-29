package serve

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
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
		{name: "unknown identity, other_error like the CLI", method: "GET", path: "/v1/inbox?identity=nobody", status: 500, want: `"other_error"`},
		{name: "limit 0", method: "GET", path: "/v1/inbox?limit=0", status: 400, want: `limit must be an integer from 1 to 200`},
		{name: "limit 201", method: "GET", path: "/v1/inbox?limit=201", status: 400, want: `"user_error"`},
		{name: "after negative", method: "GET", path: "/v1/inbox?after=-1", status: 400, want: `after must be`},
		{name: "after text", method: "GET", path: "/v1/inbox?after=x", status: 400, want: `after must be`},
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
		{name: "unknown identity, other_error like the CLI", method: "GET", path: "/v1/history/conversation?with=bob&identity=zed", status: 500, want: `identity 'zed' not found`},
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
