package serve

import (
	"strings"
	"sync"
	"testing"
)

var noGroup = strings.Repeat("ab", 16) // well formed, never created

func TestGroupReadEndpoints(t *testing.T) {
	g := "/v1/groups/" + noGroup
	runCases(t, []apiCase{
		{name: "list", method: "GET", path: "/v1/groups", status: 200, want: `{"ok":true,"data":{"groups":[]}}`},
		{name: "list as alice", method: "GET", path: "/v1/groups?identity=alice", status: 200, want: `{"groups":[]}`},
		{name: "list while locked", method: "GET", path: "/v1/groups", locked: true, status: 200, want: `{"groups":[]}`},
		{name: "unknown identity", method: "GET", path: "/v1/groups?identity=zed", status: 400, want: `"error":"user_error"`},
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
