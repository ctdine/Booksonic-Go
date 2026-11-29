package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

func TestDownloadChapterAndRange(t *testing.T) {
	root := t.TempDir()
	content := bytes.Repeat([]byte("abcd"), 64)
	const filename = "chapter \u00e9.mp3"
	if err := os.WriteFile(filepath.Join(root, filename), content, 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	indexResponse := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexes responseEnvelope
	if err := json.Unmarshal(indexResponse.Body.Bytes(), &indexes); err != nil {
		t.Fatal(err)
	}
	if indexes.Response.Indexes == nil || len(indexes.Response.Indexes.Child) != 1 {
		t.Fatalf("missing test chapter: %s", indexResponse.Body.String())
	}
	target := fmt.Sprintf("/rest/download?id=%d&u=listener&p=test-password&f=json&format=opus&maxBitRate=64", indexes.Response.Indexes.Child[0].ID)
	response := request(handler, http.MethodGet, target)
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), content) {
		t.Fatalf("download returned HTTP %d and %d bytes, want original audio", response.Code, response.Body.Len())
	}
	if got := response.Header().Get("Content-Type"); got != "application/x-download" {
		t.Fatalf("Content-Type = %q, want application/x-download", got)
	}
	disposition, params, err := mime.ParseMediaType(response.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != filename {
		t.Fatalf("unexpected Content-Disposition: %q, %v", response.Header().Get("Content-Disposition"), err)
	}

	rangeRequest := httptest.NewRequest(http.MethodGet, target, nil)
	rangeRequest.RemoteAddr = "192.0.2.10:12345"
	rangeRequest.Header.Set("Range", "bytes=10-109")
	partial := httptest.NewRecorder()
	handler.ServeHTTP(partial, rangeRequest)
	if partial.Code != http.StatusPartialContent || partial.Header().Get("Content-Range") != "bytes 10-109/256" ||
		!bytes.Equal(partial.Body.Bytes(), content[10:110]) {
		t.Fatalf("download range: HTTP %d, Content-Range %q, %d bytes", partial.Code, partial.Header().Get("Content-Range"), partial.Body.Len())
	}
	head := request(handler, http.MethodHead, target)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD download returned HTTP %d with %d body bytes", head.Code, head.Body.Len())
	}
}

func TestDownloadRequiresLoginAndValidID(t *testing.T) {
	handler, _ := newTestHandlerWithLibrary(t, t.TempDir())
	tests := []struct {
		name   string
		target string
		code   int
	}{
		{"no login", "/rest/download?id=1&f=json", 40},
		{"missing chapter", "/rest/download?id=999&u=listener&p=test-password&f=json", 70},
		{"parent path as ID", "/rest/download?id=" + url.QueryEscape("../outside.mp3") + "&u=listener&p=test-password&f=json", 10},
		{"absolute path as ID", "/rest/download?id=" + url.QueryEscape("/outside.mp3") + "&u=listener&p=test-password&f=json", 10},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := request(handler, http.MethodGet, test.target)
			var envelope responseEnvelope
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("invalid error response (HTTP %d): %s", response.Code, response.Body.String())
			}
			if response.Code != http.StatusOK || envelope.Response.Status != "failed" ||
				envelope.Response.Error == nil || envelope.Response.Error.Code != test.code {
				t.Fatalf("unexpected download error: HTTP %d, %+v", response.Code, envelope.Response)
			}
		})
	}
}

func TestDownloadRejectsFilesOutsideLibrary(t *testing.T) {
	for _, kind := range []string{"parent traversal", "absolute path", "outside symlink"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "library")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(base, "outside.mp3")
			const outsideContent = "outside-library-audio"
			if err := os.WriteFile(outside, []byte(outsideContent), 0600); err != nil {
				t.Fatal(err)
			}
			path := outside
			switch kind {
			case "parent traversal":
				path = root + string(filepath.Separator) + ".." + string(filepath.Separator) + "outside.mp3"
			case "outside symlink":
				path = filepath.Join(root, "linked.mp3")
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			}
			handler, _, database := newTestHandlerWithLibraryAndStore(t, root)
			rootID, err := database.SaveScan(context.Background(), root, []library.Item{
				{Path: root, Name: "library", Title: "library", IsRoot: true, IsDir: true},
				{Path: path, ParentPath: root, Name: "chapter.mp3", Title: "chapter"},
			})
			if err != nil {
				t.Fatal(err)
			}
			children, err := database.Children(context.Background(), rootID)
			if err != nil || len(children) != 1 {
				t.Fatalf("could not set up catalog entry: %v, %+v", err, children)
			}
			target := fmt.Sprintf("/rest/download?id=%d&u=listener&p=test-password&f=json", children[0].ID)
			response := request(handler, http.MethodGet, target)
			if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), outsideContent) {
				t.Fatalf("unsafe path returned HTTP %d, body %q", response.Code, response.Body.String())
			}
		})
	}
}
