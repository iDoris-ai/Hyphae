package intentcli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// find drops (and counts as skipped) cards whose offer, need or geo fail the
// dictionary; respond refuses them through the same check.
func TestFindAndRespondDropCardsFailingTheDictionary(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	card := func(iid, extra string) string {
		body := fmt.Sprintf(`{"v":2,"type":"intent","category":"trade","pv":1,"role":"sell","summary":"s","expires_at":%d,"via":"agent"%s}`, now+3600, extra)
		ev, err := BuildCard(w.alice.Hex(), strings.Repeat(iid, 16), []byte(body), "trade", now+3600, nostr.Timestamp(now-10))
		require.NoError(t, err)
		memEvents = append(memEvents, *ev)
		return ev.ID.Hex()
	}
	good := card("a1", `,"offer":{"item":"MacBook","cond":"good"},"geo":"wtw3e"`)
	mint := card("a2", `,"offer":{"item":"MacBook","cond":"mint"}`)
	card("a3", `,"offer":{"item":"MacBook","color":"red"}`)
	card("a4", `,"offer":{"item":"MacBook","contact":"wx"}`)
	card("a5", `,"need":[["cond","=","mint"]]`)
	card("a6", `,"geo":"wtw3e9"`)
	find, err := runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	cards := find["cards"].([]any)
	require.Len(t, cards, 1)
	require.Equal(t, good, cards[0].(map[string]any)["id"])
	require.EqualValues(t, 5, find["skipped"])

	_, err = runIntent(t, addRelay("respond", mint, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a live trade intent card")
}

// The respond / disclose pick refuses terms-only keys, which travel only in a propose.
func TestFieldsFromRecordRefusesTermsOnly(t *testing.T) {
	rec := &intent2.Record{Category: "trade", PV: 1, Role: "sell", Offer: map[string]intent2.FieldDesc{
		"cond": {Val: "good", Tier: "match_only", Reveal: "r0", Src: "said"},
		"spot": {Val: "徐家汇地铁站 9 号口", Tier: "match_only", Reveal: "r1", Src: "said"},
	}}
	_, err := fieldsFromRecord(rec, []string{"spot"}, "r1")
	require.Error(t, err)
	got, err := fieldsFromRecord(rec, []string{"cond"}, "r1")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"cond": "good"}, got)
}

// A stored record may still hold a key that is not reveal-only at confirmed
// (e.g. saved by an earlier build): the reveal leaves it out
// and still sends the reveal-only fields, as the final confirmation listed.
func TestConfirmedRevealFieldsOnlyRevealOnly(t *testing.T) {
	rec := &intent2.Record{Category: "trade", PV: 1, Role: "sell", Offer: map[string]intent2.FieldDesc{
		"contact": {Val: "微信 x", Tier: "match_only", Reveal: "confirmed", Src: "said"},
		"proof":   {Val: true, Tier: "match_only", Reveal: "confirmed", Src: "said"},
	}}
	got := confirmedRevealFields(rec)
	require.Equal(t, map[string]any{"contact": "微信 x"}, got)
	require.NoError(t, rec.CheckOutgoing("confirmed", got))
}
