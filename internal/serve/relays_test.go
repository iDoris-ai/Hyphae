package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/contract"
	"github.com/iDoris-ai/hyphae/internal/nostr"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
)

func TestRelayListAndSetEndpoints(t *testing.T) {
	const js = "application/json"
	runCases(t, []apiCase{
		{name: "list default", method: "GET", path: "/v1/relays", status: 200, want: `{"ok":true,"data":{"relays":["`},
		{name: "list while locked", method: "GET", path: "/v1/relays", locked: true, status: 200, want: `"source":"`},
		{name: "list no bearer", method: "GET", path: "/v1/relays", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "POST", path: "/v1/relays", ctype: js, body: `{}`, status: 405, want: `"user_error"`},
		{name: "set", method: "PUT", path: "/v1/relays", ctype: js, body: `{"relays":["wss://one.example","ws://two.example"]}`, status: 200, want: `{"ok":true,"data":{"relays":["wss://one.example","ws://two.example"],"source":"config"}}`},
		{name: "set while locked", method: "PUT", path: "/v1/relays", ctype: js, body: `{"relays":["wss://one.example"]}`, locked: true, status: 200, want: `"source":"config"`},
		{name: "set empty", method: "PUT", path: "/v1/relays", ctype: js, body: `{"relays":[]}`, status: 400, want: `"error":"user_error","message":"at least one relay is required"`},
		{name: "set missing", method: "PUT", path: "/v1/relays", ctype: js, body: `{}`, status: 400, want: `"at least one relay is required"`},
		{name: "set bad url", method: "PUT", path: "/v1/relays", ctype: js, body: `{"relays":["https://x.example"]}`, status: 400, want: `"user_error"`},
		{name: "set unknown field", method: "PUT", path: "/v1/relays", ctype: js, body: `{"relays":["wss://a.example"],"x":1}`, status: 400, want: `"user_error"`},
		{name: "set wrong content type", method: "PUT", path: "/v1/relays", ctype: "text/plain", body: `{"relays":["wss://a.example"]}`, status: 415, want: `"user_error"`},
		{name: "set no bearer", method: "PUT", path: "/v1/relays", ctype: js, auth: "-", body: `{"relays":["wss://a.example"]}`, status: 401, want: `"auth_error"`},
	})
	h, _ := unlockedHandler(t)
	want, err := nostr.RelayListData()
	if err != nil {
		t.Fatal(err)
	}
	if _, body := call(t, h, "GET", "/v1/relays", "", "", ""); body != cliData(t, want) {
		t.Fatalf("default list differs from the CLI: %s", body)
	}
	if code, body := call(t, h, "PUT", "/v1/relays", js, "", `{"relays":["wss://one.example"]}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if _, body := call(t, h, "GET", "/v1/relays", "", "", ""); body != cliData(t, relayconfig.Resolution{Relays: []string{"wss://one.example"}, Source: "config"}) {
		t.Fatalf("list after set: %s", body)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("DELETE", "/v1/relays", nil)
	req.Host, req.Header["Authorization"] = "127.0.0.1:4321", []string{"Bearer s3cret"}
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Allow") != "GET, PUT" {
		t.Fatalf("Allow = %q", rec.Header().Get("Allow"))
	}
}

func TestRelayInfoEndpoint(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_, _, _ = conn.Read(context.Background())
	}))
	defer relay.Close()
	url := "ws" + strings.TrimPrefix(relay.URL, "http")
	const closed = "ws://127.0.0.1:1" // nothing listens on port 1
	runCases(t, []apiCase{
		{name: "ok", method: "GET", path: "/v1/relays/info?timeout=2&url=" + url, status: 200, want: `{"ok":true,"data":{"connected":true,"url":"` + url + `"}}`},
		{name: "default timeout", method: "GET", path: "/v1/relays/info?url=" + url, status: 200, want: `"connected":true`},
		{name: "unreachable", method: "GET", path: "/v1/relays/info?timeout=2&url=" + closed, status: 502, want: `"error":"network_error","message":"failed to connect`},
		{name: "bad url", method: "GET", path: "/v1/relays/info?url=http://x.example", status: 400, want: `"user_error"`},
		{name: "max timeout", method: "GET", path: "/v1/relays/info?timeout=25&url=" + url, status: 200, want: `"connected":true`},
		{name: "zero timeout", method: "GET", path: "/v1/relays/info?timeout=0&url=" + url, status: 400, want: `"timeout must be 1 to 25 seconds"`},
		{name: "timeout over the write deadline", method: "GET", path: "/v1/relays/info?timeout=26&url=" + url, status: 400, want: `"user_error"`},
		{name: "timeout not a number", method: "GET", path: "/v1/relays/info?timeout=5s&url=" + url, status: 400, want: `"user_error"`},
		{name: "no bearer", method: "GET", path: "/v1/relays/info?url=" + url, auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "POST", path: "/v1/relays/info", status: 405, want: `"user_error"`},
	})
	// No url probes the first configured relay, like `relay info` with no argument.
	h, _ := unlockedHandler(t)
	if code, body := call(t, h, "PUT", "/v1/relays", "application/json", "", `{"relays":["`+url+`"]}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := call(t, h, "GET", "/v1/relays/info?timeout=2", "", "", ""); code != 200 || !strings.Contains(body, `"url":"`+url+`"`) {
		t.Fatalf("%d %s", code, body)
	}
}

func TestContractEndpoint(t *testing.T) {
	h, _ := unlockedHandler(t)
	h.root = &cli.Command{Name: "hyphae", Version: "test-1", Commands: []*cli.Command{contract.Cmd, nostr.RelayCmd}}
	code, body := call(t, h, "GET", "/v1/contract", "", "", "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var got struct {
		OK   bool
		Data map[string]any
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || !got.OK {
		t.Fatalf("%v %s", err, body)
	}
	var want map[string]any
	b, _ := json.Marshal(contract.Build(h.root))
	_ = json.Unmarshal(b, &want)
	eps := got.Data["endpoints"]
	delete(got.Data, "endpoints")
	if !reflect.DeepEqual(got.Data, want) {
		t.Fatalf("contract data differs from `hyphae contract`:\n%v\n%v", got.Data, want)
	}
	if want["contract_version"] != "1.6" || !slices.Contains(want["provides"].([]any), any("message-in")) {
		t.Fatalf("version/provides: %v %v", want["contract_version"], want["provides"])
	}
	var list []string
	for _, e := range eps.([]any) {
		m := e.(map[string]any)
		list = append(list, m["method"].(string)+" "+m["path"].(string))
	}
	wantList := []string{
		"GET /health", "DELETE /v1/contacts/{name}", "PATCH /v1/contacts/{name}", "GET /v1/contacts", "POST /v1/contacts",
		"GET /v1/contract", "GET /v1/identities", "POST /v1/identities", "POST /v1/identities/default",
		"POST /v1/identities/import", "POST /v1/identities/import-legacy", "POST /v1/identities/{nickname}/export",
		"GET /v1/relays", "PUT /v1/relays", "GET /v1/relays/info", "POST /v1/unlock",
		"GET /v1/inbox", "GET /v1/history/conversation", "POST /v1/messages",
		"GET /v1/outbox", "DELETE /v1/outbox", "POST /v1/outbox/{event_id}/retry",
		"GET /v1/groups", "GET /v1/groups/{id}/history", "GET /v1/groups/{id}/invites", "GET /v1/groups/{id}/members", "GET /v1/groups/{id}/status",
		"POST /v1/groups", "POST /v1/groups/{id}/messages", "POST /v1/groups/{id}/retry", "POST /v1/invites/{invite_id}/accept",
	}
	slices.Sort(list)
	slices.Sort(wantList)
	if !reflect.DeepEqual(list, wantList) {
		t.Fatalf("endpoints = %v", list)
	}
	// Every listed endpoint is routed: none answers 404 or 405. (The relay
	// probe goes to a closed local port, never the network.)
	if code, body := call(t, h, "PUT", "/v1/relays", "application/json", "", `{"relays":["ws://127.0.0.1:1"]}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, e := range list {
		method, path, _ := strings.Cut(e, " ")
		if code, _ := call(t, h, method, strings.NewReplacer("{name}", "zed", "{event_id}", "zed").Replace(path), "", "", ""); code == 404 || code == 405 {
			t.Errorf("%s: %d", e, code)
		}
	}
	if code, _ := call(t, h, "GET", "/v1/contract", "", "-", ""); code != 401 {
		t.Fatalf("no bearer: %d", code)
	}
}

// A browser page could send relay info as a simple GET (no preflight); it is
// refused before any connection is made.
func TestRelayInfoRefusesBrowserRequests(t *testing.T) {
	h, _ := unlockedHandler(t)
	for _, hdr := range [][2]string{{"Origin", "https://evil.example"}, {"Sec-Fetch-Site", "cross-site"}} {
		req := httptest.NewRequest("GET", "/v1/relays/info?url=ws://127.0.0.1:1", nil)
		req.Host = "127.0.0.1:4321"
		req.Header.Set("Authorization", "Bearer s3cret")
		req.Header.Set(hdr[0], hdr[1])
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "browser requests") {
			t.Fatalf("%s: %d %s", hdr[0], rec.Code, rec.Body.String())
		}
	}
}

func TestContractWithoutRoot(t *testing.T) {
	h, _ := unlockedHandler(t)
	if code, body := call(t, h, "GET", "/v1/contract", "", "", ""); code != 500 || !strings.Contains(body, `"other_error"`) {
		t.Fatalf("%d %s", code, body)
	}
}
