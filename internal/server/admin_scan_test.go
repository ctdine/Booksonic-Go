package server

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

func waitForScan(t *testing.T, scanner *library.Scanner) library.Status {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if status := scanner.Status(); !status.Scanning {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("library scan did not finish")
	return library.Status{}
}

func TestAdminMustConfirmScanThatRemovesMissingFiles(t *testing.T) {
	ctx := context.Background()
	h, db, _ := newAdminTestHandler(t)
	cookie, csrf := adminLogin(t, h, "admin")
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := db.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("libraries: %+v, %v", roots, err)
	}
	files, err := db.Children(ctx, roots[0].ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files: %+v, %v", files, err)
	}
	if err := db.CreateOrUpdateBookmark(ctx, "listener", files[0].ID, 500, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(roots[0].Path, "chapter.mp3")); err != nil {
		t.Fatal(err)
	}
	assertBookmarks := func(want int) {
		t.Helper()
		marks, err := db.ListBookmarks(ctx, "listener")
		if err != nil || len(marks) != want {
			t.Fatalf("got %d bookmarks, %v; want %d", len(marks), err, want)
		}
	}

	if response := adminRequest(h, http.MethodPost, "/admin/scan", cookie, url.Values{"csrf": {csrf}}); response.Code != http.StatusSeeOther {
		t.Fatalf("start scan: HTTP %d", response.Code)
	}
	if status := waitForScan(t, h.scanner); !status.Refused || !strings.Contains(status.Error, "1 of 1") {
		t.Fatalf("scan was not refused: %+v", status)
	}
	assertBookmarks(1)
	page := adminRequest(h, http.MethodGet, "/admin/", cookie, nil)
	if !strings.Contains(page.Body.String(), `name="allow_removals"`) {
		t.Fatal("dashboard does not offer to remove missing files")
	}
	assertFormsHaveCSRF(t, page)

	for _, test := range []struct {
		form url.Values
		code int
	}{
		{url.Values{"csrf": {csrf}, "allow_removals": {"1"}}, http.StatusBadRequest},
		{url.Values{"allow_removals": {"1"}, "confirm": {"1"}}, http.StatusForbidden},
	} {
		if response := adminRequest(h, http.MethodPost, "/admin/scan", cookie, test.form); response.Code != test.code {
			t.Fatalf("form %v: HTTP %d, want %d", test.form, response.Code, test.code)
		}
		waitForScan(t, h.scanner)
		assertBookmarks(1)
	}

	response := adminRequest(h, http.MethodPost, "/admin/scan", cookie, url.Values{
		"csrf": {csrf}, "allow_removals": {"1"}, "confirm": {"1"},
	})
	if response.Code != http.StatusSeeOther {
		t.Fatalf("confirmed scan: HTTP %d", response.Code)
	}
	if status := waitForScan(t, h.scanner); status.Error != "" || status.Refused {
		t.Fatalf("confirmed scan failed: %+v", status)
	}
	assertBookmarks(0)
	if page := adminRequest(h, http.MethodGet, "/admin/", cookie, nil); strings.Contains(page.Body.String(), `name="allow_removals"`) {
		t.Fatal("removal option remained after the scan")
	}
}

func TestSubsonicScanCannotRemoveMissingFiles(t *testing.T) {
	ctx := context.Background()
	h, db, _ := newAdminTestHandler(t)
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := db.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("libraries: %+v, %v", roots, err)
	}
	if err := os.Remove(filepath.Join(roots[0].Path, "chapter.mp3")); err != nil {
		t.Fatal(err)
	}
	rest, err := NewRESTHandler(h.authenticator, h.scanner, db, h.logger)
	if err != nil {
		t.Fatal(err)
	}
	response := adminRequest(rest, http.MethodGet, "/rest/startScan?u=admin&p=test-password&f=json&allow_removals=1&confirm=1", nil, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("start scan: HTTP %d", response.Code)
	}
	if status := waitForScan(t, h.scanner); !status.Refused {
		t.Fatalf("scan was not refused: %+v", status)
	}
	if files, err := db.Children(ctx, roots[0].ID); err != nil || len(files) != 1 {
		t.Fatalf("library changed: %+v, %v", files, err)
	}
}
