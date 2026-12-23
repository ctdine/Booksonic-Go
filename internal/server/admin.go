package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
	"github.com/ctdine/Booksonic-Go/internal/store"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

//go:embed admin.html
var adminHTML string

//go:embed admin.css
var adminCSS string

var adminTemplates = template.Must(template.New("admin").Parse(adminHTML))

const (
	adminCookieName  = "booksonic_admin"
	adminSessionTTL  = 8 * time.Hour
	maxAdminSessions = 4096
	maxUnreadable    = 200
)

type adminUserStore interface {
	FindUser(context.Context, string) (auth.User, error)
	ListUsers(context.Context) ([]auth.User, error)
	DeleteUser(context.Context, string) error
	SetUserAdmin(context.Context, string, bool) error
}

type adminSession struct {
	username          string
	credentialVersion [sha256.Size]byte
	csrf              string
	expires           time.Time
}

type AdminHandler struct {
	authenticator *auth.Authenticator
	manager       *users.Manager
	users         adminUserStore
	scanner       *library.Scanner
	covers        coverProvider
	logger        *log.Logger
	mu            sync.Mutex
	sessions      map[string]adminSession
}

type adminPage struct {
	CSRF       string
	Username   string
	Users      []auth.User
	Configured bool
	Scan       library.Status
	Statistics library.Statistics
	Unreadable []string
	Error      string
	Notice     string
	Books      []coverBook
	Book       library.Item
	HasArt     bool
	Selected   bool
	Query      string
	Missing    bool
	Next       string
	Title      string
	Author     string
	Results    []coverResult
	Searched   bool
}

func NewAdminHandler(authenticator *auth.Authenticator, manager *users.Manager, userStore adminUserStore, scanner *library.Scanner, logger *log.Logger) (*AdminHandler, error) {
	if authenticator == nil || manager == nil || userStore == nil {
		return nil, errors.New("authentication and user management are required")
	}
	if logger == nil {
		logger = log.Default()
	}
	return &AdminHandler{
		authenticator: authenticator, manager: manager, users: userStore,
		scanner: scanner, covers: newOpenLibrary(), logger: logger, sessions: make(map[string]adminSession),
	}, nil
}

func (h *AdminHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self' https://covers.openlibrary.org; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.URL.Path == "/admin/style.css" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		if _, err := w.Write([]byte(adminCSS)); err != nil {
			h.logger.Printf("serve administrator stylesheet: %v", err)
		}
		return
	}
	if r.URL.Path == "/admin" && r.Method == http.MethodGet {
		http.Redirect(w, r, "/admin/", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/admin/login" && r.Method == http.MethodGet {
		h.loginPage(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, session, ok := h.session(r)
	if !ok {
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
		} else {
			http.Error(w, "Login and a valid form token are required.", http.StatusForbidden)
		}
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form.", http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare([]byte(session.csrf), []byte(r.PostForm.Get("csrf"))) != 1 {
			http.Error(w, "Invalid form token. Refresh the page and try again.", http.StatusForbidden)
			return
		}
	}
	if r.URL.Path == "/admin/login" && r.Method == http.MethodPost {
		h.login(w, r, id)
		return
	}
	if session.username == "" {
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
		return
	}
	user, err := h.users.FindUser(r.Context(), session.username)
	if errors.Is(err, auth.ErrUserNotFound) {
		h.deleteSession(id)
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
		return
	}
	if err != nil {
		h.internalError(w, "check administrator session", err)
		return
	}
	version := sha256.Sum256(user.EncryptedPassword)
	if !user.Admin || subtle.ConstantTimeCompare(version[:], session.credentialVersion[:]) != 1 {
		h.deleteSession(id)
		http.Error(w, "Administrator access is required. Please log in again.", http.StatusForbidden)
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/admin/":
		h.dashboard(w, r, session, http.StatusOK, "", notice(r.URL.Query().Get("notice")))
	case r.Method == http.MethodPost && r.URL.Path == "/admin/logout":
		h.deleteSession(id)
		h.clearCookie(w, r)
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/users/add":
		h.addUser(w, r, session)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/users/password":
		h.changePassword(w, r, session)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/users/role":
		h.changeRole(w, r, session)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/users/remove":
		h.removeUser(w, r, session)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/scan":
		h.startScan(w, r, session)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/covers":
		h.coverList(w, r, session)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/covers/book":
		h.coverBookPage(w, r, session)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/covers/image":
		h.coverImage(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/covers/search":
		h.coverSearch(w, r, session)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/covers/select":
		h.coverSelect(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/covers/remove":
		h.coverRemove(w, r)
	case r.URL.Path == "/admin/logout" || r.URL.Path == "/admin/users/add" ||
		r.URL.Path == "/admin/users/password" || r.URL.Path == "/admin/users/role" || r.URL.Path == "/admin/users/remove" || r.URL.Path == "/admin/scan" ||
		r.URL.Path == "/admin/covers/search" || r.URL.Path == "/admin/covers/select" || r.URL.Path == "/admin/covers/remove":
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

func (h *AdminHandler) loginPage(w http.ResponseWriter, r *http.Request) {
	_, session, ok := h.session(r)
	if ok && session.username != "" {
		http.Redirect(w, r, "/admin/", http.StatusSeeOther)
		return
	}
	if !ok {
		var id string
		var err error
		id, session, err = h.newSession("", [sha256.Size]byte{})
		if err != nil {
			h.internalError(w, "create login session", err)
			return
		}
		h.setCookie(w, r, id)
	}
	message := ""
	if r.URL.Query().Get("notice") == "password" {
		message = "Password changed. Please log in again."
	} else if r.URL.Query().Get("notice") == "removed" {
		message = "Your account was removed."
	} else if r.URL.Query().Get("notice") == "demoted" {
		message = "Your administrator access was removed."
	}
	h.render(w, "login", http.StatusOK, adminPage{CSRF: session.csrf, Notice: message})
}

func (h *AdminHandler) login(w http.ResponseWriter, r *http.Request, oldID string) {
	user, err := h.authenticator.Authenticate(r.Context(), clientAddress(r.RemoteAddr), r.PostForm.Get("username"), auth.Login{
		Password: r.PostForm.Get("password"),
	})
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrRateLimited):
		_, session, _ := h.session(r)
		message := "Wrong username or password."
		if errors.Is(err, auth.ErrRateLimited) {
			message = "Too many failed attempts. Wait a minute and try again."
		}
		h.render(w, "login", http.StatusUnauthorized, adminPage{CSRF: session.csrf, Error: message})
		return
	case err != nil:
		h.internalError(w, "authenticate administrator", err)
		return
	case !user.Admin:
		http.Error(w, "Administrator access is required.", http.StatusForbidden)
		return
	}
	id, _, err := h.newSession(user.Username, user.CredentialVersion)
	if err != nil {
		h.internalError(w, "create administrator session", err)
		return
	}
	h.deleteSession(oldID)
	h.setCookie(w, r, id)
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

func (h *AdminHandler) dashboard(w http.ResponseWriter, r *http.Request, session adminSession, status int, message, success string) {
	list, err := h.users.ListUsers(r.Context())
	if err != nil {
		h.internalError(w, "list users for administration", err)
		return
	}
	page := adminPage{CSRF: session.csrf, Username: session.username, Users: list, Error: message, Notice: success}
	if h.scanner != nil {
		page.Configured = true
		page.Scan = h.scanner.Status()
		page.Statistics, err = h.scanner.Statistics(r.Context())
		if err != nil {
			h.internalError(w, "read library statistics", err)
			return
		}
		page.Unreadable, err = h.scanner.UnreadableFiles(r.Context(), maxUnreadable)
		if err != nil {
			h.internalError(w, "list unreadable files", err)
			return
		}
	}
	h.render(w, "dashboard", status, page)
}

func (h *AdminHandler) addUser(w http.ResponseWriter, r *http.Request, session adminSession) {
	err := h.manager.Create(r.Context(), r.PostForm.Get("username"), r.PostForm.Get("password"), r.PostForm.Get("admin") == "1")
	switch {
	case errors.Is(err, users.ErrInvalidInput):
		h.dashboard(w, r, session, http.StatusBadRequest, err.Error(), "")
	case errors.Is(err, store.ErrUserExists):
		h.dashboard(w, r, session, http.StatusConflict, "That username already exists.", "")
	case err != nil:
		h.internalError(w, "add user", err)
	default:
		http.Redirect(w, r, "/admin/?notice=created", http.StatusSeeOther)
	}
}

func (h *AdminHandler) changePassword(w http.ResponseWriter, r *http.Request, session adminSession) {
	password := r.PostForm.Get("password")
	if !auth.VerifyPassword(password, r.PostForm.Get("confirm")) {
		h.dashboard(w, r, session, http.StatusBadRequest, "Passwords do not match.", "")
		return
	}
	username := r.PostForm.Get("username")
	err := h.manager.ChangePassword(r.Context(), username, password)
	switch {
	case errors.Is(err, users.ErrInvalidInput):
		h.dashboard(w, r, session, http.StatusBadRequest, err.Error(), "")
	case errors.Is(err, auth.ErrUserNotFound):
		h.dashboard(w, r, session, http.StatusNotFound, "User not found.", "")
	case err != nil:
		h.internalError(w, "change user password", err)
	case username == session.username:
		h.deleteUserSessions(username)
		h.clearCookie(w, r)
		http.Redirect(w, r, "/admin/login?notice=password", http.StatusSeeOther)
	default:
		h.deleteUserSessions(username)
		http.Redirect(w, r, "/admin/?notice=password", http.StatusSeeOther)
	}
}

func (h *AdminHandler) removeUser(w http.ResponseWriter, r *http.Request, session adminSession) {
	username := r.PostForm.Get("username")
	if username == "" || r.PostForm.Get("confirm") != "1" {
		h.dashboard(w, r, session, http.StatusBadRequest, "Choose a user and confirm removal.", "")
		return
	}
	err := h.users.DeleteUser(r.Context(), username)
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		h.dashboard(w, r, session, http.StatusNotFound, "User not found.", "")
	case errors.Is(err, store.ErrLastAdmin):
		h.dashboard(w, r, session, http.StatusConflict, "The last administrator cannot be removed.", "")
	case err != nil:
		h.internalError(w, "remove user", err)
	default:
		h.deleteUserSessions(username)
		if username == session.username {
			h.clearCookie(w, r)
			http.Redirect(w, r, "/admin/login?notice=removed", http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/admin/?notice=removed", http.StatusSeeOther)
		}
	}
}

func (h *AdminHandler) changeRole(w http.ResponseWriter, r *http.Request, session adminSession) {
	username, role := r.PostForm.Get("username"), r.PostForm.Get("role")
	if username == "" || (role != "admin" && role != "listener") {
		h.dashboard(w, r, session, http.StatusBadRequest, "Choose a user and a valid role.", "")
		return
	}
	err := h.users.SetUserAdmin(r.Context(), username, role == "admin")
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		h.dashboard(w, r, session, http.StatusNotFound, "User not found.", "")
	case errors.Is(err, store.ErrLastAdmin):
		h.dashboard(w, r, session, http.StatusConflict, "The last administrator cannot be changed to a listener.", "")
	case err != nil:
		h.internalError(w, "change user role", err)
	default:
		if role == "listener" {
			h.deleteUserSessions(username)
			if username == session.username {
				h.clearCookie(w, r)
				http.Redirect(w, r, "/admin/login?notice=demoted", http.StatusSeeOther)
				return
			}
		}
		http.Redirect(w, r, "/admin/?notice=role", http.StatusSeeOther)
	}
}

func (h *AdminHandler) startScan(w http.ResponseWriter, r *http.Request, session adminSession) {
	if h.scanner == nil {
		h.dashboard(w, r, session, http.StatusBadRequest, "Library folder is not configured.", "")
		return
	}
	start := h.scanner.Start
	if r.PostForm.Get("allow_removals") != "" {
		if r.PostForm.Get("allow_removals") != "1" || r.PostForm.Get("confirm") != "1" {
			h.dashboard(w, r, session, http.StatusBadRequest, "Confirm that missing files and their bookmarks can be removed.", "")
			return
		}
		start = h.scanner.StartAllowingRemovals
	}
	err := start()
	if errors.Is(err, library.ErrScanInProgress) {
		h.dashboard(w, r, session, http.StatusConflict, "A library scan is already running. Try again when it finishes.", "")
		return
	}
	if err != nil {
		h.internalError(w, "start library scan", err)
		return
	}
	http.Redirect(w, r, "/admin/?notice=scan", http.StatusSeeOther)
}

func notice(value string) string {
	switch value {
	case "created":
		return "User created."
	case "password":
		return "Password changed."
	case "removed":
		return "User removed."
	case "role":
		return "User role updated."
	case "scan":
		return "Library scan started."
	default:
		return ""
	}
}

func (h *AdminHandler) render(w http.ResponseWriter, name string, status int, page adminPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := adminTemplates.ExecuteTemplate(w, name, page); err != nil {
		h.logger.Printf("render administrator page: %v", err)
	}
}

func (h *AdminHandler) internalError(w http.ResponseWriter, operation string, err error) {
	h.logger.Printf("%s: %v", operation, err)
	http.Error(w, "An internal error occurred. Check the server logs.", http.StatusInternalServerError)
}

func randomAdminToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return hex.EncodeToString(token[:]), nil
}

func (h *AdminHandler) newSession(username string, version [sha256.Size]byte) (string, adminSession, error) {
	id, err := randomAdminToken()
	if err != nil {
		return "", adminSession{}, err
	}
	csrf, err := randomAdminToken()
	if err != nil {
		return "", adminSession{}, err
	}
	now := time.Now()
	session := adminSession{username: username, credentialVersion: version, csrf: csrf, expires: now.Add(adminSessionTTL)}
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, existing := range h.sessions {
		if !now.Before(existing.expires) {
			delete(h.sessions, key)
		}
	}
	if len(h.sessions) >= maxAdminSessions {
		return "", adminSession{}, errors.New("too many administrator sessions")
	}
	h.sessions[id] = session
	return id, session, nil
}

func (h *AdminHandler) session(r *http.Request) (string, adminSession, bool) {
	cookie, err := r.Cookie(adminCookieName)
	if err != nil {
		return "", adminSession{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	session, ok := h.sessions[cookie.Value]
	if ok && !time.Now().Before(session.expires) {
		delete(h.sessions, cookie.Value)
		ok = false
	}
	return cookie.Value, session, ok
}

func (h *AdminHandler) deleteSession(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.sessions, id)
}

func (h *AdminHandler) deleteUserSessions(username string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, session := range h.sessions {
		if session.username == username {
			delete(h.sessions, id)
		}
	}
}

func secureAdminCookie(r *http.Request) bool {
	if r.TLS != nil || r.Header.Get("Forwarded") != "" ||
		r.Header.Get("X-Forwarded-Proto") != "" || r.Header.Get("X-Forwarded-Host") != "" {
		return true
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback())
}

func (h *AdminHandler) setCookie(w http.ResponseWriter, r *http.Request, value string) {
	// #nosec G124 -- all cookie protections are explicit; Secure depends on trusted HTTPS proxy headers.
	http.SetCookie(w, &http.Cookie{
		Name: adminCookieName, Value: value, Path: "/admin", HttpOnly: true,
		Secure: secureAdminCookie(r), SameSite: http.SameSiteStrictMode,
		MaxAge: int(adminSessionTTL.Seconds()),
	})
}

func (h *AdminHandler) clearCookie(w http.ResponseWriter, r *http.Request) {
	// #nosec G124 -- all cookie protections are explicit; Secure depends on trusted HTTPS proxy headers.
	http.SetCookie(w, &http.Cookie{
		Name: adminCookieName, Value: "", Path: "/admin", HttpOnly: true,
		Secure: secureAdminCookie(r), SameSite: http.SameSiteStrictMode, MaxAge: -1,
	})
}
