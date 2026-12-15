package intentcli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func listCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "EXPERIMENTAL: list my intent records and sessions",
		Flags: baseFlags(),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			records, err := ListRecords(e.meHex)
			if err != nil {
				return err
			}
			recs := []map[string]any{}
			for _, rf := range records {
				var head struct {
					IID      string `json:"iid"`
					Category string `json:"category"`
				}
				if json.Unmarshal(rf.Record, &head) != nil {
					continue
				}
				cardID := ""
				if id, err := eventIDOf(rf.Event); err == nil {
					cardID = id
				}
				recs = append(recs, map[string]any{"iid": head.IID, "category": head.Category, "card_id": cardID})
			}
			sessions, err := ListSessions(e.meHex)
			if err != nil {
				return err
			}
			sess := []map[string]any{}
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil {
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				state := ""
				updated := f.IntentObservedAt
				if _, s, err := loadSessionState(e.meHex, key); err == nil {
					state = stateName(s.StateAt(nowFn()))
				}
				for _, ent := range f.Log {
					if ent.ObservedAt > updated {
						updated = ent.ObservedAt
					}
				}
				sess = append(sess, map[string]any{
					"id": sessionName(key), "state": state, "side": f.Side,
					"peer": npubOf(f.Peer), "updated": updated,
				})
			}
			out := map[string]any{"records": recs, "sessions": sess}
			common.Emit(e.jsonMode, out, func() {
				for _, r := range recs {
					fmt.Printf("record %s  category=%s  card=%s\n", r["iid"], r["category"], r["card_id"])
				}
				for _, s := range sess {
					fmt.Printf("session %s  state=%s side=%d peer=%s updated=%d\n",
						s["id"], s["state"], s["side"], s["peer"], s["updated"])
				}
			})
			return nil
		},
	}
}
