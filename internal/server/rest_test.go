package server

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/store"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

func TestPingPlainAndTokenAuthentication(t *testing.T) {
	handler, _ := newTestHandler(t)
	token := md5.Sum([]byte("test-passwordsalty"))
	cases := []struct {
		name   string
		format string
		params url.Values
	}{
		{
			name:   "plain JSON",
			format: "json",
			params: url.Values{"u": {"listener"}, "p": {"test-password"}, "f": {"json"}},
		},
		{
			name:   "token JSON",
			format: "json",
			params: url.Values{"u": {"listener"}, "s": {"salty"}, "t": {hex.EncodeToString(token[:])}, "f": {"json"}},
		},
		{
			name:   "plain XML",
			format: "xml",
			params: url.Values{"u": {"listener"}, "p": {"test-password"}, "f": {"xml"}},
		},
		{
			name:   "token XML",
			format: "xml",
			params: url.Values{"u": {"listener"}, "s": {"salty"}, "t": {hex.EncodeToString(token[:])}, "f": {"xml"}},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			response := request(handler, http.MethodGet, "/rest/ping?"+test.params.Encode())
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
			}
			if test.format == "json" {
				var envelope responseEnvelope
				if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.Response.Status != "ok" {
					t.Fatalf("status = %q, want ok", envelope.Response.Status)
				}
			} else {
				var result apiResponse
				if err := xml.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Status != "ok" {
					t.Fatalf("status = %q, want ok", result.Status)
				}
			}
		})
	}
}

func TestPingInvalidAuthenticationReturnsSubsonicError(t *testing.T) {
	handler, _ := newTestHandler(t)
	for _, params := range []url.Values{
		{"u": {"listener"}, "p": {"wrong"}, "f": {"json"}},
		{"u": {"missing"}, "p": {"wrong"}, "f": {"xml"}},
		{"u": {"listener"}, "f": {"json"}},
	} {
		response := request(handler, http.MethodGet, "/rest/ping?"+params.Encode())
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", response.Code)
		}
		if params.Get("f") == "json" {
			var envelope responseEnvelope
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Response.Status != "failed" || envelope.Response.Error == nil || envelope.Response.Error.Code != 40 {
				t.Fatalf("unexpected JSON error: %+v", envelope.Response)
			}
		} else {
			var result apiResponse
			if err := xml.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Status != "failed" || result.Error == nil || result.Error.Code != 40 {
				t.Fatalf("unexpected XML error: %+v", result)
			}
		}
	}
}

func TestPingRateLimitAndEndpointValidation(t *testing.T) {
	handler, _ := newTestHandler(t)
	for i := 0; i < 5; i++ {
		response := request(handler, http.MethodGet, "/rest/ping?u=listener&p=wrong&f=json")
		if response.Code != http.StatusOK {
			t.Fatalf("failed login status = %d", response.Code)
		}
	}
	response := request(handler, http.MethodGet, "/rest/ping?u=listener&p=test-password&f=json")
	if response.Code != http.StatusOK {
		t.Fatalf("rate-limited login status = %d", response.Code)
	}
	var envelope responseEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Response.Status != "failed" || envelope.Response.Error == nil {
		t.Fatalf("rate limit was not reported: %+v", envelope.Response)
	}

	if response := request(handler, http.MethodPost, "/rest/ping"); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", response.Code)
	}
	if response := request(handler, http.MethodGet, "/rest/other"); response.Code != http.StatusNotFound {
		t.Fatalf("unknown endpoint status = %d, want 404", response.Code)
	}
}

func newTestHandler(t *testing.T) (http.Handler, *auth.Authenticator) {
	t.Helper()
	ctx := context.Background()
	credentials, err := auth.NewCredentials(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	database, err := store.OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	manager, err := users.NewManager(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "listener", "test-password", false); err != nil {
		t.Fatal(err)
	}
	authenticator, err := auth.NewAuthenticator(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewRESTHandler(authenticator, nil, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	return handler, authenticator
}

func request(handler http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "192.0.2.10:12345"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}
