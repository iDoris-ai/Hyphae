package intentcli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func TestValidAskRefusesSensitiveAndUnknown(t *testing.T) {
	sc, _ := intent2.Lookup("date", 1)
	require.NoError(t, validAsk(sc, []string{"gender", "age_band"}))
	trade, _ := intent2.Lookup("trade", 1)
	require.Error(t, validAsk(trade, []string{"contact"}), "reveal-only")
	for _, k := range []string{"seek_gender", "income_band", "religion", "nosuchkey"} {
		require.Error(t, validAsk(sc, []string{k}), k)
	}
	require.Error(t, validAsk(sc, []string{"gender", "gender"}))
	require.Error(t, validAsk(sc, []string{"seek", "interests", "geo", "gender", "age_band", "height_band", "edu", "job_field", "smoke"}))
}

func TestFieldsFromRecordRefusesSensitive(t *testing.T) {
	rec := &intent2.Record{Category: "date", PV: 1, Offer: map[string]intent2.FieldDesc{
		"gender":      {Val: "m", Tier: "match_only", Reveal: "r0", Src: "said"},
		"income_band": {Val: "x", Tier: "match_only", Reveal: "r0", Src: "said"}, // invalid record, still refused
	}}
	got, err := fieldsFromRecord(rec, []string{"gender"}, "r0")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"gender": "m"}, got)
	_, err = fieldsFromRecord(rec, []string{"income_band"}, "r0")
	require.Error(t, err)
	tr := &intent2.Record{Category: "trade", PV: 1, Offer: map[string]intent2.FieldDesc{
		"contact": {Val: "微信 x", Tier: "public", Src: "said"}}} // invalid record, still refused
	_, err = fieldsFromRecord(tr, []string{"contact"}, "r0")
	require.Error(t, err)
}
