package intentcli

import (
	"testing"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func TestCheckPublishable(t *testing.T) {
	me := nostr.Generate().Public().Hex()
	rec := &intent2.Record{Category: "trade", PV: 1, Principal: intent2.Principal{Key: me},
		Need: []intent2.Constraint{{K: "method", Op: "has", V: "meet", Tier: "public", Src: "said"}}}
	require.NoError(t, checkPublishable(rec, me))
	require.Error(t, checkPublishable(rec, nostr.Generate().Public().Hex()), "principal is someone else")
	for _, k := range []string{"contact", "ship_addr", "nosuchkey", "spot"} {
		bad := *rec
		bad.Need = []intent2.Constraint{{K: k, Op: "=", V: "微信 jason_sh", Tier: "public", Src: "said"}}
		require.Error(t, checkPublishable(&bad, me), k)
		bad.Need[0].Tier = "match_only" // stays on device: fine
		require.NoError(t, checkPublishable(&bad, me), k)
	}
	for _, k := range []string{"seek_gender", "age_band", "intro"} {
		date := &intent2.Record{Category: "date", PV: 1, Principal: intent2.Principal{Key: me},
			Need: []intent2.Constraint{{K: k, Op: "=", V: "f", Tier: "public", Src: "said"}}}
		require.Error(t, checkPublishable(date, me), k)
	}
	meal := &intent2.Record{Category: "meal", PV: 1, Principal: intent2.Principal{Key: me},
		Need: []intent2.Constraint{{K: "diet", Op: "has", V: "halal", Tier: "public", Src: "said"}}}
	require.Error(t, checkPublishable(meal, me), "diet may hint at religion: never public")
}

func TestSameJSON(t *testing.T) {
	require.True(t, sameRecordJSON([]byte(`{"a": 1, "b": [1, 2]}`), []byte("{\"a\":1,\n\"b\":[1,2]}")))
	require.False(t, sameRecordJSON([]byte(`{"a":1}`), []byte(`{"a":2}`)))
	require.True(t, sameRecordJSON([]byte(`{"a":1,"b":2}`), []byte(`{"b":2,"a":1}`)))
}
