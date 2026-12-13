package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

type testCovers struct {
	searches int
	cover    []byte
	err      error
}

func (p *testCovers) Search(_ context.Context, _, _ string) ([]coverResult, error) {
	p.searches++
	return []coverResult{{CoverID: 42, Title: "A match", Key: "/works/OL42W"}}, p.err
}

func (p *testCovers) Download(_ context.Context, _ int64) (library.SelectedCover, error) {
	return library.SelectedCover{Data: p.cover, ContentType: "image/jpeg"}, p.err
}

func testJPEG(t *testing.T, width, height int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, c)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestCoverManagementAndServing(t *testing.T) {
	ctx := context.Background()
	h, db, _ := newAdminTestHandler(t)
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := h.scanner.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("library root: %v, %v", roots, err)
	}
	bookPath := filepath.Join(roots[0].Path, "An Author", "A Book")
	if err := os.MkdirAll(bookPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bookPath, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	original := testJPEG(t, 3, 3, color.RGBA{R: 220, A: 255})
	if err := os.WriteFile(filepath.Join(bookPath, "cover.jpg"), original, 0600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(roots[0].Path, "An Author", "No Cover")
	if err := os.MkdirAll(missingPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(missingPath, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	books, err := h.scanner.Books(ctx, "A Book", 0, 10)
	if err != nil || len(books) != 1 {
		t.Fatalf("find book: %v, %v", books, err)
	}
	byAuthor, err := h.scanner.Books(ctx, "An Author", 0, 10)
	if err != nil || len(byAuthor) != 2 {
		t.Fatalf("find by folder author: %v, %v", byAuthor, err)
	}
	byRoot, err := h.scanner.Books(ctx, roots[0].Path, 0, 10)
	if err != nil || len(byRoot) != 0 {
		t.Fatalf("library root should not match every book: %v, %v", byRoot, err)
	}
	book := books[0]
	chapters, err := h.scanner.Children(ctx, book.ID)
	if err != nil || len(chapters) != 1 {
		t.Fatalf("find chapter: %v, %v", chapters, err)
	}
	selected := testJPEG(t, 3, 3, color.RGBA{B: 220, A: 255})
	provider := &testCovers{cover: selected}
	h.covers = provider
	cookie, token := adminLogin(t, h, "admin")
	id := strconv.FormatInt(book.ID, 10)

	if response := adminRequest(h, http.MethodGet, "/admin/covers", nil, nil); response.Code != http.StatusSeeOther {
		t.Fatalf("anonymous browse: %d", response.Code)
	}
	listener, err := db.FindUser(ctx, "listener")
	if err != nil {
		t.Fatal(err)
	}
	listenerID, _, err := h.newSession("listener", sha256.Sum256(listener.EncryptedPassword))
	if err != nil {
		t.Fatal(err)
	}
	if response := adminRequest(h, http.MethodGet, "/admin/covers", &http.Cookie{Name: adminCookieName, Value: listenerID}, nil); response.Code != http.StatusForbidden {
		t.Fatalf("listener browse: %d", response.Code)
	}
	bookPage := adminRequest(h, http.MethodGet, "/admin/covers/book?id="+id, cookie, nil)
	if bookPage.Code != http.StatusOK || !strings.Contains(bookPage.Body.String(), "Using artwork from the library folder") || provider.searches != 0 {
		t.Fatalf("initial page: HTTP %d: %s", bookPage.Code, bookPage.Body.String())
	}
	assertFormsHaveCSRF(t, bookPage)
	for _, path := range []string{"/admin/covers/search", "/admin/covers/select", "/admin/covers/remove"} {
		if response := adminRequest(h, http.MethodPost, path, cookie, url.Values{"csrf": {"bad"}, "id": {id}}); response.Code != http.StatusForbidden {
			t.Fatalf("%s without CSRF: %d", path, response.Code)
		}
	}
	search := adminRequest(h, http.MethodPost, "/admin/covers/search", cookie, url.Values{
		"csrf": {token}, "id": {id}, "title": {"A Book"}, "author": {"An Author"},
	})
	if search.Code != http.StatusOK || provider.searches != 1 ||
		!strings.Contains(search.Body.String(), "https://covers.openlibrary.org/b/id/42-S.jpg?default=false") ||
		!strings.Contains(search.Body.String(), "https://openlibrary.org/works/OL42W") {
		t.Fatalf("search: HTTP %d: %s", search.Code, search.Body.String())
	}
	assertFormsHaveCSRF(t, search)
	selectForm := url.Values{"csrf": {token}, "id": {id}, "cover_id": {"42"}}
	if response := adminRequest(h, http.MethodPost, "/admin/covers/select", cookie, selectForm); response.Code != http.StatusSeeOther {
		t.Fatalf("select cover: HTTP %d: %s", response.Code, response.Body.String())
	}
	rest, err := NewRESTHandler(h.authenticator, h.scanner, db, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	checkREST := func(itemID int64, want []byte) {
		t.Helper()
		response := request(rest, http.MethodGet, fmt.Sprintf("/rest/getCoverArt?u=listener&p=test-password&id=%d", itemID))
		if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), want) {
			t.Fatalf("cover for %d: HTTP %d, bytes match: %v", itemID, response.Code, bytes.Equal(response.Body.Bytes(), want))
		}
	}
	checkREST(book.ID, selected)
	checkREST(chapters[0].ID, selected)
	conditional := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://example.test/rest/getCoverArt?u=listener&p=test-password&id=%d", book.ID), nil)
	conditional.Header.Set("If-Modified-Since", "Wed, 21 Oct 2099 07:28:00 GMT")
	conditionalResponse := httptest.NewRecorder()
	rest.ServeHTTP(conditionalResponse, conditional)
	if conditionalResponse.Code != http.StatusOK || !bytes.Equal(conditionalResponse.Body.Bytes(), selected) {
		t.Fatalf("conditional selected cover: HTTP %d", conditionalResponse.Code)
	}
	provider.err = errors.New("unavailable")
	if response := adminRequest(h, http.MethodPost, "/admin/covers/select", cookie, selectForm); response.Code != http.StatusBadGateway {
		t.Fatalf("failed download: %d", response.Code)
	}
	checkREST(book.ID, selected)

	away := filepath.Join(t.TempDir(), "away")
	if err := os.Rename(bookPath, away); err != nil {
		t.Fatal(err)
	}
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(away, bookPath); err != nil {
		t.Fatal(err)
	}
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	books, err = h.scanner.Books(ctx, "A Book", 0, 10)
	if err != nil || len(books) != 1 {
		t.Fatalf("refind book: %v, %v", books, err)
	}
	checkREST(books[0].ID, selected)
	if response := adminRequest(h, http.MethodPost, "/admin/covers/remove", cookie, url.Values{
		"csrf": {token}, "id": {strconv.FormatInt(books[0].ID, 10)},
	}); response.Code != http.StatusSeeOther {
		t.Fatalf("remove cover: %d", response.Code)
	}
	checkREST(books[0].ID, original)
	if got, err := os.ReadFile(filepath.Join(bookPath, "cover.jpg")); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("original file modified: %v", err)
	}
	provider.err = nil
	missing, err := h.scanner.Books(ctx, "No Cover", 0, 10)
	if err != nil || len(missing) != 1 {
		t.Fatalf("find book without cover: %v, %v", missing, err)
	}
	missingID := strconv.FormatInt(missing[0].ID, 10)
	if response := adminRequest(h, http.MethodPost, "/admin/covers/select", cookie, url.Values{
		"csrf": {token}, "id": {missingID}, "cover_id": {"42"},
	}); response.Code != http.StatusSeeOther {
		t.Fatalf("select for book without art: %d", response.Code)
	}
	checkREST(missing[0].ID, selected)
	if response := adminRequest(h, http.MethodPost, "/admin/covers/remove", cookie, url.Values{
		"csrf": {token}, "id": {missingID},
	}); response.Code != http.StatusSeeOther {
		t.Fatalf("remove cover without original: %d", response.Code)
	}
	fallback := request(rest, http.MethodGet, "/rest/getCoverArt?u=listener&p=test-password&id="+missingID)
	if fallback.Code != http.StatusOK || fallback.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("fallback after removal: HTTP %d, %s", fallback.Code, fallback.Header().Get("Content-Type"))
	}
}

func TestCoverListFilteringAndPagination(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	ctx := context.Background()
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := h.scanner.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatal("missing root", err)
	}
	for i := 0; i < 30; i++ {
		dir := filepath.Join(roots[0].Path, fmt.Sprintf("Book %02d", i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "audio.mp3"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	cookie, _ := adminLogin(t, h, "admin")
	first := adminRequest(h, http.MethodGet, "/admin/covers?q=Book&missing=1", cookie, nil)
	if first.Code != http.StatusOK || strings.Contains(first.Body.String(), "<h3>Book 00</h3>") ||
		strings.Count(first.Body.String(), "Manage cover") != 25 {
		t.Fatalf("first page: HTTP %d: %s", first.Code, first.Body.String())
	}
	next := regexp.MustCompile(`href="(/admin/covers\?[^"]+)">Next books`).FindStringSubmatch(first.Body.String())
	if len(next) != 2 {
		t.Fatalf("missing next link: %s", first.Body.String())
	}
	second := adminRequest(h, http.MethodGet, html.UnescapeString(next[1]), cookie, nil)
	if second.Code != http.StatusOK || strings.Count(second.Body.String(), "Manage cover") != 4 ||
		strings.Contains(second.Body.String(), "Next books") {
		t.Fatalf("second page: HTTP %d: %s", second.Code, second.Body.String())
	}
}
