package apitests

import (
	"bytes"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type apiError struct {
	Code    int    `json:"code" xml:"code,attr"`
	Message string `json:"message" xml:"message,attr"`
}

type identifier string

func (id *identifier) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*id = identifier(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*id = identifier(number.String())
	return nil
}

func (id *identifier) UnmarshalXMLAttr(attr xml.Attr) error {
	*id = identifier(attr.Value)
	return nil
}

type entry struct {
	ID       identifier `json:"id" xml:"id,attr"`
	Name     string     `json:"name" xml:"name,attr"`
	Title    string     `json:"title" xml:"title,attr"`
	IsDir    bool       `json:"isDir" xml:"isDir,attr"`
	CoverArt identifier `json:"coverArt" xml:"coverArt,attr"`
	Track    int        `json:"track" xml:"track,attr"`
}

type bookmark struct {
	Position int   `json:"position" xml:"position,attr"`
	Entry    entry `json:"entry" xml:"entry"`
}

type response struct {
	XMLName      xml.Name  `json:"-" xml:"subsonic-response"`
	Status       string    `json:"status" xml:"status,attr"`
	Error        *apiError `json:"error" xml:"error"`
	MusicFolders struct {
		Folders []entry `json:"musicFolder" xml:"musicFolder"`
	} `json:"musicFolders" xml:"musicFolders"`
	Indexes struct {
		Indexes []struct {
			Artists []entry `json:"artist" xml:"artist"`
		} `json:"index" xml:"index"`
	} `json:"indexes" xml:"indexes"`
	Directory struct {
		Children []entry `json:"child" xml:"child"`
	} `json:"directory" xml:"directory"`
	SearchResult struct {
		Albums []entry `json:"album" xml:"album"`
	} `json:"searchResult2" xml:"searchResult2"`
	Bookmarks struct {
		Bookmarks []bookmark `json:"bookmark" xml:"bookmark"`
	} `json:"bookmarks" xml:"bookmarks"`
	ScanStatus *struct {
		Scanning bool `json:"scanning" xml:"scanning,attr"`
	} `json:"scanStatus" xml:"scanStatus"`
}

type client struct {
	base     *url.URL
	username string
	password string
	http     *http.Client
}

func newClient(t *testing.T, username, password string) *client {
	t.Helper()
	address := os.Getenv("BOOKSONIC_URL")
	if address == "" || username == "" || password == "" {
		t.Fatal("set BOOKSONIC_URL, BOOKSONIC_USER and BOOKSONIC_PASSWORD before running the tests")
	}
	base, err := url.Parse(address)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		t.Fatal("BOOKSONIC_URL must be an absolute HTTP(S) URL without a query or fragment")
	}
	return &client{base: base, username: username, password: password, http: &http.Client{Timeout: 30 * time.Second}}
}

func (c *client) request(t *testing.T, endpoint, format, auth string, params url.Values, headers http.Header) (int, http.Header, []byte) {
	t.Helper()
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + "/rest/" + endpoint
	query := url.Values{"v": {"1.15.0"}, "c": {"booksonic-go-apitests"}, "f": {format}}
	for key, values := range params {
		query[key] = append([]string(nil), values...)
	}
	switch auth {
	case "plain":
		query.Set("u", c.username)
		query.Set("p", c.password)
	case "wrong":
		query.Set("u", c.username)
		query.Set("p", c.password+"-incorrect")
	case "token":
		var random [12]byte
		if _, err := rand.Read(random[:]); err != nil {
			t.Fatalf("generate authentication salt: %v", err)
		}
		salt := hex.EncodeToString(random[:])
		sum := md5.Sum([]byte(c.password + salt))
		query.Set("u", c.username)
		query.Set("s", salt)
		query.Set("t", hex.EncodeToString(sum[:]))
	case "none":
	default:
		t.Fatalf("unknown authentication mode %q", auth)
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		t.Fatal("could not create API request")
	}
	req.Header = headers.Clone()
	res, err := c.http.Do(req)
	if err != nil {
		// Network errors can include the complete URL, including credentials.
		t.Fatalf("%s request failed; check the server address and connection", endpoint)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		t.Fatalf("read %s response: %v", endpoint, err)
	}
	return res.StatusCode, res.Header, body
}

func (c *client) api(t *testing.T, endpoint, format, auth string, params url.Values) response {
	t.Helper()
	status, _, body := c.request(t, endpoint, format, auth, params, nil)
	if status != http.StatusOK {
		t.Fatalf("%s: HTTP status %d, want 200", endpoint, status)
	}
	var result response
	var err error
	if format == "json" {
		var envelope struct {
			Response response `json:"subsonic-response"`
		}
		err = json.Unmarshal(body, &envelope)
		result = envelope.Response
	} else {
		err = xml.Unmarshal(body, &result)
	}
	if err != nil {
		t.Fatalf("%s: invalid %s response: %v", endpoint, format, err)
	}
	if result.Status != "ok" && result.Status != "failed" {
		t.Fatalf("%s: missing or invalid response status", endpoint)
	}
	if result.Status == "ok" || endpoint == "getSong" {
		c.record(t, endpoint+"."+format, body)
	}
	return result
}

func (c *client) record(t *testing.T, name string, body []byte) {
	t.Helper()
	if os.Getenv("BOOKSONIC_RECORD_GOLDEN") != "1" {
		return
	}
	for _, secret := range []string{c.password, os.Getenv("BOOKSONIC_SECOND_PASSWORD")} {
		if secret != "" && bytes.Contains(body, []byte(secret)) {
			t.Fatalf("refusing to record %s: response contains a test password", name)
		}
	}
	if err := os.MkdirAll("golden", 0755); err != nil {
		t.Fatalf("create example directory: %v", err)
	}
	if err := os.WriteFile("golden/"+name, body, 0644); err != nil {
		t.Fatalf("record example %s: %v", name, err)
	}
}

func (c *client) ok(t *testing.T, endpoint, format string, params url.Values) response {
	t.Helper()
	result := c.api(t, endpoint, format, "token", params)
	if result.Status != "ok" {
		if result.Error != nil {
			t.Fatalf("%s failed with API error %d: %s", endpoint, result.Error.Code, result.Error.Message)
		}
		t.Fatalf("%s failed without an API error", endpoint)
	}
	return result
}

func fixture(t *testing.T, c *client, format string) (entry, entry) {
	t.Helper()
	folders := c.ok(t, "getMusicFolders", format, nil).MusicFolders.Folders
	if len(folders) == 0 {
		t.Fatal("no library folders returned")
	}
	for _, folder := range folders {
		indexes := c.ok(t, "getIndexes", format, url.Values{"musicFolderId": {string(folder.ID)}}).Indexes.Indexes
		for _, group := range indexes {
			for _, author := range group.Artists {
				if author.Name != "Alex Example" || author.ID == "" {
					continue
				}
				books := c.ok(t, "getMusicDirectory", format, url.Values{"id": {string(author.ID)}}).Directory.Children
				for _, book := range books {
					if book.Title != "The Quiet Voyage" || !book.IsDir || book.ID == "" {
						continue
					}
					chapters := c.ok(t, "getMusicDirectory", format, url.Values{"id": {string(book.ID)}}).Directory.Children
					if len(chapters) != 3 {
						t.Fatalf("The Quiet Voyage has %d chapters, want 3", len(chapters))
					}
					for number := 1; number <= 3; number++ {
						found := false
						for _, chapter := range chapters {
							if chapter.Title == fmt.Sprintf("Chapter %d", number) && chapter.Track == number && chapter.ID != "" && !chapter.IsDir {
								found = true
							}
						}
						if !found {
							t.Fatalf("missing tagged chapter %d", number)
						}
					}
					for _, chapter := range chapters {
						if chapter.Track == 1 {
							return book, chapter
						}
					}
				}
			}
		}
	}
	t.Fatal("fixture Alex Example / The Quiet Voyage was not found in any library")
	return entry{}, entry{}
}

func TestAuthentication(t *testing.T) {
	c := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			for _, auth := range []string{"plain", "token"} {
				result := c.api(t, "ping", format, auth, nil)
				if result.Status != "ok" {
					t.Fatalf("%s authentication failed", auth)
				}
			}
			for _, auth := range []string{"wrong", "none"} {
				result := c.api(t, "ping", format, auth, nil)
				if result.Status != "failed" || result.Error == nil || result.Error.Message == "" {
					t.Fatalf("%s authentication should return a clean API error", auth)
				}
				if auth == "wrong" && result.Error.Code != 40 {
					t.Fatalf("wrong password: error code %d, want 40", result.Error.Code)
				}
			}
		})
	}
}

func TestLibraryAndSearch(t *testing.T) {
	c := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			c.ok(t, "startScan", format, nil)
			deadline := time.Now().Add(2 * time.Minute)
			for {
				status := c.ok(t, "getScanStatus", format, nil).ScanStatus
				if status == nil {
					t.Fatal("scan status missing")
				}
				if !status.Scanning {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("library scan did not finish in two minutes")
				}
				time.Sleep(time.Second)
			}
			fixture(t, c, format)
			result := c.ok(t, "search2", format, url.Values{"query": {"The Quiet Voyage"}})
			for _, album := range result.SearchResult.Albums {
				if album.Title == "The Quiet Voyage" {
					return
				}
			}
			t.Fatal("search did not return The Quiet Voyage")
		})
	}
}

func TestMedia(t *testing.T) {
	c := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			book, chapter := fixture(t, c, format)
			cover := book.CoverArt
			if cover == "" {
				cover = chapter.CoverArt
			}
			if cover == "" {
				t.Fatal("the test book has no cover-art ID")
			}
			status, _, body := c.request(t, "getCoverArt", format, "token", url.Values{"id": {string(cover)}}, nil)
			if status != http.StatusOK {
				t.Fatalf("cover art: HTTP %d", status)
			}
			if _, _, err := image.DecodeConfig(bytes.NewReader(body)); err != nil {
				t.Fatalf("cover art is not a valid image: %v", err)
			}
			c.record(t, "getCoverArt.bin", body)
			params := url.Values{"id": {string(chapter.ID)}, "format": {"raw"}}
			status, _, full := c.request(t, "stream", format, "token", params, nil)
			if status != http.StatusOK || len(full) < 128 {
				t.Fatalf("stream: HTTP %d, %d bytes", status, len(full))
			}
			c.record(t, "stream.bin", full)
			status, headers, partial := c.request(t, "stream", format, "token", params, http.Header{"Range": {"bytes=10-109"}})
			if status != http.StatusPartialContent || headers.Get("Content-Range") != fmt.Sprintf("bytes 10-109/%d", len(full)) || !bytes.Equal(partial, full[10:110]) {
				t.Fatalf("range stream: HTTP %d, Content-Range %q, %d bytes; expected bytes 10-109", status, headers.Get("Content-Range"), len(partial))
			}
			c.record(t, "stream-range.bin", partial)
			status, _, download := c.request(t, "download", format, "token", url.Values{"id": {string(chapter.ID)}}, nil)
			if status != http.StatusOK || !bytes.Equal(download, full) {
				t.Fatalf("download: HTTP %d or downloaded bytes differ from raw stream", status)
			}
			c.record(t, "download.bin", download)
		})
	}
}

func TestBookmark(t *testing.T) {
	c := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			_, chapter := fixture(t, c, format)
			params := url.Values{"id": {string(chapter.ID)}}
			find := func() (bookmark, bool) {
				for _, item := range c.ok(t, "getBookmarks", format, nil).Bookmarks.Bookmarks {
					if item.Entry.ID == chapter.ID {
						return item, true
					}
				}
				return bookmark{}, false
			}
			if _, exists := find(); exists {
				t.Fatal("test chapter already has a bookmark; use a dedicated test account so it is not overwritten")
			}
			c.ok(t, "createBookmark", format, url.Values{"id": {string(chapter.ID)}, "position": {"750"}, "comment": {"apitest"}})
			created := true
			t.Cleanup(func() {
				if created {
					c.ok(t, "deleteBookmark", format, params)
				}
			})
			if item, exists := find(); !exists || item.Position != 750 {
				t.Fatal("created bookmark was not returned at position 750")
			}
			c.ok(t, "deleteBookmark", format, params)
			created = false
			if _, exists := find(); exists {
				t.Fatal("deleted bookmark is still returned")
			}
		})
	}
}

func TestMissingFile(t *testing.T) {
	c := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			result := c.api(t, "getSong", format, "token", url.Values{"id": {strconv.Itoa(-1)}})
			if result.Status != "failed" || result.Error == nil || result.Error.Code != 70 || result.Error.Message == "" {
				t.Fatal("missing file did not return a clean not-found API error (code 70)")
			}
		})
	}
}

func TestUserIsolation(t *testing.T) {
	first := newClient(t, os.Getenv("BOOKSONIC_USER"), os.Getenv("BOOKSONIC_PASSWORD"))
	username, password := os.Getenv("BOOKSONIC_SECOND_USER"), os.Getenv("BOOKSONIC_SECOND_PASSWORD")
	if username == "" || password == "" {
		t.Skip("set BOOKSONIC_SECOND_USER and BOOKSONIC_SECOND_PASSWORD to test separate users")
	}
	if username == first.username {
		t.Fatal("the second account must have a different username")
	}
	second := newClient(t, username, password)
	for _, format := range []string{"json", "xml"} {
		t.Run(format, func(t *testing.T) {
			_, chapter := fixture(t, first, format)
			second.ok(t, "ping", format, nil)
			params := url.Values{"id": {string(chapter.ID)}}
			find := func(c *client) (int, bool) {
				for _, item := range c.ok(t, "getBookmarks", format, nil).Bookmarks.Bookmarks {
					if item.Entry.ID == chapter.ID {
						return item.Position, true
					}
				}
				return 0, false
			}
			if _, exists := find(first); exists {
				t.Fatal("first test account already has a bookmark for this chapter")
			}
			if _, exists := find(second); exists {
				t.Fatal("second test account already has a bookmark for this chapter")
			}
			first.ok(t, "createBookmark", format, url.Values{"id": {string(chapter.ID)}, "position": {"500"}})
			t.Cleanup(func() { first.ok(t, "deleteBookmark", format, params) })
			if _, exists := find(second); exists {
				t.Fatal("first user's bookmark is visible to the second user")
			}
			second.ok(t, "createBookmark", format, url.Values{"id": {string(chapter.ID)}, "position": {"1000"}})
			t.Cleanup(func() { second.ok(t, "deleteBookmark", format, params) })
			if position, exists := find(first); !exists || position != 500 {
				t.Fatal("second user's bookmark changed the first user's position")
			}
			if position, exists := find(second); !exists || position != 1000 {
				t.Fatal("second user's bookmark was not saved independently")
			}
		})
	}
}
