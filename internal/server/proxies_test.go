package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestParseTrustedProxiesRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{"proxy", "10.0.0.1,", "10.0.0.0/33", "0.0.0.0/0", "::/0", "fe80::1%eth0", "::ffff:10.0.0.0/104"} {
		if proxies, err := ParseTrustedProxies(value); err == nil {
			t.Errorf("%q was accepted as %v", value, proxies)
		}
	}
	for _, value := range []string{"", "  ", "10.0.0.1", " 172.16.0.0/12 , ::1,2001:db8::/32", "::ffff:10.0.0.1"} {
		if _, err := ParseTrustedProxies(value); err != nil {
			t.Errorf("%q: %v", value, err)
		}
	}
}

func TestTrustedProxiesFindVisitor(t *testing.T) {
	for _, test := range []struct {
		name, trusted, remote string
		forwarded             []string
		want                  string
	}{
		{"no trusted proxies", "", "10.0.0.1:99", []string{"203.0.113.5"}, "10.0.0.1"},
		{"spoofed by an untrusted visitor", "10.0.0.1", "203.0.113.9:99", []string{"198.51.100.1"}, "203.0.113.9"},
		{"trusted proxy", "10.0.0.1", "10.0.0.1:99", []string{"203.0.113.5"}, "203.0.113.5"},
		{"spoofed entry on the left", "10.0.0.1", "10.0.0.1:99", []string{"198.51.100.1, 203.0.113.5"}, "203.0.113.5"},
		{"chain of proxies", "10.0.0.1,192.0.2.0/24", "10.0.0.1:99", []string{"198.51.100.1, 203.0.113.5, 192.0.2.7"}, "203.0.113.5"},
		{"repeated headers", "10.0.0.1,192.0.2.0/24", "10.0.0.1:99", []string{"198.51.100.1", "203.0.113.5", "192.0.2.7"}, "203.0.113.5"},
		{"untrusted proxy in the chain", "10.0.0.1", "10.0.0.1:99", []string{"203.0.113.5, 192.0.2.7"}, "192.0.2.7"},
		{"every hop trusted", "10.0.0.0/8", "10.0.0.1:99", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"missing header", "10.0.0.1", "10.0.0.1:99", nil, "10.0.0.1"},
		{"invalid entry", "10.0.0.1,192.0.2.7", "10.0.0.1:99", []string{"203.0.113.5, unknown, 192.0.2.7"}, "192.0.2.7"},
		{"IPv6", "2001:db8::/32", "[2001:db8::1]:99", []string{"2001:db9::5"}, "2001:db9::5"},
		{"IPv6 with a port", "::1", "[::1]:99", []string{"[2001:db9::5]:443"}, "2001:db9::5"},
		{"IPv4 mapped to IPv6", "10.0.0.1", "[::ffff:10.0.0.1]:99", []string{"::ffff:203.0.113.5"}, "203.0.113.5"},
	} {
		t.Run(test.name, func(t *testing.T) {
			proxies, err := ParseTrustedProxies(test.trusted)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			handler := proxies.Handler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = clientAddress(r.RemoteAddr)
			}))
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.RemoteAddr = test.remote
			for _, value := range test.forwarded {
				request.Header.Add("X-Forwarded-For", value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)
			if got != test.want {
				t.Fatalf("visitor = %q, want %q", got, test.want)
			}
		})
	}
}

func TestLoginLockoutIsPerVisitorBehindProxy(t *testing.T) {
	admin, db, _ := newAdminTestHandler(t)
	rest, err := NewRESTHandler(admin.authenticator, admin.scanner, db, admin.logger)
	if err != nil {
		t.Fatal(err)
	}
	proxies, err := ParseTrustedProxies("192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/admin/", admin)
	mux.Handle("/", rest)
	handler := proxies.Handler(mux)
	send := func(request *http.Request, visitor string) *httptest.ResponseRecorder {
		request.RemoteAddr = "192.0.2.1:1234"
		request.Header.Set("X-Forwarded-For", visitor)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	ping := func(visitor, password string) string {
		return send(httptest.NewRequest(http.MethodGet, "/rest/ping?f=json&u=admin&p="+password, nil), visitor).Body.String()
	}
	adminLogin := func(visitor string) int {
		page := send(httptest.NewRequest(http.MethodGet, "https://example.test/admin/login", nil), visitor)
		form := url.Values{"csrf": {adminToken(t, page)}, "username": {"admin"}, "password": {"test-password"}}
		request := httptest.NewRequest(http.MethodPost, "https://example.test/admin/login", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(page.Result().Cookies()[0])
		return send(request, visitor).Code
	}

	for range 5 {
		ping("203.0.113.66", "wrong")
	}
	if body := ping("203.0.113.66", "test-password"); !strings.Contains(body, "Too many failed login attempts") {
		t.Fatalf("attacker was not locked out: %s", body)
	}
	if code := adminLogin("203.0.113.66"); code != http.StatusUnauthorized {
		t.Fatalf("locked-out admin login: HTTP %d", code)
	}
	if body := ping("203.0.113.5", "test-password"); !strings.Contains(body, `"status":"ok"`) {
		t.Fatalf("owner was locked out: %s", body)
	}
	if code := adminLogin("203.0.113.5"); code != http.StatusSeeOther {
		t.Fatalf("owner's admin login: HTTP %d", code)
	}
}
