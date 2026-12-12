package server

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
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
	"sync"
	"testing"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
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

func TestBrowseAndSearchCatalogEntries(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Alex Example", "The Quiet Voyage")
	if err := os.MkdirAll(book, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "01 - Chapter 1.mp3"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Standalone Chapter.mp3"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	handler, _ := newTestHandlerWithLibrary(t, root)
	indexResult := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexesEnvelope responseEnvelope
	if err := json.Unmarshal(indexResult.Body.Bytes(), &indexesEnvelope); err != nil {
		t.Fatal(err)
	}
	if indexResult.Code != http.StatusOK || indexesEnvelope.Response.Indexes == nil {
		t.Fatalf("getIndexes response: HTTP %d, %+v", indexResult.Code, indexesEnvelope.Response)
	}
	if len(indexesEnvelope.Response.Indexes.Index) != 1 ||
		indexesEnvelope.Response.Indexes.Index[0].Artist[0].Name != "Alex Example" {
		t.Fatalf("unexpected author indexes: %+v", indexesEnvelope.Response.Indexes.Index)
	}
	if len(indexesEnvelope.Response.Indexes.Child) != 1 ||
		indexesEnvelope.Response.Indexes.Child[0].Title != "Standalone Chapter" {
		t.Fatalf("unexpected root-level chapters: %+v", indexesEnvelope.Response.Indexes.Child)
	}

	for _, test := range []struct {
		query string
		check func(*testing.T, *searchResult2Response)
	}{
		{
			query: "Alex",
			check: func(t *testing.T, result *searchResult2Response) {
				if len(result.Artist) != 1 || result.Artist[0].Name != "Alex Example" {
					t.Fatalf("unexpected author search results: %+v", result.Artist)
				}
			},
		},
		{
			query: "Voyage",
			check: func(t *testing.T, result *searchResult2Response) {
				if len(result.Album) != 1 || result.Album[0].Title != "The Quiet Voyage" {
					t.Fatalf("unexpected book search results: %+v", result.Album)
				}
			},
		},
		{
			query: "Chapter",
			check: func(t *testing.T, result *searchResult2Response) {
				if len(result.Song) != 2 {
					t.Fatalf("unexpected chapter search results: %+v", result.Song)
				}
				if len(result.Album) != 0 {
					t.Fatalf("loose chapters were treated as books: %+v", result.Album)
				}
			},
		},
	} {
		target := "/rest/search2?u=listener&p=test-password&f=json&query=" + url.QueryEscape(test.query)
		response := request(handler, http.MethodGet, target)
		var envelope responseEnvelope
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || envelope.Response.SearchResult == nil {
			t.Fatalf("search2(%q): HTTP %d, %+v", test.query, response.Code, envelope.Response)
		}
		test.check(t, envelope.Response.SearchResult)
	}
}

func TestDownloadChapterListsFileSuffix(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "Part.mp3"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Chapter.MP3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	folders := request(handler, http.MethodGet, "/rest/getMusicFolders?u=listener&p=test-password&f=json")
	var folderResponse responseEnvelope
	if err := json.Unmarshal(folders.Body.Bytes(), &folderResponse); err != nil {
		t.Fatal(err)
	}
	if folderResponse.Response.MusicFolders == nil || len(folderResponse.Response.MusicFolders.MusicFolder) != 1 {
		t.Fatalf("unexpected folders: %s", folders.Body.String())
	}
	id := folderResponse.Response.MusicFolders.MusicFolder[0].ID

	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			response := request(handler, http.MethodGet, fmt.Sprintf(
				"/rest/getMusicDirectory?u=listener&p=test-password&id=%d&f=%s", id, format))
			var result struct {
				Directory struct {
					Children []struct {
						Title  string `json:"title" xml:"title,attr"`
						Suffix string `json:"suffix" xml:"suffix,attr"`
					} `json:"child" xml:"child"`
				} `json:"directory" xml:"directory"`
			}
			var err error
			if format == "json" {
				var envelope struct {
					Response json.RawMessage `json:"subsonic-response"`
				}
				err = json.Unmarshal(response.Body.Bytes(), &envelope)
				if err == nil {
					err = json.Unmarshal(envelope.Response, &result)
				}
			} else {
				err = xml.Unmarshal(response.Body.Bytes(), &result)
			}
			if err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || len(result.Directory.Children) != 2 {
				t.Fatalf("unexpected directory response: HTTP %d: %s", response.Code, response.Body.String())
			}
			for _, child := range result.Directory.Children {
				switch child.Title {
				case "Chapter":
					if child.Suffix != "mp3" {
						t.Errorf("chapter suffix = %q, want mp3", child.Suffix)
					}
				case "Part.mp3":
					if child.Suffix != "" {
						t.Errorf("directory suffix = %q, want none", child.Suffix)
					}
				default:
					t.Errorf("unexpected child title %q", child.Title)
				}
			}
		})
	}
}

func TestDownloadChapterListsRelativePathAndSize(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Author", "Book")
	if err := os.MkdirAll(book, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "Chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	indexes := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexResponse responseEnvelope
	if err := json.Unmarshal(indexes.Body.Bytes(), &indexResponse); err != nil {
		t.Fatal(err)
	}
	if indexResponse.Response.Indexes == nil || len(indexResponse.Response.Indexes.Index) != 1 ||
		len(indexResponse.Response.Indexes.Index[0].Artist) != 1 {
		t.Fatalf("unexpected indexes: %s", indexes.Body.String())
	}
	authorID := indexResponse.Response.Indexes.Index[0].Artist[0].ID
	author := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/getMusicDirectory?u=listener&p=test-password&f=json&id=%d", authorID))
	var authorResponse responseEnvelope
	if err := json.Unmarshal(author.Body.Bytes(), &authorResponse); err != nil {
		t.Fatal(err)
	}
	if authorResponse.Response.Directory == nil || len(authorResponse.Response.Directory.Child) != 1 {
		t.Fatalf("unexpected author directory: %s", author.Body.String())
	}
	bookID := authorResponse.Response.Directory.Child[0].ID

	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			response := request(handler, http.MethodGet, fmt.Sprintf(
				"/rest/getMusicDirectory?u=listener&p=test-password&id=%d&f=%s", bookID, format))
			var result struct {
				Directory struct {
					Children []struct {
						Path string `json:"path" xml:"path,attr"`
						Size int64  `json:"size" xml:"size,attr"`
					} `json:"child" xml:"child"`
				} `json:"directory" xml:"directory"`
			}
			var err error
			if format == "json" {
				var envelope struct {
					Response json.RawMessage `json:"subsonic-response"`
				}
				err = json.Unmarshal(response.Body.Bytes(), &envelope)
				if err == nil {
					err = json.Unmarshal(envelope.Response, &result)
				}
			} else {
				err = xml.Unmarshal(response.Body.Bytes(), &result)
			}
			if err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || len(result.Directory.Children) != 1 {
				t.Fatalf("unexpected directory response: HTTP %d: %s", response.Code, response.Body.String())
			}
			child := result.Directory.Children[0]
			if child.Path != "Author/Book/Chapter.mp3" || child.Size != 5 {
				t.Errorf("chapter path = %q and size = %d, want relative path and 5 bytes", child.Path, child.Size)
			}
		})
	}
}

func TestCoverArtIsListedAndServedFromLibrary(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Alex Example", "The Quiet Voyage")
	if err := os.MkdirAll(book, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "01 - Chapter 1.mp3"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var imageBytes bytes.Buffer
	cover := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			cover.Set(x, y, color.RGBA{R: 30, G: 90, B: 150, A: 255})
		}
	}
	if err := jpeg.Encode(&imageBytes, cover, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "cover.jpg"), imageBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	handler, _ := newTestHandlerWithLibrary(t, root)
	indexes := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexesEnvelope responseEnvelope
	if err := json.Unmarshal(indexes.Body.Bytes(), &indexesEnvelope); err != nil {
		t.Fatal(err)
	}
	if indexes.Code != http.StatusOK || indexesEnvelope.Response.Indexes == nil ||
		len(indexesEnvelope.Response.Indexes.Index) == 0 || len(indexesEnvelope.Response.Indexes.Index[0].Artist) == 0 {
		t.Fatalf("getIndexes did not return an author: HTTP %d, %+v", indexes.Code, indexesEnvelope.Response)
	}
	authorID := indexesEnvelope.Response.Indexes.Index[0].Artist[0].ID

	authorResponse := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/getMusicDirectory?u=listener&p=test-password&f=json&id=%d", authorID,
	))
	var authorEnvelope responseEnvelope
	if err := json.Unmarshal(authorResponse.Body.Bytes(), &authorEnvelope); err != nil {
		t.Fatal(err)
	}
	if authorResponse.Code != http.StatusOK || authorEnvelope.Response.Directory == nil ||
		len(authorEnvelope.Response.Directory.Child) == 0 {
		t.Fatalf("getMusicDirectory did not return a book: HTTP %d, %+v", authorResponse.Code, authorEnvelope.Response)
	}
	bookEntry := authorEnvelope.Response.Directory.Child[0]
	if bookEntry.CoverArt == "" {
		t.Fatal("book response did not include its cover art ID")
	}

	bookResponse := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/getMusicDirectory?u=listener&p=test-password&f=json&id=%d", bookEntry.ID,
	))
	var bookEnvelope responseEnvelope
	if err := json.Unmarshal(bookResponse.Body.Bytes(), &bookEnvelope); err != nil {
		t.Fatal(err)
	}
	if bookResponse.Code != http.StatusOK || bookEnvelope.Response.Directory == nil ||
		len(bookEnvelope.Response.Directory.Child) == 0 {
		t.Fatalf("getMusicDirectory did not return a chapter: HTTP %d, %+v", bookResponse.Code, bookEnvelope.Response)
	}
	chapter := bookEnvelope.Response.Directory.Child[0]
	if chapter.CoverArt == "" {
		t.Fatal("chapter response did not inherit its book's cover art ID")
	}

	coverResponse := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/getCoverArt?u=listener&p=test-password&id=%s", url.QueryEscape(bookEntry.CoverArt),
	))
	if coverResponse.Code != http.StatusOK {
		t.Fatalf("getCoverArt status = %d, want 200: %s", coverResponse.Code, coverResponse.Body.String())
	}
	if got := coverResponse.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("cover Content-Type = %q, want image/jpeg", got)
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(coverResponse.Body.Bytes())); err != nil {
		t.Fatalf("cover art response is not a valid image: %v", err)
	}
}

func TestCoverArtUsesFallbackWhenMissing(t *testing.T) {
	handler, _ := newTestHandler(t)
	response := request(handler, http.MethodGet, "/rest/getCoverArt?u=listener&p=test-password")
	if response.Code != http.StatusOK {
		t.Fatalf("fallback cover status = %d, want 200", response.Code)
	}
	if response.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("fallback Content-Type = %q, want image/png", response.Header().Get("Content-Type"))
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(response.Body.Bytes())); err != nil {
		t.Fatalf("fallback cover is not a valid image: %v", err)
	}
}

func TestStreamServesAudioAndHonorsByteRanges(t *testing.T) {
	root := t.TempDir()
	content := bytes.Repeat([]byte("abcd"), 64)
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), content, 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)

	indexResponse := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexes responseEnvelope
	if err := json.Unmarshal(indexResponse.Body.Bytes(), &indexes); err != nil {
		t.Fatal(err)
	}
	if indexResponse.Code != http.StatusOK || indexes.Response.Indexes == nil || len(indexes.Response.Indexes.Child) != 1 {
		t.Fatalf("getIndexes response: HTTP %d, %+v", indexResponse.Code, indexes.Response)
	}
	id := indexes.Response.Indexes.Child[0].ID
	target := fmt.Sprintf("/rest/stream?id=%d&format=raw&u=listener&p=test-password&f=json", id)

	full := request(handler, http.MethodGet, target)
	if full.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200: %s", full.Code, full.Body.String())
	}
	if !bytes.Equal(full.Body.Bytes(), content) {
		t.Fatalf("streamed %d bytes, want %d", full.Body.Len(), len(content))
	}
	if full.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", full.Header().Get("Accept-Ranges"))
	}

	rangeRequest := httptest.NewRequest(http.MethodGet, target, nil)
	rangeRequest.RemoteAddr = "192.0.2.10:12345"
	rangeRequest.Header.Set("Range", "bytes=10-109")
	rangeResponse := httptest.NewRecorder()
	handler.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206: %s", rangeResponse.Code, rangeResponse.Body.String())
	}
	if got, want := rangeResponse.Header().Get("Content-Range"), "bytes 10-109/256"; got != want {
		t.Fatalf("Content-Range = %q, want %q", got, want)
	}
	if !bytes.Equal(rangeResponse.Body.Bytes(), content[10:110]) {
		t.Fatalf("range body = %q, want requested byte slice", rangeResponse.Body.Bytes())
	}

	head := request(handler, http.MethodHead, target)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD stream returned HTTP %d with %d body bytes", head.Code, head.Body.Len())
	}
}

func TestConcurrentAudioTransfersAreLimited(t *testing.T) {
	root := t.TempDir()
	content := bytes.Repeat([]byte("abcd"), 64)
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), content, 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	restHandler := handler.(*RESTHandler)

	indexResponse := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexes responseEnvelope
	if err := json.Unmarshal(indexResponse.Body.Bytes(), &indexes); err != nil {
		t.Fatal(err)
	}
	if indexes.Response.Indexes == nil || len(indexes.Response.Indexes.Child) != 1 {
		t.Fatalf("getIndexes response: %s", indexResponse.Body.String())
	}
	target := fmt.Sprintf("/rest/stream?id=%d&format=raw&u=listener&p=test-password", indexes.Response.Indexes.Child[0].ID)

	const activeTransfers = 8
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	entered := make(chan struct{}, activeTransfers)
	done := make(chan struct{}, activeTransfers)
	for i := 0; i < activeTransfers; i++ {
		go func() {
			writer := &blockingAudioWriter{
				header:  make(http.Header),
				entered: entered,
				release: release,
			}
			restHandler.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, target, nil))
			done <- struct{}{}
		}()
	}
	for i := 0; i < activeTransfers; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("audio transfers did not start")
		}
	}

	rejected := request(handler, http.MethodGet, target)
	if rejected.Code != http.StatusServiceUnavailable {
		t.Fatalf("transfer at capacity returned HTTP %d, want %d", rejected.Code, http.StatusServiceUnavailable)
	}

	close(release)
	for i := 0; i < activeTransfers; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("active audio transfer did not finish")
		}
	}
}

type blockingAudioWriter struct {
	header  http.Header
	entered chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func (w *blockingAudioWriter) Header() http.Header { return w.header }

func (*blockingAudioWriter) WriteHeader(int) {}

func (w *blockingAudioWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		w.entered <- struct{}{}
		<-w.release
	})
	return len(p), nil
}

func TestBookmarkCreateGetAndDelete(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)

	indexResult := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var indexesEnvelope responseEnvelope
	if err := json.Unmarshal(indexResult.Body.Bytes(), &indexesEnvelope); err != nil {
		t.Fatal(err)
	}
	if indexResult.Code != http.StatusOK || indexesEnvelope.Response.Indexes == nil || len(indexesEnvelope.Response.Indexes.Child) != 1 {
		t.Fatalf("getIndexes response: HTTP %d, %+v", indexResult.Code, indexesEnvelope.Response)
	}
	id := indexesEnvelope.Response.Indexes.Child[0].ID

	getBefore := request(handler, http.MethodGet, "/rest/getBookmarks?u=listener&p=test-password&f=json")
	var beforeEnvelope responseEnvelope
	if err := json.Unmarshal(getBefore.Body.Bytes(), &beforeEnvelope); err != nil {
		t.Fatal(err)
	}
	if getBefore.Code != http.StatusOK || beforeEnvelope.Response.Bookmarks == nil || len(beforeEnvelope.Response.Bookmarks.Bookmark) != 0 {
		t.Fatalf("unexpected bookmarks before create: HTTP %d, %+v", getBefore.Code, beforeEnvelope.Response)
	}

	create := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/createBookmark?u=listener&p=test-password&f=json&id=%d&position=750&comment=apitest",
		id,
	))
	if create.Code != http.StatusOK {
		t.Fatalf("create bookmark status = %d: %s", create.Code, create.Body.String())
	}

	getAfter := request(handler, http.MethodGet, "/rest/getBookmarks?u=listener&p=test-password&f=json")
	var afterEnvelope responseEnvelope
	if err := json.Unmarshal(getAfter.Body.Bytes(), &afterEnvelope); err != nil {
		t.Fatal(err)
	}
	if getAfter.Code != http.StatusOK || afterEnvelope.Response.Bookmarks == nil ||
		len(afterEnvelope.Response.Bookmarks.Bookmark) != 1 ||
		afterEnvelope.Response.Bookmarks.Bookmark[0].Position != 750 ||
		afterEnvelope.Response.Bookmarks.Bookmark[0].Entry.ID != id {
		t.Fatalf("unexpected bookmark after create: HTTP %d, %+v", getAfter.Code, afterEnvelope.Response)
	}

	del := request(handler, http.MethodGet, fmt.Sprintf(
		"/rest/deleteBookmark?u=listener&p=test-password&f=json&id=%d",
		id,
	))
	if del.Code != http.StatusOK {
		t.Fatalf("delete bookmark status = %d: %s", del.Code, del.Body.String())
	}
	getDeleted := request(handler, http.MethodGet, "/rest/getBookmarks?u=listener&p=test-password&f=json")
	var deletedEnvelope responseEnvelope
	if err := json.Unmarshal(getDeleted.Body.Bytes(), &deletedEnvelope); err != nil {
		t.Fatal(err)
	}
	if getDeleted.Code != http.StatusOK || deletedEnvelope.Response.Bookmarks == nil ||
		len(deletedEnvelope.Response.Bookmarks.Bookmark) != 0 {
		t.Fatalf("deleted bookmark remained: HTTP %d, %+v", getDeleted.Code, deletedEnvelope.Response)
	}
}

type streamBarrierWriter struct {
	header  http.Header
	started chan struct{}
	release <-chan struct{}
}

func (w *streamBarrierWriter) Header() http.Header {
	return w.header
}

func (*streamBarrierWriter) WriteHeader(int) {}

func (w *streamBarrierWriter) Write(data []byte) (int, error) {
	w.started <- struct{}{}
	<-w.release
	return len(data), nil
}

func TestConcurrentStreamsLimitedPerUser(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "chapter.mp3"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	indexes := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var response responseEnvelope
	if err := json.Unmarshal(indexes.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Response.Indexes == nil || len(response.Response.Indexes.Child) != 1 {
		t.Fatalf("missing test chapter: %s", indexes.Body.String())
	}
	target := fmt.Sprintf("/rest/download?id=%d&u=listener&p=test-password&f=json", response.Response.Indexes.Child[0].ID)

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	var requests sync.WaitGroup
	for range 10 {
		writer := &streamBarrierWriter{header: make(http.Header), started: make(chan struct{}, 1), release: release}
		requests.Add(1)
		go func() {
			defer requests.Done()
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.RemoteAddr = "192.0.2.10:12345"
			handler.ServeHTTP(writer, req)
		}()
		select {
		case <-writer.started:
		case <-time.After(5 * time.Second):
			releaseAll()
			requests.Wait()
			t.Fatal("an expected stream did not reach its response writer")
		}
	}

	overLimit := request(handler, http.MethodGet, target)
	releaseAll()
	requests.Wait()
	if overLimit.Code != http.StatusServiceUnavailable {
		t.Fatalf("11th simultaneous stream returned HTTP %d, want 503", overLimit.Code)
	}
}

func newTestHandler(t *testing.T) (http.Handler, *auth.Authenticator) {
	return newTestHandlerWithLibrary(t, "")
}

func newTestHandlerWithLibrary(t *testing.T, libraryRoot string) (http.Handler, *auth.Authenticator) {
	handler, authenticator, _ := newTestHandlerWithLibraryAndStore(t, libraryRoot)
	return handler, authenticator
}

func newTestHandlerWithLibraryAndStore(t *testing.T, libraryRoot string) (http.Handler, *auth.Authenticator, *store.SQLite) {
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
	var scanner *library.Scanner
	if libraryRoot != "" {
		scanner, err = library.NewScanner(libraryRoot, database, log.New(io.Discard, "", 0))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := scanner.Close(); err != nil {
				t.Errorf("close scanner: %v", err)
			}
		})
		if err := scanner.Scan(ctx); err != nil {
			t.Fatal(err)
		}
	}
	handler, err := NewRESTHandler(authenticator, scanner, database, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	return handler, authenticator, database
}

func request(handler http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "192.0.2.10:12345"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}
