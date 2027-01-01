package intentcli

import (
	"bytes"
	"fmt"
	"testing"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"
)

func testCard(t *testing.T, sk nostr.SecretKey, category string, created, expires int64, tagExp string) *nostr.Event {
	t.Helper()
	body := fmt.Sprintf(`{"v":2,"type":"intent","category":%q,"pv":1,"role":"sell","summary":"出 MacBook","expires_at":%d,"via":"agent"}`, category, expires)
	ev, err := BuildCard(sk.Hex(), "aabbccddeeff00112233445566778899", []byte(body), category, expires, nostr.Timestamp(created))
	require.NoError(t, err)
	if tagExp != "" {
		for _, tg := range ev.Tags {
			if tg[0] == "expiration" {
				tg[1] = tagExp
			}
		}
		require.NoError(t, ev.Sign(sk))
	}
	return ev
}

func TestLiveCard(t *testing.T) {
	sk := nostr.Generate()
	now := int64(1_800_000_000)
	require.NotNil(t, liveCard(testCard(t, sk, "trade", now-10, now+3600, ""), "trade", now))
	require.Nil(t, liveCard(testCard(t, sk, "trade", now-7200, now-1, ""), "trade", now), "body expired")
	require.Nil(t, liveCard(testCard(t, sk, "trade", now-10, now+3600, fmt.Sprint(now-1)), "trade", now), "NIP-40 tag expired")
	require.Nil(t, liveCard(testCard(t, sk, "trade", now-10, now+3600, fmt.Sprint(now+7200)), "trade", now), "tag differs from body")
	require.Nil(t, liveCard(testCard(t, sk, "trade", now+3600, now+7200, ""), "trade", now), "future-dated card")
	require.Nil(t, liveCard(testCard(t, sk, "trade", now-10, now+3600, ""), "meal", now), "other category")
}

func TestMustJSONEscapesInvisible(t *testing.T) {
	require.Equal(t, `"a\u202eb\u200bc"`, mustJSON("a\u202eb\u200bc"))
	require.Equal(t, "abc", cleanText("a\u202eb\x1bc"))
	require.Equal(t, `"a\u007fb\udb40\udc01c"`, mustJSON("a\x7fb\U000E0001c"))
}

func TestGateNeedsVisibleOutput(t *testing.T) {
	oldOut, oldIn := gateOut, stdinIsTTY
	t.Cleanup(func() { gateOut, stdinIsTTY = oldOut, oldIn })
	stdinIsTTY = func() bool { return true }
	gateOut = &bytes.Buffer{} // e.g. --json with stderr redirected to a file
	_, err := humanGate(func() {}, nil)
	require.ErrorIs(t, err, errNeedHuman)
}
