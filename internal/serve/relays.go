package serve

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/contract"
	"github.com/iDoris-ai/hyphae/internal/nostr"
)

// maxProbeSeconds keeps a relay probe inside the server's 30 s WriteTimeout.
const maxProbeSeconds = 25

type endpoint struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// endpoints lists GET /health and every /v1 route, sorted by path and method.
func (h *handler) endpoints() []endpoint {
	out := []endpoint{{"GET", "/health"}}
	routes := h.routes()
	for _, path := range slices.Sorted(maps.Keys(routes)) {
		for _, m := range slices.Sorted(maps.Keys(routes[path])) {
			out = append(out, endpoint{m, path})
		}
	}
	return out
}

// contract answers GET /v1/contract with the CLI contract (name hyphae-cli,
// contract_version 1.x, the same data as `hyphae contract --json`) plus the
// HTTP endpoints. The resident HTTP contract itself is /health's service and
// contract_version (HTTPContractVersion, 2.0).
func (h *handler) contract(w http.ResponseWriter, r *http.Request) {
	if h.root == nil {
		writeError(w, http.StatusInternalServerError, common.ErrCodeOther, "contract is not available")
		return
	}
	reply(w)(struct {
		contract.Data
		Endpoints []endpoint `json:"endpoints"`
	}{contract.Build(h.root), h.endpoints()}, nil)
}

func (h *handler) relayList(w http.ResponseWriter, r *http.Request) {
	reply(w)(nostr.RelayListData())
}

func (h *handler) relaySet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Relays []string `json:"relays"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	reply(w)(nostr.RelaySetData(body.Relays))
}

// relayInfo probes ?url= (the first configured relay when empty) for
// ?timeout= seconds, default 5 like the CLI but at most maxProbeSeconds
// (the CLI takes any positive value). A web page could trigger this simple
// GET without a CORS preflight, so browser requests are refused.
func (h *handler) relayInfo(w http.ResponseWriter, r *http.Request) {
	if fromBrowser(r) {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "relay info does not accept browser requests")
		return
	}
	q := r.URL.Query()
	seconds, err := strconv.Atoi(cmp.Or(q.Get("timeout"), "5"))
	if err != nil || seconds < 1 || seconds > maxProbeSeconds {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, fmt.Sprintf("timeout must be 1 to %d seconds", maxProbeSeconds))
		return
	}
	reply(w)(nostr.RelayInfoData(r.Context(), q.Get("url"), seconds))
}
