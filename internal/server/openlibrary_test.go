package server

import (
	"context"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type localTransport struct {
	target *url.URL
}

func (t localTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	address := *req.URL
	address.Scheme, address.Host = t.target.Scheme, t.target.Host
	copy.URL = &address
	copy.Host = req.URL.Host
	return http.DefaultTransport.RoundTrip(copy)
}

func TestOpenLibrarySearchAndDownload(t *testing.T) {
	cover := testJPEG(t, 3, 3, color.RGBA{R: 80, A: 255})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "Booksonic-Go") {
			t.Error("missing application User-Agent")
		}
		switch {
		case r.Host == "openlibrary.org" && r.URL.Path == "/search.json":
			if r.URL.Query().Get("title") != "A & B" || r.URL.Query().Get("author") != "Writer" {
				t.Errorf("unexpected query: %v", r.URL.Query())
			}
			fmt.Fprint(w, `{"docs":[{"key":"/works/OL42W","title":"A match","author_name":["Writer"],"cover_i":42},{"key":"https://evil.test","title":"Bad key","cover_i":43},{"title":"No cover"}]}`)
		case r.Host == "covers.openlibrary.org" && r.URL.Path == "/b/id/42-L.jpg" && r.URL.Query().Get("default") == "false":
			_, _ = w.Write(cover)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	target, err := url.Parse(mock.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider := newOpenLibrary()
	provider.client.Transport = localTransport{target: target}
	results, err := provider.Search(context.Background(), "A & B", "Writer")
	if err != nil || len(results) != 2 || results[0].CoverID != 42 || results[0].Key != "/works/OL42W" || results[1].Key != "" {
		t.Fatalf("search: %+v, %v", results, err)
	}
	image, err := provider.Download(context.Background(), 42)
	if err != nil || string(image.Data) != string(cover) || image.ContentType != "image/jpeg" {
		t.Fatalf("download: %+v, %v", image, err)
	}
	if _, err := provider.Download(context.Background(), 0); err == nil {
		t.Fatal("accepted invalid cover ID")
	}
}

func TestOpenLibraryArchiveCoverRedirects(t *testing.T) {
	cover := testJPEG(t, 3, 3, color.Black)
	var visited []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visited = append(visited, r.Host)
		switch r.Host {
		case "covers.openlibrary.org":
			http.Redirect(w, r, "https://archive.org/download/l_covers_0008/l_covers_0008_23.zip/0008231991-L.jpg", http.StatusFound)
		case "archive.org":
			http.Redirect(w, r, "https://ia802809.us.archive.org/view_archive.php?archive=/18/items/l_covers_0008/l_covers_0008_23.zip&file=0008231991-L.jpg", http.StatusFound)
		case "ia802809.us.archive.org":
			_, _ = w.Write(cover)
		default:
			t.Errorf("unexpected redirect host: %s", r.Host)
			http.Error(w, "unexpected host", http.StatusBadRequest)
		}
	}))
	defer mock.Close()
	target, err := url.Parse(mock.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider := newOpenLibrary()
	provider.client.Transport = localTransport{target: target}
	image, err := provider.Download(context.Background(), 8231991)
	if err != nil || string(image.Data) != string(cover) || len(visited) != 3 {
		t.Fatalf("archive cover download: %v, visited %v", err, visited)
	}
}

func TestOpenLibraryRejectsUntrustedArchiveRedirects(t *testing.T) {
	initial, err := http.NewRequest(http.MethodGet, "https://covers.openlibrary.org/b/id/42-L.jpg?default=false", nil)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := http.NewRequest(http.MethodGet, "https://archive.org/download/olcovers24/olcovers24-L.zip/42-L.jpg", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		address string
		via     []*http.Request
	}{
		{"http://archive.org/download/olcovers24/olcovers24-L.zip/42-L.jpg", []*http.Request{initial}},
		{"https://archive.org.evil.test/download/olcovers24/olcovers24-L.zip/42-L.jpg", []*http.Request{initial}},
		{"https://archive.org/download/olcovers24/olcovers24-L.zip/43-L.jpg", []*http.Request{initial}},
		{"https://archive.org/download/private/file/42-L.jpg", []*http.Request{initial}},
		{"https://ia802809.us.archive.org/view_archive.php?archive=/18/items/olcovers24/olcovers24-L.zip&file=43-L.jpg", []*http.Request{initial, archive}},
		{"https://ia802809.us.archive.org.evil.test/view_archive.php?archive=/18/items/olcovers24/olcovers24-L.zip&file=42-L.jpg", []*http.Request{initial, archive}},
	} {
		req, err := http.NewRequest(http.MethodGet, test.address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkOpenLibraryRedirect(req, test.via); err == nil {
			t.Errorf("accepted unsafe redirect: %s", test.address)
		}
	}
}

func TestOpenLibraryRejectsUnsafeResponses(t *testing.T) {
	oversizedImage := testJPEG(t, 4001, 1, color.Black)
	var response string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch response {
		case "redirect":
			http.Redirect(w, r, "https://evil.example/cover", http.StatusFound)
		case "large":
			_, _ = io.WriteString(w, strings.Repeat("x", maxCoverBytes+1))
		case "dimensions":
			_, _ = w.Write(oversizedImage)
		case "invalid":
			_, _ = io.WriteString(w, "not an image")
		case "corrupt":
			valid := testJPEG(t, 8, 8, color.Black)
			_, _ = w.Write(valid[:len(valid)-4])
		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}

	}))
	defer mock.Close()
	target, err := url.Parse(mock.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider := newOpenLibrary()
	provider.client.Transport = localTransport{target: target}
	for _, response = range []string{"redirect", "large", "dimensions", "invalid", "corrupt", "error"} {
		if _, err := provider.Download(context.Background(), 42); err == nil {
			t.Errorf("accepted %s response", response)
		}
	}
}

func TestOpenLibrarySearchLimitsAndCancellation(t *testing.T) {
	requests := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		fmt.Fprint(w, `{"docs":[`)
		for i := 1; i <= 20; i++ {
			if i > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"title":"Book","cover_i":%d}`, i)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer mock.Close()
	target, err := url.Parse(mock.URL)
	if err != nil {
		t.Fatal(err)
	}
	provider := newOpenLibrary()
	provider.client.Transport = localTransport{target: target}
	results, err := provider.Search(context.Background(), "book", "")
	if err != nil || len(results) != maxCoverResults {
		t.Fatalf("search result limit: %d, %v", len(results), err)
	}
	provider.nextSearch = time.Now().Add(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider.Search(ctx, "another", ""); err == nil || requests != 1 {
		t.Fatalf("canceled search: %v, requests: %d", err, requests)
	}
}
