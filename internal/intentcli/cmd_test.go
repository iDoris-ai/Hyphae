package intentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// --- in-memory relay -------------------------------------------------------

var (
	memMu     sync.Mutex
	memEvents []nostr.Event
)

func memPublish(_ context.Context, relays []string, ev nostr.Event) ([]string, error) {
	memMu.Lock()
	defer memMu.Unlock()
	memEvents = append(memEvents, ev)
	return relays, nil
}

func memFetch(_ context.Context, _ []string, filter nostr.Filter, _ time.Duration) ([]nostr.Event, []string) {
	memMu.Lock()
	defer memMu.Unlock()
	var out []nostr.Event
	for _, ev := range memEvents {
		if len(filter.Kinds) > 0 && !slices.Contains(filter.Kinds, ev.Kind) {
			continue
		}
		if filter.Since > 0 && ev.CreatedAt < filter.Since {
			continue
		}
		ok := true
		for tag, vals := range filter.Tags {
			t := ev.Tags.Find(tag)
			if t == nil || !slices.Contains(vals, t[1]) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		out = append(out, ev)
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

// --- fake terminal ---------------------------------------------------------

var (
	gateTTY   bool
	gateLines []string
)

func injectGate(t *testing.T) {
	t.Helper()
	oldPub, oldFetch := publishFn, fetchFn
	oldIn, oldOut, oldRead := stdinIsTTY, stdoutIsTTY, readGateLine
	publishFn, fetchFn = memPublish, memFetch
	stdinIsTTY = func() bool { return gateTTY }
	stdoutIsTTY = func() bool { return gateTTY }
	readGateLine = func() (string, error) {
		if len(gateLines) == 0 {
			return "", fmt.Errorf("no scripted gate line")
		}
		line := gateLines[0]
		gateLines = gateLines[1:]
		return line + "\n", nil
	}
	memEvents = nil
	gateTTY, gateLines = true, nil
	t.Cleanup(func() {
		publishFn, fetchFn = oldPub, oldFetch
		stdinIsTTY, stdoutIsTTY, readGateLine = oldIn, oldOut, oldRead
	})
}

// --- harness ---------------------------------------------------------------

type world struct {
	alice, bob  nostr.SecretKey
	aliceHex    string
	bobHex      string
	aliceRecord string
	bobRecord   string
	aliceFile   string
	bobFile     string
}

func setupWorld(t *testing.T, bobAuto string) *world {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HYPHAE_OUTPUT", "")
	injectGate(t)
	ks := &types.KeyStore{Identities: map[string]*types.Identity{}, Contacts: map[string]*types.Contact{}}
	_, err := identity.CreateIdentity(ks, "alice")
	require.NoError(t, err)
	_, err = identity.CreateIdentity(ks, "bob")
	require.NoError(t, err)
	require.NoError(t, identity.SaveKeyStore(ks))
	alice, err := identity.GetSecretKey(ks, "alice")
	require.NoError(t, err)
	bob, err := identity.GetSecretKey(ks, "bob")
	require.NoError(t, err)
	now := time.Now().Unix()
	w := &world{alice: alice, bob: bob, aliceHex: alice.Public().Hex(), bobHex: bob.Public().Hex()}
	w.aliceRecord = fmt.Sprintf(sellRecord, strings.Repeat("aa", 16), w.aliceHex, now-100, now-1000, now+7*86400, now+7*86400, now-1000, now+7*86400)
	w.bobRecord = fmt.Sprintf(buyRecord, strings.Repeat("bb", 16), w.bobHex, now-100, now+7*86400, bobAuto)
	dir := t.TempDir()
	w.aliceFile = filepath.Join(dir, "alice.json")
	w.bobFile = filepath.Join(dir, "bob.json")
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(w.aliceRecord), 0600))
	require.NoError(t, os.WriteFile(w.bobFile, []byte(w.bobRecord), 0600))
	return w
}

func runIntent(t *testing.T, args ...string) (map[string]any, error) {
	t.Helper()
	root := &cli.Command{Name: "hyphae", Flags: []cli.Flag{&cli.BoolFlag{Name: "json"}}, Commands: []*cli.Command{NewCmd()}}
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	runErr := root.Run(context.Background(), append([]string{"hyphae", "--json", "intent"}, args...))
	_ = w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	if runErr != nil {
		return nil, runErr
	}
	var env struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &env), buf.String())
	require.True(t, env.OK, buf.String())
	return env.Data, nil
}

const relayArg = "ws://memory.local"

func addRelay(args ...string) []string { return append(args, "--relay", relayArg) }

// runToProposing drives the flow up to bob's first proposal applied on
// alice's side: publish → find → respond → sync → disclose → sync → propose
// → sync. Returns the intent id and the session id.
func runToProposing(t *testing.T, w *world) (string, string) {
	t.Helper()
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.NoError(t, err)
	intentID := pub["intent"].(string)

	find, err := runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	cards := find["cards"].([]any)
	require.Len(t, cards, 1)
	require.Equal(t, intentID, cards[0].(map[string]any)["id"])

	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile,
		"--fields", "method,pay_when", "--ask", "cond,defects,inspect")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	require.True(t, strings.HasPrefix(session, intentID+"-"+w.bobHex))

	syncA, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "responded", syncA["sessions"].([]any)[0].(map[string]any)["state"])

	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond,defects,inspect")...)
	require.NoError(t, err)
	syncB, err := runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	require.Equal(t, "disclosing", syncB["sessions"].([]any)[0].(map[string]any)["state"])

	now := time.Now().Unix()
	gateLines = []string{"yes"} // needed when bob's mandate.auto is below propose
	prop, err := runIntent(t, addRelay("propose", session, "--as", "bob",
		"--set", fmt.Sprintf("price=400000,cur=cny,method=meet,time=%d,spot_kind=metro,pay_when=on_meet", now+3600))...)
	require.NoError(t, err)
	require.NotNil(t, prop["message"])
	gateLines = nil
	syncA2, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "proposing", syncA2["sessions"].([]any)[0].(map[string]any)["state"])
	return intentID, session
}

func TestEndToEndTrade(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToProposing(t, w)

	// Alice counters 4200 with the spot and accepts her own counter.
	counter, err := runIntent(t, addRelay("propose", session, "--as", "alice",
		"--set", "price=420000", "--set", "spot=徐家汇地铁站 9 号口", "--accept")...)
	require.NoError(t, err)
	require.NotNil(t, counter["accept"])

	// Bob syncs (sees the counter + alice's accept), then accepts autonomously
	// (auto=accept, 4200 <= 4300, no danger warnings).
	syncB, err := runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	require.Equal(t, "proposing", syncB["sessions"].([]any)[0].(map[string]any)["state"])
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.NoError(t, err)

	// Both sides Matched now.
	syncA, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "matched", syncA["sessions"].([]any)[0].(map[string]any)["state"])
	showB0, err := runIntent(t, addRelay("show", session, "--as", "bob")...)
	require.NoError(t, err)
	require.Equal(t, "matched", showB0["state"])

	// show has the final confirmation while Matched.
	showA, err := runIntent(t, addRelay("show", session, "--as", "alice")...)
	require.NoError(t, err)
	fc := showA["final_confirmation"].(map[string]any)
	require.Equal(t, "confirm", fc["step"])
	reveals := fc["reveals"].([]any)
	require.Len(t, reveals, 1)
	require.Equal(t, "contact", reveals[0].(map[string]any)["key"])

	// Alice confirms (human gate: yes; no danger warnings, so no must_ack).
	gateLines = []string{"yes"}
	confA, err := runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.NoError(t, err)
	require.NotNil(t, confA["message"])
	require.NotContains(t, confA, "reveal") // bob has not confirmed yet

	// Bob confirms; he has no reveal=confirmed fields, so no reveal from him.
	gateLines = []string{"yes"}
	confB, err := runIntent(t, addRelay("confirm", session, "--as", "bob")...)
	require.NoError(t, err)
	require.NotContains(t, confB, "reveal")

	// Alice syncs: session Confirmed, and her reveal with the contact goes out.
	syncA2, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "confirmed", syncA2["sessions"].([]any)[0].(map[string]any)["state"])
	require.Len(t, syncA2["revealed"].([]any), 1)

	// Bob syncs and now sees alice's contact.
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	showB, err := runIntent(t, addRelay("show", session, "--as", "bob")...)
	require.NoError(t, err)
	require.Equal(t, "confirmed", showB["state"])
	revealed := showB["revealed"].(map[string]any)
	require.Equal(t, "微信 jason_sh", revealed["contact"])

	// list shows one record and one session per identity.
	listA, err := runIntent(t, addRelay("list", "--as", "alice")...)
	require.NoError(t, err)
	require.Len(t, listA["records"].([]any), 1)
	require.Len(t, listA["sessions"].([]any), 1)
}

func TestGateRefusesNonTTY(t *testing.T) {
	w := setupWorld(t, "accept")
	gateTTY = false
	_, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "interactive terminal")
	var exitErr *common.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, common.ErrCodeUser, exitErr.Code)
	// Nothing was published.
	memMu.Lock()
	require.Empty(t, memEvents)
	memMu.Unlock()
}

func TestProposeOverLimitRefusedWithoutGate(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToProposing(t, w)
	gateTTY = false
	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	before := logLen(w.bob, key)
	_, err := runIntent(t, addRelay("propose", session, "--as", "bob", "--set", "price=999999")...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "interactive terminal")
	require.Equal(t, before, logLen(w.bob, key), "over-limit proposal must not be sent")
}

func TestInferredFieldNeverDisclosed(t *testing.T) {
	w := setupWorld(t, "accept")
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.NoError(t, err)
	intentID := pub["intent"].(string)
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile,
		"--fields", "method,pay_when")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	// battery is inferred: it can never be disclosed at any round.
	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "battery")...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "inferred")
}

func TestAcceptRequiresGateWhenNotAutonomous(t *testing.T) {
	// auto=disclose (the date scenario's ceiling): accept must go through the
	// human gate, so a non-tty run is refused.
	w := setupWorld(t, "disclose")
	_, session := runToProposing(t, w)
	// alice counters and accepts her own counter so bob has a proposal.
	_, err := runIntent(t, addRelay("propose", session, "--as", "alice",
		"--set", "price=420000", "--accept")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	gateTTY = false
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "interactive terminal")
}

// --- trade records (01 §2.1 / 02 §3, dynamic times) ------------------------

const sellRecord = `{
  "v": 1,
  "iid": "%s",
  "category": "trade", "pv": 1, "role": "sell",
  "principal": {"key": "%s", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "goal": "一周内卖掉 MacBook Air M2，同城面交",
  "summary": "出 MacBook Air M2 16G/512G，4500，徐汇面交",
  "approved_at": %d,
  "window": {"from": %d, "to": %d},
  "area": "上海·徐汇", "geo": "wtw3e",
  "expires_at": %d,
  "prov": {"window": "said", "area": "said"},
  "offer": {
    "item":   {"val": "MacBook Air M2 16G/512G", "tier": "public", "src": "said"},
    "cat":    {"val": "laptop", "tier": "public", "src": "said"},
    "price":  {"val": 450000, "tier": "public", "src": "said"},
    "cur":    {"val": "cny", "tier": "public", "src": "default"},
    "nego":   {"val": true, "tier": "public", "src": "said"},
    "method": {"val": ["meet"], "tier": "public", "src": "said"},
    "cond":   {"val": "good", "tier": "match_only", "reveal": "r0", "src": "confirmed"},
    "defects":{"val": "A 面有一道划痕", "tier": "match_only", "reveal": "r0", "src": "said"},
    "inspect":{"val": true, "tier": "match_only", "reveal": "r0", "src": "said"},
    "spot":   {"val": "徐家汇地铁站 9 号口", "tier": "match_only", "reveal": "r1", "src": "said"},
    "contact":{"val": "微信 jason_sh", "tier": "match_only", "reveal": "confirmed", "src": "said"},
    "battery":{"val": 91, "tier": "match_only", "reveal": "r1", "src": "inferred", "conf": 60}
  },
  "need": [
    {"k": "method", "op": "has", "v": "meet", "tier": "public", "src": "said"}
  ],
  "pref": [
    {"k": "pay_when", "op": "=", "v": "on_meet", "w": 3, "src": "inferred", "conf": 80}
  ],
  "mandate": {
    "auto": "accept",
    "limits": {"price": {"min": 400000}, "window": {"from": %d, "to": %d}},
    "gate": {"chain": true, "min_score": 0, "friends_only": false},
    "peers": 5, "proposals": 3
  }
}`

const buyRecord = `{
  "v": 1,
  "iid": "%s",
  "category": "trade", "pv": 1, "role": "buy",
  "principal": {"key": "%s", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "summary": "收 MacBook Air M2，最多出 4300，浦西面交，要能当面验机",
  "approved_at": %d,
  "expires_at": %d,
  "offer": {
    "item":     {"val": "MacBook Air M2 16G/512G", "tier": "public", "src": "said"},
    "cat":      {"val": "laptop", "tier": "public", "src": "said"},
    "method":   {"val": ["meet"], "tier": "public", "src": "said"},
    "pay_when": {"val": "on_meet", "tier": "match_only", "reveal": "r0", "src": "said"},
    "inspect":  {"val": true, "tier": "match_only", "reveal": "r0", "src": "said"}
  },
  "need": [
    {"k": "method", "op": "has", "v": "meet", "tier": "public", "src": "said"},
    {"k": "inspect", "op": "=", "v": true, "tier": "public", "src": "said"}
  ],
  "pref": [],
  "mandate": {
    "auto": "%s",
    "limits": {"price": {"max": 430000}},
    "gate": {"chain": true, "min_score": 0, "friends_only": false},
    "peers": 5, "proposals": 3
  }
}`
