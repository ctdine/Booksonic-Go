package server

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestGetSong(t *testing.T) {
	root := t.TempDir()
	chapter, err := os.ReadFile(filepath.Join("..", "..", "testdata", "library", "Alex Example", "The Quiet Voyage", "01 - Chapter 1.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), chapter, 0600); err != nil {
		t.Fatal(err)
	}
	handler, _, database := newTestHandlerWithLibraryAndStore(t, root)
	roots, err := database.Libraries(t.Context())
	if err != nil || len(roots) != 1 {
		t.Fatalf("find library root: %+v, %v", roots, err)
	}
	items, err := database.Children(t.Context(), roots[0].ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("find chapter: %+v, %v", items, err)
	}
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			read := func(path string) apiResponse {
				t.Helper()
				response := request(handler, http.MethodGet, path)
				if response.Code != http.StatusOK {
					t.Fatalf("HTTP %d: %s", response.Code, response.Body.String())
				}
				if format == "json" {
					var envelope responseEnvelope
					if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
						t.Fatal(err)
					}
					return envelope.Response
				}
				var result apiResponse
				if err := xml.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			params := "?u=listener&p=test-password&f=" + format
			success := read(fmt.Sprintf("/rest/getSong.view%s&id=%d", params, items[0].ID))
			if success.Status != "ok" || success.Song == nil || success.Song.ID != items[0].ID ||
				success.Song.Title != items[0].Title || success.Song.IsDir || success.Song.Path != "chapter.mp3" ||
				success.Song.Size == nil || *success.Song.Size != int64(len(chapter)) {
				t.Fatalf("unexpected song response: %+v", success)
			}
			if items[0].Duration != nil && (success.Song.Duration == nil || *success.Song.Duration != *items[0].Duration) {
				t.Fatalf("duration not included: %+v", success.Song)
			}
			for _, id := range []int64{-1, roots[0].ID} {
				result := read(fmt.Sprintf("/rest/getSong%s&id=%d", params, id))
				if result.Status != "failed" || result.Error == nil || result.Error.Code != 70 || result.Error.Message == "" {
					t.Fatalf("missing or directory ID %d: %+v", id, result)
				}
			}
			for _, id := range []string{"", "&id=invalid"} {
				result := read("/rest/getSong" + params + id)
				if result.Status != "failed" || result.Error == nil || result.Error.Code != 10 {
					t.Fatalf("invalid parameter %q: %+v", id, result)
				}
			}
			unauthorized := read(fmt.Sprintf("/rest/getSong?u=listener&p=wrong&f=%s&id=%d", format, items[0].ID))
			if unauthorized.Status != "failed" || unauthorized.Error == nil || unauthorized.Error.Code != 40 {
				t.Fatalf("unauthorized getSong: %+v", unauthorized)
			}
		})
	}
}
