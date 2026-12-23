package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFFprobe puts an ffprobe on PATH that rejects files containing "bad",
// finds no duration in files containing "blank", and stops itself for "killed".
func fakeFFprobe(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
read -r content
case "$content" in
bad*) exit 1 ;;
blank*) echo N/A ;;
killed*) kill -9 $$ ;;
*) echo 60 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestDashboardListsUnreadableFiles(t *testing.T) {
	ctx := context.Background()
	h, db, _ := newAdminTestHandler(t)
	cookie, _ := adminLogin(t, h, "admin")
	fakeFFprobe(t)
	if err := h.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	roots, err := db.Libraries(ctx)
	if err != nil || len(roots) != 1 {
		t.Fatalf("libraries: %+v, %v", roots, err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(roots[0].Path, name), []byte(content+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() string {
		t.Helper()
		if err := h.scanner.Scan(ctx); err != nil {
			t.Fatal(err)
		}
		return adminRequest(h, http.MethodGet, "/admin/", cookie, nil).Body.String()
	}
	if strings.Contains(scan(), "could not be read") {
		t.Fatal("readable files were reported")
	}

	write("a<b>&.mp3", "bad")
	write("blank.mp3", "blank")
	write("killed.mp3", "killed")
	page := scan()
	for _, want := range []string{"2 audio files could not be read", "<li>a&lt;b&gt;&amp;.mp3</li>", "<li>blank.mp3</li>"} {
		if !strings.Contains(page, want) {
			t.Errorf("dashboard is missing %q", want)
		}
	}
	if strings.Contains(page, "<li>killed.mp3</li>") || strings.Contains(page, roots[0].Path) {
		t.Error("dashboard lists an interrupted check or the full library path")
	}

	write("a<b>&.mp3", "good")
	if err := os.Remove(filepath.Join(roots[0].Path, "blank.mp3")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(scan(), "could not be read") {
		t.Error("repaired or removed files are still listed")
	}

	for i := range maxUnreadable + 5 {
		write(fmt.Sprintf("bad%03d.mp3", i), "bad")
	}
	page = scan()
	if got := strings.Count(page, "<li>bad"); got != maxUnreadable || !strings.Contains(page, "205 audio files could not be read") {
		t.Errorf("listed %d files", got)
	}

	t.Setenv("PATH", t.TempDir())
	if strings.Contains(scan(), "could not be read") {
		t.Error("files were reported without ffprobe")
	}
}
