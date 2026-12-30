package serve

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
	"github.com/urfave/cli/v3"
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
	mux     *http.ServeMux
	root    *cli.Command // for GET /v1/contract; set by run

	inflight sync.WaitGroup // requests being served; run waits for them before releasing the lock
}

// newHandler serves GET /health without auth; with a secret, every other
// path needs "Authorization: Bearer <secret>". All requests must carry a
// loopback Host header for this port (DNS-rebinding guard).
func newHandler(port int, secret, version string, v *vault) *handler {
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
	h.mux = newMux(h.routes())
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.inflight.Add(1)
	defer h.inflight.Done()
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
	if h.vault.migrating.Load() && r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/v1/unlock" {
		writeError(w, http.StatusLocked, common.ErrCodeKeystoreLocked, "the first-start migration of the old data is pending; writes are refused until serve restarts after the old hyphae daemon has stopped")
		return
	}
	if _, pattern := h.mux.Handler(r); pattern == "" {
		writeError(w, http.StatusNotFound, common.ErrCodeUser, "not found")
		return
	}
	// Buffered, so no handler writes to the client while it holds the
	// vault lock: a client that stops reading cannot stall other requests.
	bw := &bufferedWriter{ResponseWriter: w}
	h.mux.ServeHTTP(bw, r)
	w.WriteHeader(cmp.Or(bw.status, http.StatusOK))
	_, _ = w.Write(bw.body.Bytes())
}

// bufferedWriter keeps the status and body until the handler returns;
// headers go straight to the real writer, which sends nothing before
// WriteHeader.
type bufferedWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *bufferedWriter) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferedWriter) Write(p []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(p)
}

// decodeJSON reads one JSON value, no unknown fields, and for a struct dst
// only distinct keys that equal its json names exactly (encoding/json would
// match them case-insensitively and keep the last duplicate); else answers
// 415/413/400.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	// A JSON content type forces a CORS preflight, so a web page cannot
	// post guesses when serve runs without a launch secret.
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, common.ErrCodeUser, "Content-Type must be application/json")
		return false
	}
	data, err := io.ReadAll(r.Body)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err = dec.Decode(dst); err == nil {
			if err = dec.Decode(&struct{}{}); err == io.EOF {
				err = nil
			} else if err == nil {
				err = errors.New("trailing data")
			}
		}
		if err == nil && !exactKeys(data, dst) {
			err = errors.New("duplicate or case-variant key")
		}
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, common.ErrCodeUser, "request body too large")
	case err != nil:
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "body must be one JSON object with only the documented fields")
	}
	return err == nil
}

// exactKeys reports whether a top-level JSON object in data has distinct keys
// that are each exactly a json name of dst's struct type. Non-objects (null)
// and non-struct dst pass; Decode has already checked their shape. Only the
// top level is checked, and embedded structs are not expanded: request bodies
// are flat structs, and a nested one needs this extended first.
func exactKeys(data []byte, dst any) bool {
	t := reflect.TypeOf(dst)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); t.Kind() != reflect.Struct || err != nil || tok != json.Delim('{') {
		return err == nil
	}
	names := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && name != "-" {
			names[cmp.Or(name, f.Name)] = true
		}
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, _ := tok.(string)
		var skip json.RawMessage
		if err != nil || seen[key] || !names[key] || dec.Decode(&skip) != nil {
			return false
		}
		seen[key] = true
	}
	return true
}

// unlock handles POST /v1/unlock {"password":"..."}.
func (h *handler) unlock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Password == "" || len(body.Password) > maxPasswordLen {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "password must be 1 to 4096 bytes")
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

// routes maps /v1 paths to handlers by method; each answers like the CLI --json.
func (h *handler) routes() map[string]map[string]http.HandlerFunc {
	return map[string]map[string]http.HandlerFunc{
		"/v1/contract":                     {"GET": h.contract},
		"/v1/relays":                       {"GET": h.relayList, "PUT": h.relaySet},
		"/v1/relays/info":                  {"GET": h.relayInfo},
		"/v1/unlock":                       {"POST": h.unlock},
		"/v1/identities":                   {"GET": h.identityList, "POST": h.identityCreate},
		"/v1/identities/default":           {"POST": h.identityUse},
		"/v1/contacts":                     {"GET": h.contactList, "POST": h.contactAdd},
		"/v1/contacts/{name}":              {"PATCH": h.contactRename, "DELETE": h.contactRemove},
		"/v1/inbox":                        {"GET": h.inbox},
		"/v1/messages":                     {"POST": h.send},
		"/v1/outbox":                       {"GET": h.outboxList, "DELETE": h.outboxClear},
		"/v1/outbox/{event_id}/retry":      {"POST": h.outboxRetry},
		"/v1/history/conversation":         {"GET": h.conversation},
		"/v1/identities/import":            {"POST": h.identityImport},
		"/v1/identities/import-legacy":     {"POST": h.identityImportLegacy},
		"/v1/identities/{nickname}/export": {"POST": h.identityExport},

		// groups.go
		"/v1/groups":                     {"GET": h.groupList, "POST": h.groupCreate},
		"/v1/groups/{id}/history":        {"GET": h.groupHistory},
		"/v1/groups/{id}/invites":        {"GET": h.groupInvites},
		"/v1/groups/{id}/members":        {"GET": h.groupMembers},
		"/v1/groups/{id}/messages":       {"POST": h.groupSend},
		"/v1/groups/{id}/retry":          {"POST": h.groupRetry},
		"/v1/groups/{id}/status":         {"GET": h.groupStatus},
		"/v1/invites/{invite_id}/accept": {"POST": h.inviteAccept},
	}
}

func newMux(routes map[string]map[string]http.HandlerFunc) *http.ServeMux {
	mux := http.NewServeMux()
	for path, methods := range routes {
		allow := strings.Join(slices.Sorted(maps.Keys(methods)), ", ")
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if fn := methods[r.Method]; fn != nil {
				fn(w, r)
				return
			}
			w.Header().Set("Allow", allow)
			writeError(w, http.StatusMethodNotAllowed, common.ErrCodeUser, "method not allowed")
		})
	}
	return mux
}

// HTTP-only error codes: the CLI reports these as user_error or other_error;
// serve gives the client a code it can branch on.
const (
	errCodeNoIdentity       = "no_identity"        // none given and no default identity
	errCodeIdentityNotFound = "identity_not_found" // the named identity does not exist
)

// statusFor maps a CLI error code to its HTTP status; unlisted codes are 500.
// 401 is only the bearer check in ServeHTTP; a wrong keystore or backup
// password is 403.
var statusFor = map[string]int{
	common.ErrCodeUser: 400, common.ErrCodeInvalidKey: 400, common.ErrCodeInvalidTag: 400,
	common.ErrCodeNicknameExists: 409, common.ErrCodeNpubExists: 409, common.ErrCodeWriteConflict: 409,
	errCodeNoIdentity: 409, errCodeIdentityNotFound: 404,
	common.ErrCodeAuth: 403, common.ErrCodeBadBackupPassword: 403, common.ErrCodeKeystoreLocked: 423,
	common.ErrCodePeerBlocked: 403, common.ErrCodeStrangerMessageLimit: 429, common.ErrCodeStrangerDailyLimit: 429, common.ErrCodeNetwork: 502,
}

// reply(w)(data, err) writes data or err in the CLI's --json envelope.
func reply(w http.ResponseWriter) func(any, error) {
	return func(data any, err error) {
		if err == nil {
			writeJSON(w, http.StatusOK, common.Result{OK: true, Data: data})
			return
		}
		res := common.ErrorResult(err)
		var exists *identity.IdentityExistsError
		var contactExists *identity.ContactExistsError
		var notFound *identity.IdentityNotFoundError
		switch {
		case res.Error == common.ErrCodeOther && (errors.As(err, &exists) || errors.As(err, &contactExists)):
			res.Error = common.ErrCodeNicknameExists // an expected failure, not a 500
		case (res.Error == common.ErrCodeOther || res.Error == common.ErrCodeUser) && errors.As(err, &notFound):
			// GetIdentity puts the effective nickname in the error: empty
			// only when none was given and there is no default identity.
			if notFound.Nickname == "" {
				res.Error, res.Message = errCodeNoIdentity, "no default identity; create one first"
			} else {
				res.Error = errCodeIdentityNotFound
			}
		}
		writeJSON(w, cmp.Or(statusFor[res.Error], http.StatusInternalServerError), res)
	}
}

// nicknameBody decodes dst and requires a non-empty nickname, like the CLI.
func nicknameBody(w http.ResponseWriter, r *http.Request, dst any, nickname *string) bool {
	if !decodeJSON(w, r, dst) {
		return false
	}
	if *nickname == "" {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "nickname is required")
		return false
	}
	return true
}

// identityList reads the keystore from disk like the CLI; it needs no unlock.
func (h *handler) identityList(w http.ResponseWriter, r *http.Request) {
	ks, err := identity.LoadKeyStore()
	if err != nil {
		reply(w)(nil, fmt.Errorf("failed to load keystore: %w", err))
		return
	}
	reply(w)(identity.IdentityViews(ks), nil)
}

func (h *handler) identityCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Nickname string `json:"nickname"`
		Default  bool   `json:"default"`
	}
	if !nicknameBody(w, r, &body, &body.Nickname) {
		return
	}
	h.vault.withUnlocked(w, func(ks *types.KeyStore, password string) {
		reply(w)(identity.CreateIdentityView(ks, body.Nickname, password, body.Default))
	})
}

func (h *handler) identityUse(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Nickname string `json:"nickname"`
	}
	if !nicknameBody(w, r, &body, &body.Nickname) {
		return
	}
	h.vault.withDisk(w, func(ks *types.KeyStore) { // needs no secret key, like the CLI
		reply(w)(identity.UseIdentityData(ks, body.Nickname))
	})
}

// kdfSlot bounds concurrent NIP-49 scrypt runs (up to ~512 MiB each) and
// keeps them outside the vault lock, so a slow backup does not stall other
// keystore requests. A request waits for it at most kdfWait, well inside the
// server's 30 s write timeout, so it is never committed after the client
// has been cut off.
var (
	kdfSlot = make(chan struct{}, 1)
	kdfWait = 10 * time.Second
)

// withKDF runs fn in the slot and reports whether it ran; if not, it has
// answered 503.
func withKDF(w http.ResponseWriter, r *http.Request, fn func()) bool {
	select {
	case kdfSlot <- struct{}{}:
	case <-r.Context().Done():
		writeError(w, http.StatusServiceUnavailable, common.ErrCodeOther, "request canceled")
		return false
	case <-time.After(kdfWait):
		writeError(w, http.StatusServiceUnavailable, common.ErrCodeOther, "busy with another backup; retry")
		return false
	}
	defer func() { <-kdfSlot }()
	fn()
	return true
}

// backupPassword checks a backup passphrase like the CLI's stdin line: not
// empty, at most 4096 bytes, no line break.
func backupPassword(w http.ResponseWriter, pass string) bool {
	if pass == "" || len(pass) > maxPasswordLen || strings.ContainsAny(pass, "\r\n") {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "backup_password must be 1 to 4096 bytes on one line")
		return false
	}
	return true
}

// identityImport is `identity import --ncryptsec-stdin`; the keystore
// password comes from the vault.
func (h *handler) identityImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Nickname       string `json:"nickname"`
		Ncryptsec      string `json:"ncryptsec"`
		BackupPassword string `json:"backup_password"`
		Default        bool   `json:"default"`
	}
	if !nicknameBody(w, r, &body, &body.Nickname) || !backupPassword(w, body.BackupPassword) {
		return
	}
	if err := identity.ValidateNickname(body.Nickname); err != nil {
		reply(w)(nil, common.NewExitError(common.ErrCodeUser, err))
		return
	}
	// Like the CLI: cheap checks, then the keystore, then the scrypt run.
	if err := identity.ValidateNcryptsec(body.Ncryptsec); err != nil {
		reply(w)(nil, err)
		return
	}
	unlocked := false
	h.vault.withUnlocked(w, func(*types.KeyStore, string) { unlocked = true })
	if !unlocked {
		return // 423 or shutting down, already answered
	}
	var sk nostr.SecretKey
	var err error
	if !withKDF(w, r, func() { sk, err = identity.DecryptNcryptsec(body.Ncryptsec, body.BackupPassword) }) {
		return
	}
	if err != nil {
		reply(w)(nil, err)
		return
	}
	h.vault.withUnlocked(w, func(ks *types.KeyStore, password string) {
		reply(w)(identity.ImportKeyView(ks, body.Nickname, password, sk, body.Default))
	})
}

// identityExport is `identity export --format ncryptsec`; the keystore
// password comes from the vault, never from the request.
func (h *handler) identityExport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BackupPassword string `json:"backup_password"`
	}
	if !decodeJSON(w, r, &body) || !backupPassword(w, body.BackupPassword) {
		return
	}
	var id *types.Identity
	var nsec string
	var err error
	ok := false
	h.vault.withUnlocked(w, func(ks *types.KeyStore, _ string) {
		ok = true
		id, nsec, err = identity.ExportKey(ks, r.PathValue("nickname"))
	})
	if !ok {
		return // 423 or shutting down, already answered
	}
	if err != nil {
		reply(w)(nil, err)
		return
	}
	var secret string
	if !withKDF(w, r, func() { secret, err = identity.EncryptBackup(nsec, body.BackupPassword) }) {
		return
	}
	if err != nil {
		reply(w)(nil, err)
		return
	}
	reply(w)(map[string]any{"nickname": id.Nickname, "npub": id.Npub, "ncryptsec": secret}, nil)
}
