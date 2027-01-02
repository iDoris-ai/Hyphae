package intentcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"
)

// dateConsentWorld publishes alice's date card (extra offer fields spliced in
// before age_band), has bob respond with gender,age_band and alice disclose
// the same; it returns the world and the session name.
func dateConsentWorld(t *testing.T, aliceExtra, bobExtra string) (*world, string) {
	t.Helper()
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	dir := t.TempDir()
	rec := func(iid, key, gender, extra string) []byte {
		r := fmt.Sprintf(dateRecord, strings.Repeat(iid, 16), key, now-100, now+86400, gender)
		return []byte(strings.Replace(r, `"age_band"`, extra+`"age_band"`, 1))
	}
	af, bf := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	require.NoError(t, os.WriteFile(af, rec("a1", w.aliceHex, "m", aliceExtra), 0600))
	require.NoError(t, os.WriteFile(bf, rec("b1", w.bobHex, "f", bobExtra), 0600))
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", af)...)
	require.NoError(t, err)
	resp, err := runIntent(t, addRelay("respond", pub["intent"].(string), "--as", "bob", "--file", bf, "--fields", "gender,age_band")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	runSteps(t, [][]string{{"sync", "--as", "alice"}, {"disclose", session, "--as", "alice", "--fields", "gender,age_band"}})
	return w, session
}

// runSteps runs each step with a yes ready at any gate and requires success.
func runSteps(t *testing.T, steps [][]string) {
	t.Helper()
	for _, step := range steps {
		gateLines = []string{"yes"}
		_, err := runIntent(t, addRelay(step...)...)
		require.NoError(t, err, step)
	}
}

// requireNoAutoConfirm: alice's sync sends no pre-approved confirm and asks
// for a manual one because the accept-time consent no longer holds.
func requireNoAutoConfirm(t *testing.T, session string) {
	t.Helper()
	syncA, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, syncA["confirmed"])
	require.Equal(t, []any{session + ": what was shown at accept has changed"}, syncA["confirm_needed"])
}

// rewriteRecord edits a stored record in place (old must occur in it).
func rewriteRecord(t *testing.T, sk nostr.SecretKey, iid, old, new string) {
	t.Helper()
	require.NoError(t, update(sk, func(st *identityState) error {
		d := st.Records[iid]
		require.Contains(t, string(d.Record), old)
		d.Record = json.RawMessage(strings.Replace(string(d.Record), old, new, 1))
		st.Records[iid] = d
		return nil
	}))
}

// B1: a re-accept whose gate got a yes but whose send was refused must not
// overwrite the consent of the accept that did go out, or sync would
// auto-confirm a session whose peer view changed after that accept.
func TestRefusedReacceptLeavesNoConsent(t *testing.T) {
	_, session := dateConsentWorld(t, "",
		`"smoke":{"val":"no","tier":"match_only","reveal":"r1","src":"said"},`)
	runSteps(t, [][]string{
		{"accept", session, "--as", "alice"}, // gated accept stands: consent saved
		{"sync", "--as", "bob"}, {"disclose", session, "--as", "bob", "--fields", "smoke"},
		{"sync", "--as", "alice"},
	})
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("accept", session, "--as", "alice")...)
	require.ErrorContains(t, err, "refusing to send, session rejects it: intent2: message is void")
	runSteps(t, [][]string{{"sync", "--as", "bob"}, {"accept", session, "--as", "bob"}})
	requireNoAutoConfirm(t, session)
}

// N1a: my own disclose after the accept changes given.
func TestAutoConfirmBlockedByGivenChange(t *testing.T) {
	smoke := `"smoke":{"val":"no","tier":"match_only","reveal":"r1","src":"said"},`
	_, session := dateConsentWorld(t, smoke, smoke)
	runSteps(t, [][]string{
		// bob's round 1 lets alice disclose round 2 later
		{"sync", "--as", "bob"}, {"disclose", session, "--as", "bob", "--fields", "smoke"},
		{"accept", session, "--as", "bob"},
		{"sync", "--as", "alice"}, {"accept", session, "--as", "alice"},
		{"disclose", session, "--as", "alice", "--fields", "smoke"},
	})
	requireNoAutoConfirm(t, session)
}

// N1b: the value my reveal=confirmed field would reveal changed after the accept.
func TestAutoConfirmBlockedByRevealChange(t *testing.T) {
	w, session := dateConsentWorld(t,
		`"drink":{"val":"no","tier":"match_only","reveal":"confirmed","src":"said"},`, "")
	runSteps(t, [][]string{
		{"sync", "--as", "bob"}, {"accept", session, "--as", "bob"},
		{"sync", "--as", "alice"}, {"accept", session, "--as", "alice"},
	})
	rewriteRecord(t, w.alice, strings.Repeat("a1", 16), `"drink":{"val":"no"`, `"drink":{"val":"yes"`)
	requireNoAutoConfirm(t, session)
}

// N1c: the peer re-discloses a text that differs only by an invisible
// character; the consent compares raw values, not the cleaned display.
func TestAutoConfirmBlockedByInvisibleTextChange(t *testing.T) {
	w, session := dateConsentWorld(t,
		`"smoke":{"val":"no","tier":"match_only","reveal":"r1","src":"said"},`,
		`"intro":{"val":"hi","tier":"match_only","reveal":"r1","src":"said"},`)
	runSteps(t, [][]string{
		// alice's round 2 lets bob re-disclose intro at round 2 later
		{"sync", "--as", "bob"}, {"disclose", session, "--as", "bob", "--fields", "intro"},
		{"sync", "--as", "alice"}, {"disclose", session, "--as", "alice", "--fields", "smoke"},
		{"sync", "--as", "bob"}, {"accept", session, "--as", "bob"},
		{"sync", "--as", "alice"}, {"accept", session, "--as", "alice"},
	})
	rewriteRecord(t, w.bob, strings.Repeat("b1", 16), `"intro":{"val":"hi"`, `"intro":{"val":"hi​"`)
	runSteps(t, [][]string{{"disclose", session, "--as", "bob", "--fields", "intro"}})
	requireNoAutoConfirm(t, session)
}
