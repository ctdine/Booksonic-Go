package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

const (
	maxCoverBytes   = 5 << 20
	maxSearchBytes  = 1 << 20
	maxCoverResults = 12
)

var workKey = regexp.MustCompile(`^/works/OL[0-9]+W$`)
var archiveCoverPath = regexp.MustCompile(`^/download/(olcovers[0-9]+|l_covers_[0-9]+)/(olcovers[0-9]+-L|l_covers_[0-9]+_[0-9]+)\.zip/([0-9]+)-L\.jpg$`)
var archiveCoverHost = regexp.MustCompile(`^ia[0-9]+\.us\.archive\.org$`)
var errUnsafeOpenLibraryRedirect = errors.New("unsafe Open Library redirect")

type coverResult struct {
	CoverID int64
	Title   string
	Authors string
	Year    int
	Key     string
}

type coverProvider interface {
	Search(context.Context, string, string) ([]coverResult, error)
	Download(context.Context, int64) (library.SelectedCover, error)
}

type openLibrary struct {
	client     *http.Client
	mu         sync.Mutex
	nextSearch time.Time
}

func newOpenLibrary() *openLibrary {
	return &openLibrary{client: &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: checkOpenLibraryRedirect,
	}}
}

func checkOpenLibraryRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) >= 4 || req.URL.Scheme != "https" || req.URL.User != nil {
		return errUnsafeOpenLibraryRedirect
	}
	if req.URL.Host == via[0].URL.Host {
		return nil
	}
	if via[0].URL.Host != "covers.openlibrary.org" {
		return errUnsafeOpenLibraryRedirect
	}
	original := strings.TrimSuffix(strings.TrimPrefix(via[0].URL.Path, "/b/id/"), "-L.jpg")
	originalID, err := strconv.ParseInt(original, 10, 64)
	if err != nil || originalID <= 0 || via[0].URL.Path != "/b/id/"+original+"-L.jpg" {
		return errUnsafeOpenLibraryRedirect
	}
	if len(via) == 1 && req.URL.Host == "archive.org" {
		match := archiveCoverPath.FindStringSubmatch(req.URL.Path)
		if len(match) == 4 && req.URL.RawQuery == "" {
			coverID, err := strconv.ParseInt(match[3], 10, 64)
			if err == nil && coverID == originalID {
				return nil
			}
		}
	}
	if len(via) == 2 && via[1].URL.Host == "archive.org" && archiveCoverHost.MatchString(req.URL.Host) &&
		req.URL.Path == "/view_archive.php" {
		parts := archiveCoverPath.FindStringSubmatch(via[1].URL.Path)
		query := req.URL.Query()
		if len(parts) == 4 && len(query) == 2 && len(query["archive"]) == 1 && len(query["file"]) == 1 &&
			query.Get("file") == parts[3]+"-L.jpg" &&
			strings.HasSuffix(query.Get("archive"), "/items/"+parts[1]+"/"+parts[2]+".zip") {
			return nil
		}
	}
	return errUnsafeOpenLibraryRedirect
}

func (p *openLibrary) request(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fmt.Errorf("create Open Library request: %w", err)
	}
	req.Header.Set("User-Agent", "Booksonic-Go (https://github.com/ctdine/Booksonic-Go)")
	resp, err := p.client.Do(req)
	if err != nil {
		// Network errors may contain the search URL; do not put search terms in logs.
		if errors.Is(err, errUnsafeOpenLibraryRedirect) {
			return nil, errUnsafeOpenLibraryRedirect
		}
		return nil, errors.New("Open Library request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Open Library returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read Open Library response: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, errors.New("Open Library response exceeds size limit")
	}
	return data, nil
}

func (p *openLibrary) Search(ctx context.Context, title, author string) ([]coverResult, error) {
	p.mu.Lock()
	if wait := time.Until(p.nextSearch); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			p.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	p.nextSearch = time.Now().Add(time.Second)
	p.mu.Unlock()

	query := url.Values{
		"title": {title}, "limit": {strconv.Itoa(maxCoverResults)},
		"fields": {"key,title,author_name,first_publish_year,cover_i"},
	}
	if author != "" {
		query.Set("author", author)
	}
	data, err := p.request(ctx, "https://openlibrary.org/search.json?"+query.Encode(), maxSearchBytes)
	if err != nil {
		return nil, err
	}
	var response struct {
		Docs []struct {
			Key     string   `json:"key"`
			Title   string   `json:"title"`
			Authors []string `json:"author_name"`
			Year    int      `json:"first_publish_year"`
			CoverID int64    `json:"cover_i"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("decode Open Library search response: %w", err)
	}
	results := make([]coverResult, 0, maxCoverResults)
	for _, doc := range response.Docs {
		if doc.CoverID <= 0 {
			continue
		}
		key := ""
		if workKey.MatchString(doc.Key) {
			key = doc.Key
		}
		results = append(results, coverResult{
			CoverID: doc.CoverID, Title: doc.Title, Authors: strings.Join(doc.Authors, ", "), Year: doc.Year, Key: key,
		})
		if len(results) == maxCoverResults {
			break
		}
	}
	return results, nil
}

func (p *openLibrary) Download(ctx context.Context, id int64) (library.SelectedCover, error) {
	if id <= 0 {
		return library.SelectedCover{}, errors.New("invalid cover ID")
	}
	address := "https://covers.openlibrary.org/b/id/" + strconv.FormatInt(id, 10) + "-L.jpg?default=false"
	data, err := p.request(ctx, address, maxCoverBytes)
	if err != nil {
		return library.SelectedCover{}, err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || config.Width <= 0 || config.Height <= 0 ||
		config.Width > 4000 || config.Height > 4000 || int64(config.Width)*int64(config.Height) > 16000000 {
		return library.SelectedCover{}, errors.New("Open Library returned an invalid or oversized JPEG image")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return library.SelectedCover{}, errors.New("Open Library returned a damaged JPEG image")
	}
	return library.SelectedCover{Data: data, ContentType: "image/jpeg"}, nil
}
