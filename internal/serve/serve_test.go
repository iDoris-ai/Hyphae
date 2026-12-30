package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func do(t *testing.T, h http.Handler, method, path, host, auth string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s %s: body %q: %v", method, path, rec.Body.String(), err)
	}
	return rec, body
}

func TestHealthShape(t *testing.T) {
	h := newHandler(4321, "", "v9", newVault(newFakeKeychain(), "acct"))
	rec, body := do(t, h, "GET", "/health", "127.0.0.1:4321", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("code %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	want := `{"service":"hyphae","contract_version":"2.1","binary_version":"v9","ready":true,"locked":true,"identity":null,"relays":[]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("health body\n got %s\nwant %s", got, want)
	}
	if body["contract_version"] != HTTPContractVersion {
		t.Fatalf("contract_version = %v", body["contract_version"])
	}
	if rec, _ := do(t, h, "POST", "/health", "localhost:4321", ""); rec.Code != 405 {
		t.Fatalf("POST /health = %d", rec.Code)
	}
}

func TestAuth(t *testing.T) {
	h := newHandler(4321, "s3cret", "dev", newVault(newFakeKeychain(), "acct"))
	for _, auth := range []string{"", "Bearer wrong", "Bearer s3cret2", "Bearer ", "s3cret", "Basic s3cret", "Bearer  s3cret"} {
		rec, body := do(t, h, "GET", "/v1/anything", "127.0.0.1:4321", auth)
		if rec.Code != 401 || body["ok"] != false || body["error"] != "auth_error" || body["message"] == "" {
			t.Fatalf("auth %q: %d %v", auth, rec.Code, body)
		}
	}
	// The right secret passes auth; the path is unknown in this PR, so 404.
	// The scheme is case-insensitive (RFC 7235).
	for _, auth := range []string{"Bearer s3cret", "bearer s3cret"} {
		rec, body := do(t, h, "GET", "/v1/anything", "127.0.0.1:4321", auth)
		if rec.Code != 404 || body["ok"] != false || body["error"] != "user_error" {
			t.Fatalf("authorized unknown path with %q: %d %v", auth, rec.Code, body)
		}
	}
	// /health is never gated, with or without a bearer.
	for _, auth := range []string{"", "Bearer wrong"} {
		if rec, _ := do(t, h, "GET", "/health", "127.0.0.1:4321", auth); rec.Code != 200 {
			t.Fatalf("/health with auth %q = %d", auth, rec.Code)
		}
	}
}

func TestNoSecretNoAuth(t *testing.T) {
	rec, body := do(t, newHandler(4321, "", "dev", newVault(newFakeKeychain(), "acct")), "GET", "/nope", "127.0.0.1:4321", "")
	if rec.Code != 404 || body["error"] != "user_error" {
		t.Fatalf("unknown path without secret: %d %v", rec.Code, body)
	}
}

func TestHostGuard(t *testing.T) {
	h := newHandler(4321, "s3cret", "dev", newVault(newFakeKeychain(), "acct"))
	for _, host := range []string{"evil.example:4321", "127.0.0.1:1234", "127.0.0.1", "localhost", "", "127.0.0.2:4321", "[::1]:4321"} {
		rec, body := do(t, h, "GET", "/health", host, "")
		if rec.Code != http.StatusMisdirectedRequest || body["ok"] != false {
			t.Fatalf("host %q: %d %v", host, rec.Code, body)
		}
	}
	for _, host := range []string{"127.0.0.1:4321", "localhost:4321", "LOCALHOST:4321"} {
		if rec, _ := do(t, h, "GET", "/health", host, ""); rec.Code != 200 {
			t.Fatalf("host %q: %d", host, rec.Code)
		}
	}
}

func TestRequestTargetAndBodyLimits(t *testing.T) {
	h := newHandler(4321, "", "dev", newVault(newFakeKeychain(), "acct"))
	req := httptest.NewRequest("GET", "http://127.0.0.1:4321/health", nil) // absolute-form
	req.Host = "127.0.0.1:4321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("absolute-form target = %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/v1/x", strings.NewReader("x"))
	req.Host = "127.0.0.1:4321"
	req.ContentLength = maxBodyBytes + 1
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d", rec.Code)
	}
}

func TestReadSecret(t *testing.T) {
	long := strings.Repeat("a", maxSecretLen)
	ok := map[string]string{
		"abc\n": "abc", "abc\r\n": "abc", "abc": "abc", "abc\nrest\n": "abc",
		long + "\n": long, long + "\r\n": long,
	}
	for in, want := range ok {
		got, err := readSecret(context.Background(), strings.NewReader(in), time.Second)
		if err != nil || got != want {
			t.Fatalf("readSecret(%.20q) = %.20q, %v", in, got, err)
		}
	}
	bad := map[string]string{
		"\n": "empty", "\r\n": "empty", "": "empty",
		long + "a\n": "longer than", long + "ab": "longer than",
	}
	for in, msg := range bad {
		if _, err := readSecret(context.Background(), strings.NewReader(in), time.Second); err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("readSecret(%.20q) err = %v, want %q", in, err, msg)
		}
	}
}

func TestReadSecretStopsAtNewline(t *testing.T) {
	r := strings.NewReader("abc\nrest")
	if _, err := readSecret(context.Background(), r, time.Second); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(r)
	if string(rest) != "rest" {
		t.Fatalf("consumed past the newline; left %q", rest)
	}
}

func TestReadSecretTimeout(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	if _, err := readSecret(context.Background(), pr, 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
}
