package wireevent

import (
	"strings"
	"testing"

	"fiatjaf.com/nostr"
)

func TestClassify30078RecognizesProfileAndMessages(t *testing.T) {
	tests := []struct {
		name string
		tags nostr.Tags
		want Class
	}{
		{
			name: "profile",
			tags: nostr.Tags{{"d", ProfileDTag}, {"c", ProfileCategory}},
			want: ClassProfile,
		},
		{
			name: "directory card",
			tags: nostr.Tags{{"d", CardCategory}, {"c", CardCategory}, {"v", CardVersion}, {"t", "友好"}, {"expiration", "1"}},
			want: ClassCard,
		},
		{
			name: "new namespaced message",
			tags: messageTags(MessageDPrefix + strings.Repeat("a", 16)),
			want: ClassMessage,
		},
		{
			name: "namespaced auto-reply token",
			tags: messageTags(MessageDPrefix + strings.Repeat("a", 32)),
			want: ClassMessage,
		},
		{
			name: "namespaced full hash token",
			tags: messageTags(MessageDPrefix + strings.Repeat("a", 64)),
			want: ClassMessage,
		},
		{
			name: "legacy 16-hex d message",
			tags: messageTags(strings.Repeat("b", 16)),
			want: ClassMessage,
		},
		{
			name: "legacy auto-reply 32-hex d message",
			tags: messageTags(strings.Repeat("c", 32)),
			want: ClassMessage,
		},
		{
			name: "legacy message without d",
			tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", strings.Repeat("d", 64)}},
			want: ClassMessage,
		},
		{
			name: "intent card",
			tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"d", IntentDPrefix + strings.Repeat("a", 32)}, {"t", "meal"}, {"expiration", "10"}},
			want: ClassIntentCard,
		},
		{
			name: "intent message",
			tags: nostr.Tags{{"p", strings.Repeat("e", 64)}, {"c", IntentCategory}, {"v", IntentVersion}, {"d", MessageDPrefix + strings.Repeat("ab", 8)}},
			want: ClassIntentMsg,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Classify30078(tt.tags)
			if err != nil {
				t.Fatalf("Classify30078() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("Classify30078() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClassify30078FailsClosedOnAmbiguousOrUnknownTags(t *testing.T) {
	validP := strings.Repeat("a", 64)
	tests := []struct {
		name string
		tags nostr.Tags
	}{
		{name: "missing c", tags: nostr.Tags{{"v", MessageVersion}, {"p", validP}}},
		{name: "unknown c namespace", tags: nostr.Tags{{"c", "future"}, {"v", MessageVersion}, {"p", validP}}},
		{name: "duplicate c", tags: nostr.Tags{{"c", MessageCategory}, {"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}}},
		{name: "duplicate d", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}, {"d", strings.Repeat("a", 16)}, {"d", strings.Repeat("b", 16)}}},
		{name: "duplicate version", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"v", MessageVersion}, {"p", validP}}},
		{name: "duplicate recipient", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}, {"p", validP}}},
		{name: "malformed classification tag", tags: nostr.Tags{{"c", MessageCategory, "extra"}, {"v", MessageVersion}, {"p", validP}}},
		{name: "message with profile namespace", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}, {"d", ProfileDTag}}},
		{name: "unknown d namespace", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}, {"d", "agent-other:abc"}}},
		{name: "malformed namespaced d", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", validP}, {"d", MessageDPrefix + "not-hex"}}},
		{name: "profile with message tags", tags: nostr.Tags{{"c", ProfileCategory}, {"d", ProfileDTag}, {"v", MessageVersion}}},
		{name: "profile with recipient", tags: nostr.Tags{{"c", ProfileCategory}, {"d", ProfileDTag}, {"p", validP}}},
		{name: "profile with duplicate c", tags: nostr.Tags{{"c", ProfileCategory}, {"c", ProfileCategory}, {"d", ProfileDTag}}},
		{name: "message recipient not 32-byte hex", tags: nostr.Tags{{"c", MessageCategory}, {"v", MessageVersion}, {"p", "recipient"}}},
		{name: "message missing version", tags: nostr.Tags{{"c", MessageCategory}, {"p", validP}}},
		{name: "card missing d", tags: nostr.Tags{{"c", CardCategory}, {"v", CardVersion}}},
		{name: "card with profile d", tags: nostr.Tags{{"c", CardCategory}, {"d", ProfileDTag}, {"v", CardVersion}}},
		{name: "card missing version", tags: nostr.Tags{{"c", CardCategory}, {"d", CardCategory}}},
		{name: "card with message version", tags: nostr.Tags{{"c", CardCategory}, {"d", CardCategory}, {"v", MessageVersion}}},
		{name: "card with recipient", tags: nostr.Tags{{"c", CardCategory}, {"d", CardCategory}, {"v", CardVersion}, {"p", validP}}},
		{name: "profile with card d", tags: nostr.Tags{{"c", ProfileCategory}, {"d", CardCategory}}},
		{name: "intent card with recipient", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"d", IntentDPrefix + strings.Repeat("a", 32)}, {"p", validP}}},
		{name: "intent card d too short", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"d", IntentDPrefix + strings.Repeat("a", 31)}}},
		{name: "intent card missing d", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}}},
		{name: "intent wrong version", tags: nostr.Tags{{"c", IntentCategory}, {"v", "1"}, {"d", IntentDPrefix + strings.Repeat("a", 32)}}},
		{name: "intent message missing recipient", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"d", MessageDPrefix + strings.Repeat("a", 16)}}},
		{name: "intent message with card d", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"p", validP}, {"d", IntentDPrefix + strings.Repeat("a", 32)}}},
		{name: "intent message legacy d", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"p", validP}, {"d", strings.Repeat("a", 16)}}},
		{name: "intent card uppercase d", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"d", IntentDPrefix + strings.Repeat("A", 32)}}},
		{name: "intent message uppercase d", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"p", validP}, {"d", MessageDPrefix + strings.Repeat("AB", 8)}}},
		{name: "intent message uppercase p", tags: nostr.Tags{{"c", IntentCategory}, {"v", IntentVersion}, {"p", strings.Repeat("E", 64)}, {"d", MessageDPrefix + strings.Repeat("ab", 8)}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := Classify30078(tt.tags); err == nil {
				t.Fatalf("Classify30078() = %v, want error", got)
			}
		})
	}
}

func messageTags(d string) nostr.Tags {
	return nostr.Tags{
		{"p", strings.Repeat("e", 64)},
		{"c", MessageCategory},
		{"z", "zstd"},
		{"v", MessageVersion},
		{"d", d},
		{"enc", "nip44"},
	}
}
