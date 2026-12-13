package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
	"github.com/ctdine/Booksonic-Go/internal/store"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

var csrfInput = regexp.MustCompile(`name="csrf" value="([a-f0-9]+)"`)
var adminForms = regexp.MustCompile(`(?s)<form\b.*?</form>`)

func newAdminTestHandler(t *testing.T) (*AdminHandler, *store.SQLite, *users.Manager) {
	t.Helper()
	db, err := store.OpenSQLite(context.Background(), filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	credentials, err := auth.NewCredentials(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := users.NewManager(credentials, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		name  string
		admin bool
	}{{"admin", true}, {"listener", false}} {
		if err := manager.Create(context.Background(), entry.name, "test-password", entry.admin); err != nil {
			t.Fatal(err)
		}
	}
	authenticator, err := auth.NewAuthenticator(credentials, db)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	scanner, err := library.NewScanner(root, db, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := scanner.Close(); err != nil {
			t.Errorf("close scanner: %v", err)
		}
	})
	handler, err := NewAdminHandler(authenticator, manager, db, scanner, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	return handler, db, manager
}

func adminRequest(handler http.Handler, method, path string, cookie *http.Cookie, form url.Values) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, "https://example.test"+path, body)
	req.RemoteAddr = "192.0.2.1:1234"
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func adminToken(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	match := csrfInput.FindStringSubmatch(response.Body.String())
	if len(match) != 2 {
		t.Fatalf("no CSRF token in response: %s", response.Body.String())
	}
	return match[1]
}

func assertFormsHaveCSRF(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	forms := adminForms.FindAllString(response.Body.String(), -1)
	if len(forms) == 0 {
		t.Fatal("no forms found")
	}
	for _, form := range forms {
		if !csrfInput.MatchString(form) {
			t.Errorf("form is missing a CSRF token: %s", form)
		}
	}
}

func adminLogin(t *testing.T, handler http.Handler, username string) (*http.Cookie, string) {
	t.Helper()
	page := adminRequest(handler, http.MethodGet, "/admin/login", nil, nil)
	if page.Code != http.StatusOK || len(page.Result().Cookies()) != 1 {
		t.Fatalf("login page: HTTP %d", page.Code)
	}
	anonymous := page.Result().Cookies()[0]
	response := adminRequest(handler, http.MethodPost, "/admin/login", anonymous, url.Values{
		"csrf": {adminToken(t, page)}, "username": {username}, "password": {"test-password"},
	})
	if response.Code != http.StatusSeeOther || len(response.Result().Cookies()) != 1 {
		t.Fatalf("login: HTTP %d: %s", response.Code, response.Body.String())
	}
	cookie := response.Result().Cookies()[0]
	if cookie.Value == anonymous.Value {
		t.Fatal("login did not rotate the session")
	}
	dashboard := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if dashboard.Code != http.StatusOK {
		t.Fatalf("dashboard: HTTP %d: %s", dashboard.Code, dashboard.Body.String())
	}
	return cookie, adminToken(t, dashboard)
}

func TestAdminAccessAndCSRF(t *testing.T) {
	handler, db, _ := newAdminTestHandler(t)
	page := adminRequest(handler, http.MethodGet, "/admin/", nil, nil)
	if page.Code != http.StatusSeeOther || page.Header().Get("Location") != "/admin/login" {
		t.Fatalf("unauthenticated dashboard: HTTP %d", page.Code)
	}
	login := adminRequest(handler, http.MethodGet, "/admin/login", nil, nil)
	assertFormsHaveCSRF(t, login)
	cookie := login.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("insecure session cookie: %+v", cookie)
	}
	if got := login.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("missing Content-Security-Policy")
	}
	badLogin := adminRequest(handler, http.MethodPost, "/admin/login", cookie, url.Values{
		"csrf": {"wrong"}, "username": {"admin"}, "password": {"test-password"},
	})
	if badLogin.Code != http.StatusForbidden {
		t.Fatalf("bad login CSRF token: HTTP %d", badLogin.Code)
	}
	normalUser := adminRequest(handler, http.MethodPost, "/admin/login", cookie, url.Values{
		"csrf": {adminToken(t, login)}, "username": {"listener"}, "password": {"test-password"},
	})
	if normalUser.Code != http.StatusForbidden {
		t.Fatalf("normal user login: HTTP %d", normalUser.Code)
	}
	normalRecord, err := db.FindUser(context.Background(), "listener")
	if err != nil {
		t.Fatal(err)
	}
	normalID, _, err := handler.newSession("listener", sha256.Sum256(normalRecord.EncryptedPassword))
	if err != nil {
		t.Fatal(err)
	}
	normalCookie := &http.Cookie{Name: adminCookieName, Value: normalID}
	normalPage := adminRequest(handler, http.MethodGet, "/admin/", normalCookie, nil)
	if normalPage.Code != http.StatusForbidden {
		t.Fatalf("normal user opened dashboard: HTTP %d", normalPage.Code)
	}

	adminCookie, token := adminLogin(t, handler, "admin")
	assertFormsHaveCSRF(t, adminRequest(handler, http.MethodGet, "/admin/", adminCookie, nil))
	for _, path := range []string{"/admin/users/add", "/admin/users/password", "/admin/scan", "/admin/logout"} {
		response := adminRequest(handler, http.MethodPost, path, adminCookie, url.Values{
			"csrf": {"wrong"}, "username": {"unwanted"}, "password": {"password"}, "confirm": {"password"},
		})
		if response.Code != http.StatusForbidden {
			t.Errorf("%s accepted a bad form token: HTTP %d", path, response.Code)
		}
	}
	if _, err := db.FindUser(context.Background(), "unwanted"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("bad CSRF token created a user: %v", err)
	}
	logoutGet := adminRequest(handler, http.MethodGet, "/admin/logout", adminCookie, nil)
	if logoutGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET logout: HTTP %d", logoutGet.Code)
	}
	logout := adminRequest(handler, http.MethodPost, "/admin/logout", adminCookie, url.Values{"csrf": {token}})
	if logout.Code != http.StatusSeeOther {
		t.Fatalf("logout: HTTP %d", logout.Code)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/", adminCookie, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("logged-out session still works: HTTP %d", response.Code)
	}
}

func TestAdminUserManagementAndScan(t *testing.T) {
	handler, db, _ := newAdminTestHandler(t)
	cookie, token := adminLogin(t, handler, "admin")
	created := adminRequest(handler, http.MethodPost, "/admin/users/add", cookie, url.Values{
		"csrf": {token}, "username": {"<reader>"}, "password": {"first-password"},
	})
	if created.Code != http.StatusSeeOther {
		t.Fatalf("add user: HTTP %d: %s", created.Code, created.Body.String())
	}
	page := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if !strings.Contains(page.Body.String(), "&lt;reader&gt;") || strings.Contains(page.Body.String(), "<reader>") {
		t.Fatal("user list did not safely escape the new username")
	}
	mismatch := adminRequest(handler, http.MethodPost, "/admin/users/password", cookie, url.Values{
		"csrf": {token}, "username": {"<reader>"}, "password": {"new-password"}, "confirm": {"different"},
	})
	if mismatch.Code != http.StatusBadRequest {
		t.Fatalf("mismatched passwords: HTTP %d", mismatch.Code)
	}
	changed := adminRequest(handler, http.MethodPost, "/admin/users/password", cookie, url.Values{
		"csrf": {token}, "username": {"<reader>"}, "password": {"new-password"}, "confirm": {"new-password"},
	})
	if changed.Code != http.StatusSeeOther {
		t.Fatalf("change password: HTTP %d: %s", changed.Code, changed.Body.String())
	}
	user, err := db.FindUser(context.Background(), "<reader>")
	if err != nil || bytes.Contains(user.EncryptedPassword, []byte("new-password")) {
		t.Fatalf("password not stored securely: %v", err)
	}
	if _, err := handler.authenticator.Authenticate(context.Background(), "another-client", "<reader>", auth.Login{Password: "new-password"}); err != nil {
		t.Fatalf("new password did not work: %v", err)
	}
	scan := adminRequest(handler, http.MethodPost, "/admin/scan", cookie, url.Values{"csrf": {token}})
	if scan.Code != http.StatusSeeOther {
		t.Fatalf("start scan: HTTP %d", scan.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for handler.scanner.Status().Scanning && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	status := handler.scanner.Status()
	if status.Scanning || status.Error != "" || status.Count != 2 {
		t.Fatalf("scan status: %+v", status)
	}
	page = adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if !strings.Contains(page.Body.String(), "Items found: 2") {
		t.Fatalf("scan status not shown: %s", page.Body.String())
	}
}

func TestAdminSessionInvalidAfterPasswordChange(t *testing.T) {
	handler, _, manager := newAdminTestHandler(t)
	cookie, _ := adminLogin(t, handler, "admin")
	if err := manager.ChangePassword(context.Background(), "admin", "new-password"); err != nil {
		t.Fatal(err)
	}

	response := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("session survived password change: HTTP %d", response.Code)
	}
}

func TestAdminStatisticsSurviveScannerRestart(t *testing.T) {
	handler, db, _ := newAdminTestHandler(t)
	cookie, _ := adminLogin(t, handler, "admin")
	page := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if !strings.Contains(page.Body.String(), "No completed scan for this library yet") {
		t.Fatal("unscanned library has no guidance")
	}
	if err := handler.scanner.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	roots, err := db.Libraries(context.Background())
	if err != nil || len(roots) != 1 {
		t.Fatalf("library roots: %v, %v", roots, err)
	}
	scanner, err := library.NewScanner(roots[0].Path, db, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := scanner.Close(); err != nil {
			t.Errorf("close restarted scanner: %v", err)
		}
	})
	handler.scanner = scanner
	page = adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if page.Code != http.StatusOK {
		t.Fatalf("dashboard after restart: HTTP %d", page.Code)
	}
	body := page.Body.String()
	for _, expected := range []string{
		"<strong>0</strong><span>Author folders</span>",
		"<strong>0</strong><span>Book folders</span>",
		"<strong>1</strong><span>Audio files</span>",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("dashboard missing %q", expected)
		}
	}
	if strings.Contains(body, "Items found: 0") || strings.Contains(body, "No completed scan") {
		t.Fatal("dashboard incorrectly reports an unscanned library after restart")
	}
}

func TestAdminChangingOwnPasswordLogsOut(t *testing.T) {
	handler, _, _ := newAdminTestHandler(t)
	cookie, token := adminLogin(t, handler, "admin")
	changed := adminRequest(handler, http.MethodPost, "/admin/users/password", cookie, url.Values{
		"csrf": {token}, "username": {"admin"}, "password": {"new-password"}, "confirm": {"new-password"},
	})
	if changed.Code != http.StatusSeeOther || changed.Header().Get("Location") != "/admin/login?notice=password" {
		t.Fatalf("change own password: HTTP %d, location %q", changed.Code, changed.Header().Get("Location"))
	}

	if response := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("old session still works: HTTP %d", response.Code)
	}
}

func TestAdminUserRoleManagement(t *testing.T) {
	handler, db, _ := newAdminTestHandler(t)
	ctx := context.Background()
	cookie, token := adminLogin(t, handler, "admin")
	page := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	body := page.Body.String()
	if !strings.Contains(body, `<details>`) ||
		strings.Count(body, `action="/admin/users/role"`) != 2 ||
		strings.Count(body, `action="/admin/users/password"`) != 2 ||
		strings.Count(body, `action="/admin/users/remove"`) != 2 ||
		!strings.Contains(body, `name="username" value="listener"`) {
		t.Fatalf("user controls not integrated into the list: %s", body)
	}
	assertFormsHaveCSRF(t, page)
	promote := url.Values{"csrf": {token}, "username": {"listener"}, "role": {"admin"}}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role", nil, promote); response.Code != http.StatusForbidden {
		t.Fatalf("anonymous role change: %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, url.Values{
		"csrf": {"bad"}, "username": {"listener"}, "role": {"admin"},
	}); response.Code != http.StatusForbidden {
		t.Fatalf("role change without CSRF: %d", response.Code)
	}
	listener, err := db.FindUser(ctx, "listener")
	if err != nil {
		t.Fatal(err)
	}
	listenerID, listenerSession, err := handler.newSession("listener", sha256.Sum256(listener.EncryptedPassword))
	if err != nil {
		t.Fatal(err)
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role",
		&http.Cookie{Name: adminCookieName, Value: listenerID}, url.Values{
			"csrf": {listenerSession.csrf}, "username": {"listener"}, "role": {"admin"},
		}); response.Code != http.StatusForbidden {
		t.Fatalf("listener role change: %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/users/role", cookie, nil); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET role change: %d", response.Code)
	}
	for _, invalid := range []struct {
		username string
		role     string
		want     int
	}{
		{"listener", "unexpected", http.StatusBadRequest},
		{"missing", "admin", http.StatusNotFound},
		{"admin", "listener", http.StatusConflict},
	} {
		response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, url.Values{
			"csrf": {token}, "username": {invalid.username}, "role": {invalid.role},
		})
		if response.Code != invalid.want {
			t.Fatalf("role %q for %q: HTTP %d", invalid.role, invalid.username, response.Code)
		}
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, promote); response.Code != http.StatusSeeOther {
		t.Fatalf("promote: %d: %s", response.Code, response.Body.String())
	}
	user, err := db.FindUser(ctx, "listener")
	if err != nil || !user.Admin {
		t.Fatalf("promotion not persisted: %+v, %v", user, err)
	}
	otherCookie, _ := adminLogin(t, handler, "listener")
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, url.Values{
		"csrf": {token}, "username": {"listener"}, "role": {"listener"},
	}); response.Code != http.StatusSeeOther {
		t.Fatalf("demote: %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, promote); response.Code != http.StatusSeeOther {
		t.Fatalf("promote again: %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/", otherCookie, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("old session survived demotion and re-promotion: %d", response.Code)
	}
}

func TestAdminDemotingOwnAccountLogsOut(t *testing.T) {
	handler, _, manager := newAdminTestHandler(t)
	if err := manager.Create(context.Background(), "other-admin", "test-password", true); err != nil {
		t.Fatal(err)
	}
	cookie, token := adminLogin(t, handler, "admin")
	response := adminRequest(handler, http.MethodPost, "/admin/users/role", cookie, url.Values{
		"csrf": {token}, "username": {"admin"}, "role": {"listener"},
	})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/admin/login?notice=demoted" {
		t.Fatalf("demote own account: HTTP %d, location %q", response.Code, response.Header().Get("Location"))
	}
	if page := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil); page.Code != http.StatusSeeOther {
		t.Fatalf("old session still works: HTTP %d", page.Code)
	}
}

func TestAdminRemoveUser(t *testing.T) {
	handler, db, manager := newAdminTestHandler(t)
	ctx := context.Background()
	if err := manager.Create(ctx, "other-admin", "test-password", true); err != nil {
		t.Fatal(err)
	}
	otherCookie, _ := adminLogin(t, handler, "other-admin")
	cookie, token := adminLogin(t, handler, "admin")
	page := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil)
	if !strings.Contains(page.Body.String(), `action="/admin/users/remove"`) {
		t.Fatal("dashboard has no user removal form")
	}
	assertFormsHaveCSRF(t, page)

	form := url.Values{"csrf": {token}, "username": {"other-admin"}, "confirm": {"1"}}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", nil, form); response.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated removal: HTTP %d", response.Code)
	}
	listener, err := db.FindUser(ctx, "listener")
	if err != nil {
		t.Fatal(err)
	}
	listenerID, listenerSession, err := handler.newSession("listener", sha256.Sum256(listener.EncryptedPassword))
	if err != nil {
		t.Fatal(err)
	}
	listenerCookie := &http.Cookie{Name: adminCookieName, Value: listenerID}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", listenerCookie, url.Values{
		"csrf": {listenerSession.csrf}, "username": {"other-admin"}, "confirm": {"1"},
	}); response.Code != http.StatusForbidden {
		t.Fatalf("non-administrator removal: HTTP %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/users/remove", cookie, nil); response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET removal: HTTP %d", response.Code)
	}
	for _, invalid := range []struct {
		form url.Values
		want int
	}{
		{url.Values{"csrf": {"wrong"}, "username": {"other-admin"}, "confirm": {"1"}}, http.StatusForbidden},
		{url.Values{"csrf": {token}, "username": {"other-admin"}}, http.StatusBadRequest},
	} {
		response := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, invalid.form)
		if response.Code != invalid.want {
			t.Fatalf("unconfirmed or invalid removal: HTTP %d", response.Code)
		}
		if _, err := db.FindUser(ctx, "other-admin"); err != nil {
			t.Fatalf("invalid request removed user: %v", err)
		}
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, form); response.Code != http.StatusSeeOther {
		t.Fatalf("remove administrator: HTTP %d: %s", response.Code, response.Body.String())
	}
	if _, err := db.FindUser(ctx, "other-admin"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("removed user lookup: %v", err)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/", otherCookie, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("removed user's session remains active: HTTP %d", response.Code)
	}
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, form); response.Code != http.StatusNotFound {
		t.Fatalf("remove missing user: HTTP %d", response.Code)
	}
	form.Set("username", "admin")
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, form); response.Code != http.StatusConflict {
		t.Fatalf("remove last administrator: HTTP %d", response.Code)
	}

	if err := handler.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := handler.scanner.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("library roots: %v, %v", roots, err)
	}
	items, err := handler.scanner.Children(ctx, roots[0].ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("library items: %v, %v", items, err)
	}
	if err := db.CreateOrUpdateBookmark(ctx, "listener", items[0].ID, 750, ""); err != nil {
		t.Fatal(err)
	}
	form.Set("username", "listener")
	if response := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, form); response.Code != http.StatusSeeOther {
		t.Fatalf("remove listener: HTTP %d", response.Code)
	}
	bookmarks, err := db.ListBookmarks(ctx, "listener")
	if err != nil || len(bookmarks) != 0 {
		t.Fatalf("removed user's bookmarks: %v, %v", bookmarks, err)
	}
}

func TestAdminRemovingOwnAccountLogsOut(t *testing.T) {
	handler, db, manager := newAdminTestHandler(t)
	if err := manager.Create(context.Background(), "other-admin", "test-password", true); err != nil {
		t.Fatal(err)
	}
	cookie, token := adminLogin(t, handler, "admin")
	removed := adminRequest(handler, http.MethodPost, "/admin/users/remove", cookie, url.Values{
		"csrf": {token}, "username": {"admin"}, "confirm": {"1"},
	})
	if removed.Code != http.StatusSeeOther || removed.Header().Get("Location") != "/admin/login?notice=removed" {
		t.Fatalf("remove own account: HTTP %d: %s", removed.Code, removed.Body.String())
	}
	if _, err := db.FindUser(context.Background(), "admin"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("removed administrator lookup: %v", err)
	}
	if response := adminRequest(handler, http.MethodGet, "/admin/", cookie, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("removed user's session remains active: HTTP %d", response.Code)
	}
}

func TestAdminCookieSecureBehindProxy(t *testing.T) {
	handler, _, _ := newAdminTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "http://localhost:4041/admin/login", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	cookies := response.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatal("administrator cookie is not secure behind the HTTPS proxy")
	}
}

func TestAdminStylesheet(t *testing.T) {
	handler, _, _ := newAdminTestHandler(t)
	login := adminRequest(handler, http.MethodGet, "/admin/login", nil, nil)
	if !strings.Contains(login.Body.String(), `href="/admin/style.css"`) {
		t.Fatal("login page does not load the stylesheet")
	}
	policy := login.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "style-src 'self'") || strings.Contains(policy, "'unsafe-inline'") {
		t.Fatalf("unexpected content security policy: %s", policy)
	}
	stylesheet := adminRequest(handler, http.MethodGet, "/admin/style.css", nil, nil)
	if stylesheet.Code != http.StatusOK || !strings.HasPrefix(stylesheet.Header().Get("Content-Type"), "text/css") ||
		!strings.Contains(stylesheet.Body.String(), ".login-page") {
		t.Fatalf("stylesheet response: HTTP %d, Content-Type %q", stylesheet.Code, stylesheet.Header().Get("Content-Type"))
	}
}
