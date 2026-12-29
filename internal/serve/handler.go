package serve

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/common"
)

const maxBodyBytes = 1 << 20

type healthBody struct {
	Service         string   `json:"service"`
	ContractVersion string   `json:"contract_version"`
	BinaryVersion   string   `json:"binary_version"`
	Ready           bool     `json:"ready"`
	Locked          bool     `json:"locked"`
	Identity        *string  `json:"identity"`
	Relays          []string `json:"relays"`
}

type handler struct {
	hosts   [2]string
	secret  [sha256.Size]byte
	hasAuth bool
	health  healthBody
	vault   *vault
}

// newHandler serves GET /health without auth; with a secret, every other
// path needs "Authorization: Bearer <secret>". All requests must carry a
// loopback Host header for this port (DNS-rebinding guard).
func newHandler(port int, secret, version string, v *vault) http.Handler {
	p := strconv.Itoa(port)
	h := &handler{
		hosts:   [2]string{"127.0.0.1:" + p, "localhost:" + p},
		hasAuth: secret != "",
		vault:   v,
		health: healthBody{
			Service: "hyphae", ContractVersion: HTTPContractVersion, BinaryVersion: version,
			Ready: true, Locked: true, Relays: []string{},
		},
	}
	if h.hasAuth {
		h.secret = sha256.Sum256([]byte(secret))
	}
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, common.ErrCodeUser, "request body too large")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	// Only origin-form targets: for absolute-form, net/http takes r.Host from
	// the request line instead of the Host header.
	host := strings.ToLower(r.Host)
	if !strings.HasPrefix(r.RequestURI, "/") || (host != h.hosts[0] && host != h.hosts[1]) {
		writeError(w, http.StatusMisdirectedRequest, common.ErrCodeUser, "Host header must be 127.0.0.1 or localhost with this port")
		return
	}
	if r.URL.Path == "/health" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, common.ErrCodeUser, "method not allowed")
			return
		}
		body := h.health
		st := h.vault.status.Load()
		body.Locked, body.Identity = st.locked, st.identity
		writeJSON(w, http.StatusOK, body)
		return
	}
	if h.hasAuth && !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, common.ErrCodeAuth, "missing or invalid bearer token")
		return
	}
	if r.URL.Path == "/v1/unlock" {
		h.unlock(w, r)
		return
	}
	writeError(w, http.StatusNotFound, common.ErrCodeUser, "not found")
}

// unlock handles POST /v1/unlock {"password":"..."}.
func (h *handler) unlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, common.ErrCodeUser, "method not allowed")
		return
	}
	// A JSON content type forces a CORS preflight, so a web page cannot
	// post guesses when serve runs without a launch secret.
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, common.ErrCodeUser, "Content-Type must be application/json")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(&body)
	if err == nil {
		if err = dec.Decode(&struct{}{}); err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("trailing data")
		}
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, common.ErrCodeUser, "request body too large")
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, `body must be one JSON object {"password":"..."}`)
		return
	case body.Password == "" || len(body.Password) > maxPasswordLen:
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "password must be 1 to 1024 bytes")
		return
	}
	if status, code, msg := h.vault.unlock(body.Password); status != http.StatusOK {
		writeError(w, status, code, msg)
		return
	}
	writeJSON(w, http.StatusOK, common.Result{OK: true, Data: map[string]string{"stored": "keychain"}})
}

// authorized compares SHA-256 digests in constant time, so neither the
// content nor the length of the secret leaks through timing.
func (h *handler) authorized(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], h.secret[:]) == 1
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, common.Result{OK: false, Error: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
