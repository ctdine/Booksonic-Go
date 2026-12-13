package server

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChapterDurationsInResponses(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not installed")
	}
	root := t.TempDir()
	for _, extension := range []string{"mp3", "m4b", "wav"} {
		path := filepath.Join(root, "chapter."+extension)
		cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=3", path)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s fixture: %v: %s", extension, err, output)
		}
	}
	handler, _, database := newTestHandlerWithLibraryAndStore(t, root)
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			response := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f="+format)
			var result apiResponse
			if format == "json" {
				var envelope responseEnvelope
				if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				result = envelope.Response
			} else if err := xml.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || result.Indexes == nil || len(result.Indexes.Child) != 3 {
				t.Fatalf("unexpected index: HTTP %d: %s", response.Code, response.Body.String())
			}
			for _, chapter := range result.Indexes.Child {
				if chapter.Duration == nil || *chapter.Duration != 3 {
					t.Errorf("%s duration = %v, want 3 seconds", chapter.Suffix, chapter.Duration)
				}
				persisted, err := database.ItemByID(t.Context(), chapter.ID)
				if err != nil || persisted.Duration == nil || *persisted.Duration != 3 {
					t.Errorf("stored duration = %+v, %v", persisted.Duration, err)
				}
			}
			rootID, err := database.Libraries(t.Context())
			if err != nil || len(rootID) != 1 {
				t.Fatal("missing root", err)
			}
			directory := request(handler, http.MethodGet, fmt.Sprintf("/rest/getMusicDirectory?u=listener&p=test-password&f=%s&id=%d", format, rootID[0].ID))
			if format == "json" && !strings.Contains(directory.Body.String(), `"duration":3`) ||
				format == "xml" && !strings.Contains(directory.Body.String(), `duration="3"`) {
				t.Fatalf("duration missing from directory: %s", directory.Body.String())
			}
			search := request(handler, http.MethodGet, "/rest/search2?u=listener&p=test-password&query=chapter&f="+format)
			if format == "json" && !strings.Contains(search.Body.String(), `"duration":3`) ||
				format == "xml" && !strings.Contains(search.Body.String(), `duration="3"`) {
				t.Fatalf("duration missing from search: %s", search.Body.String())
			}
		})
	}
}
