package serve

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

var noGroup = strings.Repeat("ab", 16) // well formed, never created

func TestGroupReadEndpoints(t *testing.T) {
	g := "/v1/groups/" + noGroup
	runCases(t, []apiCase{
		{name: "list", method: "GET", path: "/v1/groups", status: 200, want: `{"ok":true,"data":{"groups":[]}}`},
		{name: "list as alice", method: "GET", path: "/v1/groups?identity=alice", status: 200, want: `{"groups":[]}`},
		{name: "list while locked", method: "GET", path: "/v1/groups", locked: true, status: 200, want: `{"groups":[]}`},
		{name: "unknown identity", method: "GET", path: "/v1/groups?identity=zed", status: 404, want: `{"ok":false,"error":"identity_not_found","message":"identity 'zed' not found"}`},
		{name: "no bearer", method: "GET", path: "/v1/groups", auth: "-", status: 401, want: `"auth_error"`},
		{name: "list method", method: "DELETE", path: "/v1/groups", status: 405, want: `"user_error"`},

		{name: "members unknown group", method: "GET", path: g + "/members", status: 400, want: `"error":"user_error"`},
		{name: "members locked", method: "GET", path: g + "/members", locked: true, status: 400, want: `"error":"user_error"`},
		{name: "members bad id", method: "GET", path: "/v1/groups/x/members", status: 400, want: `"message":"invalid group ID"`},
		{name: "members method", method: "POST", path: g + "/members", status: 405, want: `"user_error"`},

		{name: "invites unknown group", method: "GET", path: g + "/invites", status: 400, want: `"error":"user_error"`},
		{name: "invites bad id", method: "GET", path: "/v1/groups/X" + noGroup[1:] + "/invites", status: 400, want: `"invalid group ID"`},
		{name: "invites no bearer", method: "GET", path: g + "/invites", auth: "-", status: 401, want: `"auth_error"`},

		{name: "history unknown group", method: "GET", path: g + "/history", status: 400, want: `"error":"user_error"`},
		{name: "history limit text", method: "GET", path: g + "/history?limit=ten", status: 400, want: `"message":"limit must be an integer"`},
		{name: "history limit too big", method: "GET", path: g + "/history?limit=201", status: 400, want: `"message":"limit must be at most 200"`},
		{name: "history limit zero", method: "GET", path: g + "/history?limit=0", status: 400, want: `"message":"--limit must be at least 1, got 0"`},
		{name: "history method", method: "PUT", path: g + "/history", status: 405, want: `"user_error"`},

		{name: "status no logical id", method: "GET", path: g + "/status", status: 400, want: `"message":"invalid logical message ID"`},
		{name: "status unknown logical id", method: "GET", path: g + "/status?logical_id=" + noGroup, status: 400, want: `"message":"logical id ` + noGroup + ` not found in group ` + noGroup + `"`},
		{name: "status bad group", method: "GET", path: "/v1/groups/x/status?logical_id=" + noGroup, status: 400, want: `"invalid group ID"`},
		{name: "status no bearer", method: "GET", path: g + "/status", auth: "-", status: 401, want: `"auth_error"`},
	})
}

// Reads hold no lock: each opens its own keystore copy and database handle.
func TestGroupReadsConcurrent(t *testing.T) {
	h, _ := unlockedHandler(t)
	var wg sync.WaitGroup
	errs := make(chan string, 16)
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := "/v1/groups"
			if i%2 == 1 {
				path = "/v1/groups/" + noGroup + "/members"
			}
			if code, body := call(t, h, "GET", path, "", "", ""); code != 200 && code != 400 {
				errs <- body
			}
		}()
	}
	wg.Wait()
	close(errs)
	for body := range errs {
		t.Error(body)
	}
}

func TestGroupWriteEndpointErrors(t *testing.T) {
	const js = "application/json"
	g := "/v1/groups/" + noGroup
	runCases(t, []apiCase{
		{name: "create no ctype", method: "POST", path: "/v1/groups", body: `{"name":"t","invitees":["` + bobNpub + `"]}`, status: 415, want: `"user_error"`},
		{name: "create unknown field", method: "POST", path: "/v1/groups", ctype: js, body: `{"name":"t","invitee":["` + bobNpub + `"]}`, status: 400, want: `only the documented fields`},
		{name: "create no invitees", method: "POST", path: "/v1/groups", ctype: js, body: `{"name":"t"}`, status: 400, want: `"message":"name and at least one invitee are required"`},
		{name: "create no name", method: "POST", path: "/v1/groups", ctype: js, body: `{"invitees":["` + bobNpub + `"]}`, status: 400, want: `at least one invitee`},
		{name: "create locked", method: "POST", path: "/v1/groups", ctype: js, body: `{"name":"t","invitees":["` + bobNpub + `"]}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "create no bearer", method: "POST", path: "/v1/groups", ctype: js, auth: "-", body: `{}`, status: 401, want: `"auth_error"`},
		{name: "create unknown identity", method: "POST", path: "/v1/groups", ctype: js, body: `{"name":"t","invitees":["` + bobNpub + `"],"identity":"zed"}`, status: 404, want: `"identity_not_found"`},

		{name: "send no body", method: "POST", path: g + "/messages", ctype: js, body: `{}`, status: 400, want: `"message":"body is required"`},
		{name: "send zero retries", method: "POST", path: g + "/messages", ctype: js, body: `{"body":"hi","max_retries":0}`, status: 400, want: `"message":"max_retries must be at least 1"`},
		{name: "send unknown group", method: "POST", path: g + "/messages", ctype: js, body: `{"body":"hi"}`, status: 400, want: `"error":"user_error"`},
		{name: "send bad group", method: "POST", path: "/v1/groups/x/messages", ctype: js, body: `{"body":"hi"}`, status: 400, want: `"invalid group ID"`},
		{name: "send bad logical id", method: "POST", path: g + "/messages", ctype: js, body: `{"body":"hi","logical_id":"x"}`, status: 400, want: `"invalid logical message ID"`},
		{name: "send locked", method: "POST", path: g + "/messages", ctype: js, body: `{"body":"hi"}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "send method", method: "GET", path: g + "/messages", status: 405, want: `"user_error"`},
		{name: "send no ctype", method: "POST", path: g + "/messages", body: `{"body":"hi"}`, status: 415, want: `"user_error"`},

		{name: "retry no logical id", method: "POST", path: g + "/retry", ctype: js, body: `{}`, status: 400, want: `"invalid logical message ID"`},
		{name: "retry unknown logical id", method: "POST", path: g + "/retry", ctype: js, body: `{"logical_id":"` + noGroup + `"}`, status: 400, want: `not found in group`},
		{name: "retry locked", method: "POST", path: g + "/retry", ctype: js, body: `{}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "retry method", method: "GET", path: g + "/retry", status: 405, want: `"user_error"`},

		{name: "accept unknown invite", method: "POST", path: "/v1/invites/" + noGroup + "/accept", ctype: js, body: `{}`, status: 400, want: `"error":"user_error"`},
		{name: "accept empty body", method: "POST", path: "/v1/invites/" + noGroup + "/accept", ctype: js, status: 400, want: `only the documented fields`},
		{name: "accept no ctype", method: "POST", path: "/v1/invites/" + noGroup + "/accept", body: `{}`, status: 415, want: `"user_error"`},
		{name: "accept locked", method: "POST", path: "/v1/invites/" + noGroup + "/accept", ctype: js, body: `{}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "accept method", method: "GET", path: "/v1/invites/" + noGroup + "/accept", status: 405, want: `"user_error"`},
	})
}

// A whole group life cycle through serve: alice creates, bob (same keystore)
// accepts, alice sends and retries; the reads then show the result.
func TestGroupWriteEndpoints(t *testing.T) {
	const js = "application/json"
	h, _ := unlockedHandler(t)
	ks, _ := identity.LoadKeyStore()
	bob, err := identity.CreateIdentityWithPassword(ks, "bob", "pw")
	if err != nil {
		t.Fatal(err)
	}
	data := func(method, path, body string, dst any) {
		t.Helper()
		code, out := call(t, h, method, path, js, "", body)
		var env struct {
			OK   bool
			Data json.RawMessage
		}
		if err := json.Unmarshal([]byte(out), &env); code != 200 || err != nil || !env.OK {
			t.Fatalf("%s %s = %d %s", method, path, code, out)
		}
		if err := json.Unmarshal(env.Data, dst); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	var created struct {
		GroupID string `json:"group_id"`
	}
	data("POST", "/v1/groups", `{"name":"team","invitees":["`+bob.Npub+`"],"identity":"alice"}`, &created)
	g := "/v1/groups/" + created.GroupID
	var invites struct {
		Invites []struct {
			InviteID string `json:"invite_id"`
		}
	}
	data("GET", g+"/invites", "", &invites)
	if len(invites.Invites) != 1 {
		t.Fatalf("invites: %+v", invites)
	}
	var accepted struct {
		GroupID string `json:"group_id"`
		State   string
	}
	data("POST", "/v1/invites/"+invites.Invites[0].InviteID+"/accept", `{"identity":"bob"}`, &accepted)
	if accepted.GroupID != created.GroupID || accepted.State != "active" {
		t.Fatalf("accept: %+v", accepted)
	}
	var sent struct {
		LogicalID string `json:"logical_id"`
		Queued    int
	}
	data("POST", g+"/messages", `{"body":"hi","logical_id":"`+noGroup+`","max_retries":3}`, &sent)
	if sent.LogicalID != noGroup || sent.Queued != 1 {
		t.Fatalf("send: %+v", sent)
	}
	data("POST", g+"/messages", `{"body":"again"}`, &sent)
	if sent.LogicalID == noGroup || len(sent.LogicalID) != 32 {
		t.Fatalf("generated logical id: %+v", sent)
	}
	// A failed recipient (the test hook fails bob's only attempt) makes a
	// partial fanout: 500 other_error with the report, like the CLI.
	failed := strings.Repeat("cd", 16)
	t.Setenv("HYPHAE_FAIL_GROUP_RECIPIENT", bob.Npub)
	code, out := call(t, h, "POST", g+"/messages", js, "", `{"body":"lost","logical_id":"`+failed+`","max_retries":1}`)
	if code != 500 || !strings.Contains(out, `"error":"other_error"`) || !strings.Contains(out, `"data":{"group_id"`) || !strings.Contains(out, `"failed":1`) {
		t.Fatalf("partial send: %d %s", code, out)
	}
	t.Setenv("HYPHAE_FAIL_GROUP_RECIPIENT", "")
	var retried struct {
		LogicalID string `json:"logical_id"`
		Queued    int
		Failed    int
	}
	data("POST", g+"/retry", `{"logical_id":"`+failed+`","recipient":"`+bob.Npub+`"}`, &retried)
	if retried.LogicalID != failed || retried.Queued != 1 || retried.Failed != 0 {
		t.Fatalf("retry: %+v", retried)
	}
	// Like the CLI, nothing left to requeue is other_error.
	if code, out := call(t, h, "POST", g+"/retry", js, "", `{"logical_id":"`+failed+`"}`); code != 500 || !strings.Contains(out, "no failed recipients") {
		t.Fatalf("retry again: %d %s", code, out)
	}
	if code, out := call(t, h, "GET", g+"/history?identity=alice", "", "", ""); code != 200 || !strings.Contains(out, `"plaintext":"again"`) {
		t.Fatalf("history: %d %s", code, out)
	}
	if code, out := call(t, h, "GET", g+"/status?logical_id="+noGroup, "", "", ""); code != 200 || !strings.Contains(out, `"queued":1`) {
		t.Fatalf("status: %d %s", code, out)
	}
}

// With no identity given and no default identity, group reads and writes
// answer 409 no_identity, like the message endpoints.
func TestGroupNoDefaultIdentity(t *testing.T) {
	h, _ := unlockedHandler(t)
	ks, err := identity.LoadKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	ks.DefaultIdentity = ""
	if err := identity.SaveKeyStore(ks); err != nil {
		t.Fatal(err)
	}
	const want = `{"ok":false,"error":"no_identity","message":"no default identity; create one first"}`
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/groups", ""},
		{"GET", "/v1/groups/" + noGroup + "/history", ""},
		{"POST", "/v1/groups", `{"name":"t","invitees":["` + bobNpub + `"]}`},
		{"POST", "/v1/groups/" + noGroup + "/messages", `{"body":"hi"}`},
		{"POST", "/v1/messages", `{"to":"` + bobNpub + `","content":"hi"}`},
	} {
		if code, body := call(t, h, c.method, c.path, "application/json", "", c.body); code != 409 || body != want {
			t.Errorf("%s %s = %d %s", c.method, c.path, code, body)
		}
	}
}
