package server

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/bookmarks"
	"github.com/ctdine/Booksonic-Go/internal/library"
)

type RESTHandler struct {
	authenticator *auth.Authenticator
	scanner       *library.Scanner
	bookmarks     bookmarks.Store
	logger        *log.Logger
	limits        StreamLimits
	transfers     *transferLimiter
}

type responseEnvelope struct {
	Response apiResponse `json:"subsonic-response" xml:"subsonic-response"`
}

type apiResponse struct {
	XMLName       xml.Name               `json:"-" xml:"subsonic-response"`
	Status        string                 `json:"status" xml:"status,attr"`
	Version       string                 `json:"version" xml:"version,attr"`
	Type          string                 `json:"type" xml:"type,attr"`
	ServerVersion string                 `json:"serverVersion" xml:"serverVersion,attr"`
	Error         *apiError              `json:"error,omitempty" xml:"error,omitempty"`
	MusicFolders  *musicFoldersResponse  `json:"musicFolders,omitempty" xml:"musicFolders,omitempty"`
	Indexes       *indexesResponse       `json:"indexes,omitempty" xml:"indexes,omitempty"`
	Directory     *directoryResponse     `json:"directory,omitempty" xml:"directory,omitempty"`
	Song          *apiEntry              `json:"song,omitempty" xml:"song,omitempty"`
	SearchResult  *searchResult2Response `json:"searchResult2,omitempty" xml:"searchResult2,omitempty"`
	ScanStatus    *scanStatusResponse    `json:"scanStatus,omitempty" xml:"scanStatus,omitempty"`
	Bookmarks     *bookmarksResponse     `json:"bookmarks,omitempty" xml:"bookmarks,omitempty"`
}

type apiError struct {
	Code    int    `json:"code" xml:"code,attr"`
	Message string `json:"message" xml:"message,attr"`
}

type apiEntry struct {
	ID       int64  `json:"id" xml:"id,attr"`
	Name     string `json:"name,omitempty" xml:"name,attr,omitempty"`
	Title    string `json:"title,omitempty" xml:"title,attr,omitempty"`
	Artist   string `json:"artist,omitempty" xml:"artist,attr,omitempty"`
	Album    string `json:"album,omitempty" xml:"album,attr,omitempty"`
	CoverArt string `json:"coverArt,omitempty" xml:"coverArt,attr,omitempty"`
	Suffix   string `json:"suffix,omitempty" xml:"suffix,attr,omitempty"`
	Path     string `json:"path,omitempty" xml:"path,attr,omitempty"`
	Size     *int64 `json:"size,omitempty" xml:"size,attr,omitempty"`
	IsDir    bool   `json:"isDir" xml:"isDir,attr"`
	Track    *int   `json:"track,omitempty" xml:"track,attr,omitempty"`
	Duration *int   `json:"duration,omitempty" xml:"duration,attr,omitempty"`
}

type apiArtist struct {
	ID   int64  `json:"id" xml:"id,attr"`
	Name string `json:"name" xml:"name,attr"`
}

type musicFolderEntry struct {
	ID   int64  `json:"id" xml:"id,attr"`
	Name string `json:"name" xml:"name,attr"`
}

type musicFoldersResponse struct {
	MusicFolder []musicFolderEntry `json:"musicFolder" xml:"musicFolder"`
}

type indexesResponse struct {
	Index []indexResponse `json:"index" xml:"index"`
	Child []apiEntry      `json:"child,omitempty" xml:"child,omitempty"`
}

type indexResponse struct {
	Name   string      `json:"name" xml:"name,attr"`
	Artist []apiArtist `json:"artist,omitempty" xml:"artist,omitempty"`
}

type directoryResponse struct {
	ID    int64      `json:"id" xml:"id,attr"`
	Name  string     `json:"name" xml:"name,attr"`
	Child []apiEntry `json:"child" xml:"child"`
}

type searchResult2Response struct {
	Artist []apiArtist `json:"artist,omitempty" xml:"artist,omitempty"`
	Album  []apiEntry  `json:"album,omitempty" xml:"album,omitempty"`
	Song   []apiEntry  `json:"song,omitempty" xml:"song,omitempty"`
}

type scanStatusResponse struct {
	Scanning bool   `json:"scanning" xml:"scanning,attr"`
	Count    int    `json:"count,omitempty" xml:"count,attr,omitempty"`
	Error    string `json:"error,omitempty" xml:"error,attr,omitempty"`
}

type bookmarksResponse struct {
	Bookmark []apiBookmark `json:"bookmark,omitempty" xml:"bookmark,omitempty"`
}

type apiBookmark struct {
	Position int64    `json:"position" xml:"position,attr"`
	Username string   `json:"username,omitempty" xml:"username,attr,omitempty"`
	Comment  string   `json:"comment,omitempty" xml:"comment,attr,omitempty"`
	Created  string   `json:"created,omitempty" xml:"created,attr,omitempty"`
	Changed  string   `json:"changed,omitempty" xml:"changed,attr,omitempty"`
	Entry    apiEntry `json:"entry" xml:"entry"`
}

func NewRESTHandler(authenticator *auth.Authenticator, scanner *library.Scanner, bookmarkStore bookmarks.Store, logger *log.Logger) (*RESTHandler, error) {
	return NewRESTHandlerWithLimits(authenticator, scanner, bookmarkStore, DefaultStreamLimits(), logger)
}

func NewRESTHandlerWithLimits(authenticator *auth.Authenticator, scanner *library.Scanner, bookmarkStore bookmarks.Store, limits StreamLimits, logger *log.Logger) (*RESTHandler, error) {
	if authenticator == nil {
		return nil, errors.New("authenticator is required")
	}
	if bookmarkStore == nil {
		return nil, errors.New("bookmark store is required")
	}
	if err := limits.Validate(); err != nil {
		return nil, fmt.Errorf("invalid server limits: %w", err)
	}
	if logger == nil {
		logger = log.Default()
	}
	return &RESTHandler{
		authenticator: authenticator,
		scanner:       scanner,
		bookmarks:     bookmarkStore,
		logger:        logger,
		limits:        limits,
		transfers:     newTransferLimiter(limits),
	}, nil
}

func (h *RESTHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	endpoint, ok := restEndpoint(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && !(r.Method == http.MethodHead && (endpoint == "stream" || endpoint == "download")) {
		allow := http.MethodGet
		if endpoint == "stream" || endpoint == "download" {
			allow += ", " + http.MethodHead
		}
		w.Header().Set("Allow", allow)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	format := r.URL.Query().Get("f")
	if format == "" {
		format = "xml"
	}
	if format != "xml" && format != "json" {
		http.Error(w, "unsupported response format", http.StatusBadRequest)
		return
	}

	query := r.URL.Query()
	user, err := h.authenticator.Authenticate(r.Context(), clientAddress(r.RemoteAddr), query.Get("u"), auth.Login{
		Password: query.Get("p"),
		Token:    query.Get("t"),
		Salt:     query.Get("s"),
	})
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrInvalidCredentials):
		h.writeFailed(w, format, 40, "Wrong username or password")
		return
	case errors.Is(err, auth.ErrRateLimited):
		h.writeFailed(w, format, 40, "Too many failed login attempts")
		return
	default:
		h.logger.Printf("authenticate Subsonic request: %v", err)
		http.Error(w, "authentication service unavailable", http.StatusInternalServerError)
		return
	}

	switch endpoint {
	case "ping":
		h.writeResponse(w, format, apiResponse{Status: "ok"})
	case "getMusicFolders":
		h.getMusicFolders(w, r, format)
	case "getIndexes":
		h.getIndexes(w, r, format)
	case "getMusicDirectory":
		h.getMusicDirectory(w, r, format)
	case "getSong":
		h.getSong(w, r, format)
	case "search2":
		h.search2(w, r, format)
	case "getCoverArt":
		h.getCoverArt(w, r)
	case "stream":
		h.serveAudio(w, r, format, false, user.Username)
	case "download":
		h.serveAudio(w, r, format, true, user.Username)
	case "getBookmarks":
		h.getBookmarks(w, r, format, user.Username)
	case "createBookmark":
		h.createBookmark(w, r, format, user.Username)
	case "deleteBookmark":
		h.deleteBookmark(w, r, format, user.Username)
	case "startScan":
		if !user.Admin {
			h.writeFailed(w, format, 50, "Not authorized to start a library scan")
			return
		}
		if h.scanner == nil {
			h.writeFailed(w, format, 0, "Library folder is not configured")
			return
		}
		if err := h.scanner.Start(); err != nil {
			h.internalError(w, "start library scan", err)
			return
		}
		h.writeScanStatus(w, format)
	case "getScanStatus":
		h.writeScanStatus(w, format)
	default:
		http.NotFound(w, r)
	}
}

func restEndpoint(path string) (string, bool) {
	path = strings.TrimSuffix(path, ".view")
	index := strings.LastIndex(path, "/rest/")
	if index < 0 {
		return "", false
	}
	endpoint := path[index+len("/rest/"):]
	if endpoint == "" || strings.Contains(endpoint, "/") {
		return "", false
	}
	switch endpoint {
	case "ping", "getMusicFolders", "getIndexes", "getMusicDirectory", "getSong", "search2", "getCoverArt", "stream", "download",
		"getBookmarks", "createBookmark", "deleteBookmark", "startScan", "getScanStatus":
		return endpoint, true
	default:
		return "", false
	}
}

func clientAddress(remoteAddress string) string {
	host, _, err := net.SplitHostPort(remoteAddress)
	if err == nil {
		return host
	}
	return remoteAddress
}

func (h *RESTHandler) getMusicFolders(w http.ResponseWriter, r *http.Request, format string) {
	response := apiResponse{Status: "ok", MusicFolders: &musicFoldersResponse{MusicFolder: []musicFolderEntry{}}}
	if h.scanner == nil {
		h.writeResponse(w, format, response)
		return
	}
	folders, err := h.scanner.Libraries(r.Context())
	if err != nil {
		h.internalError(w, "list library folders", err)
		return
	}
	for _, folder := range folders {
		response.MusicFolders.MusicFolder = append(response.MusicFolders.MusicFolder, musicFolderEntry{
			ID:   folder.ID,
			Name: folder.Name,
		})
	}
	h.writeResponse(w, format, response)
}

func (h *RESTHandler) getIndexes(w http.ResponseWriter, r *http.Request, format string) {
	response := apiResponse{Status: "ok", Indexes: &indexesResponse{Index: []indexResponse{}}}
	if h.scanner == nil {
		h.writeResponse(w, format, response)
		return
	}
	folders, err := h.scanner.Libraries(r.Context())
	if err != nil {
		h.internalError(w, "list library folders for indexes", err)
		return
	}
	if value := r.URL.Query().Get("musicFolderId"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			h.writeFailed(w, format, 10, "Invalid musicFolderId")
			return
		}
		folders = filterFolder(folders, id)
	}

	grouped := make(map[string][]apiArtist)
	for _, folder := range folders {
		children, err := h.scanner.Children(r.Context(), folder.ID)
		if err != nil {
			h.internalError(w, "read library index", err)
			return
		}
		for _, child := range children {
			if !child.IsDir {
				entry, err := h.childEntry(r.Context(), child)
				if err != nil {
					h.internalError(w, "find cover art for library entry", err)
					return
				}
				response.Indexes.Child = append(response.Indexes.Child, entry)
				continue
			}
			group := library.IndexGroup(child.Name)
			grouped[group] = append(grouped[group], apiArtist{
				ID:   child.ID,
				Name: child.Name,
			})
		}
	}
	groups := make([]string, 0, len(grouped))
	for group := range grouped {
		groups = append(groups, group)
	}
	sort.Strings(groups)
	for _, group := range groups {
		response.Indexes.Index = append(response.Indexes.Index, indexResponse{Name: group, Artist: grouped[group]})
	}
	h.writeResponse(w, format, response)
}

func (h *RESTHandler) getMusicDirectory(w http.ResponseWriter, r *http.Request, format string) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	if h.scanner == nil {
		h.writeFailed(w, format, 70, "Directory not found")
		return
	}
	item, err := h.scanner.ItemByID(r.Context(), id)
	if errors.Is(err, library.ErrItemNotFound) || (err == nil && !item.IsDir) {
		h.writeFailed(w, format, 70, "Directory not found")
		return
	}
	if err != nil {
		h.internalError(w, "read library directory", err)
		return
	}
	children, err := h.scanner.Children(r.Context(), item.ID)
	if err != nil {
		h.internalError(w, "read library directory children", err)
		return
	}
	directory := &directoryResponse{ID: item.ID, Name: item.Name, Child: make([]apiEntry, 0, len(children))}
	for _, child := range children {
		entry, err := h.childEntry(r.Context(), child)
		if err != nil {
			h.internalError(w, "find cover art for directory entry", err)
			return
		}
		directory.Child = append(directory.Child, entry)
	}
	h.writeResponse(w, format, apiResponse{Status: "ok", Directory: directory})
}

func (h *RESTHandler) getSong(w http.ResponseWriter, r *http.Request, format string) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	if h.scanner == nil {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	item, err := h.scanner.ItemByID(r.Context(), id)
	if errors.Is(err, library.ErrItemNotFound) || (err == nil && item.IsDir) {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	if err != nil {
		h.internalError(w, "read library chapter", err)
		return
	}
	entry, err := h.childEntry(r.Context(), item)
	if err != nil {
		h.internalError(w, "read library chapter details", err)
		return
	}
	h.writeResponse(w, format, apiResponse{Status: "ok", Song: &entry})
}

func (h *RESTHandler) search2(w http.ResponseWriter, r *http.Request, format string) {
	response := apiResponse{Status: "ok", SearchResult: &searchResult2Response{
		Artist: []apiArtist{},
		Album:  []apiEntry{},
		Song:   []apiEntry{},
	}}
	if h.scanner == nil {
		h.writeResponse(w, format, response)
		return
	}
	folders, err := h.scanner.Libraries(r.Context())
	if err != nil {
		h.internalError(w, "list libraries for search", err)
		return
	}
	query := r.URL.Query()
	if value := query.Get("musicFolderId"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			h.writeFailed(w, format, 10, "Invalid musicFolderId")
			return
		}
		folders = filterFolder(folders, id)
	}
	artistOffset, err := optionalNonnegativeInt(query, "artistOffset", 0)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	artistCount, err := optionalNonnegativeInt(query, "artistCount", 20)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	albumOffset, err := optionalNonnegativeInt(query, "albumOffset", 0)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	albumCount, err := optionalNonnegativeInt(query, "albumCount", 20)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	songOffset, err := optionalNonnegativeInt(query, "songOffset", 0)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	songCount, err := optionalNonnegativeInt(query, "songCount", 20)
	if err != nil {
		h.writeFailed(w, format, 10, err.Error())
		return
	}
	artistCount = normalizeResultCount(artistCount)
	albumCount = normalizeResultCount(albumCount)
	songCount = normalizeResultCount(songCount)
	for _, folder := range folders {
		artists, err := h.scanner.SearchArtists(r.Context(), folder.ID, query.Get("query"), artistOffset, artistCount)
		if err != nil {
			h.internalError(w, "search library authors", err)
			return
		}
		for _, artist := range artists {
			response.SearchResult.Artist = append(response.SearchResult.Artist, apiArtist{
				ID:   artist.ID,
				Name: artist.Name,
			})
		}
		albums, err := h.scanner.SearchAlbums(r.Context(), folder.ID, query.Get("query"), albumOffset, albumCount)
		if err != nil {
			h.internalError(w, "search library books", err)
			return
		}
		for _, album := range albums {
			entry, err := h.childEntry(r.Context(), album)
			if err != nil {
				h.internalError(w, "find cover art for search result", err)
				return
			}
			response.SearchResult.Album = append(response.SearchResult.Album, entry)
		}
		songs, err := h.scanner.SearchSongs(r.Context(), folder.ID, query.Get("query"), songOffset, songCount)
		if err != nil {
			h.internalError(w, "search library chapters", err)
			return
		}
		for _, song := range songs {
			entry, err := h.childEntry(r.Context(), song)
			if err != nil {
				h.internalError(w, "find cover art for chapter search result", err)
				return
			}
			response.SearchResult.Song = append(response.SearchResult.Song, entry)
		}
	}
	h.writeResponse(w, format, response)
}

func normalizeResultCount(count int) int {
	if count > 500 {
		return 500
	}
	return count
}

func (h *RESTHandler) childEntry(ctx context.Context, item library.Item) (apiEntry, error) {
	entry := apiEntry{
		ID:       item.ID,
		Title:    item.Title,
		Artist:   item.Artist,
		Album:    item.Album,
		IsDir:    item.IsDir,
		Track:    item.Track,
		Duration: item.Duration,
	}
	if !item.IsDir {
		entry.Suffix = strings.ToLower(strings.TrimPrefix(filepath.Ext(item.Name), "."))
	}
	if h.scanner == nil {
		return entry, nil
	}
	if !item.IsDir {
		path, err := h.scanner.RelativePath(item)
		if err != nil {
			return apiEntry{}, err
		}
		entry.Path = path
		entry.Size = &item.Size
	}
	hasCoverArt, err := h.scanner.HasCoverArt(ctx, item.ID)
	if err != nil {
		return apiEntry{}, err
	}
	if hasCoverArt {
		entry.CoverArt = strconv.FormatInt(item.ID, 10)
	}
	return entry, nil
}

func (h *RESTHandler) getCoverArt(w http.ResponseWriter, r *http.Request) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil || h.scanner == nil {
		h.writeFallbackCover(w)
		return
	}
	file, contentType, err := h.scanner.OpenCoverArt(r.Context(), id)
	if errors.Is(err, library.ErrItemNotFound) || errors.Is(err, library.ErrCoverArtNotFound) {
		h.writeFallbackCover(w)
		return
	}
	if err != nil {
		h.logger.Printf("open requested cover art: %v", err)
		http.Error(w, "cover art unavailable", http.StatusInternalServerError)
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			h.logger.Printf("close requested cover art: %v", err)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		h.logger.Printf("inspect requested cover art: %v", err)
		http.Error(w, "cover art unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func (h *RESTHandler) serveAudio(w http.ResponseWriter, r *http.Request, format string, download bool, username string) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		h.writeFailed(w, format, 10, "A valid chapter ID is required")
		return
	}
	if h.scanner == nil {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	releaseStream := h.transfers.acquireStream(username)
	if releaseStream == nil {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "too many active audio streams", http.StatusServiceUnavailable)
		return
	}
	defer releaseStream()
	file, item, err := h.scanner.OpenAudioFile(r.Context(), id)
	if errors.Is(err, library.ErrItemNotFound) {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	if err != nil {
		h.internalError(w, "open chapter for transfer", err)
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			h.logger.Printf("close streamed chapter: %v", err)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		h.internalError(w, "inspect chapter for transfer", err)
		return
	}
	if download {
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()})
		if disposition == "" {
			h.internalError(w, "prepare download filename", errors.New("invalid download filename"))
			return
		}
		w.Header().Set("Content-Type", "application/x-download")
		w.Header().Set("Content-Disposition", disposition)
	} else {
		options, err := parseTranscodeOptions(r.URL.Query(), item.Name)
		if err != nil {
			h.writeFailed(w, format, 10, err.Error())
			return
		}
		if options != nil {
			releaseTranscode := h.transfers.acquireTranscode(username)
			if releaseTranscode == nil {
				w.Header().Set("Retry-After", "30")
				http.Error(w, "too many active audio transcodes", http.StatusServiceUnavailable)
				return
			}
			defer releaseTranscode()
			h.transcode(w, r, file, *options)
			return
		}
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, item.Name, info.ModTime(), file)
}

func (h *RESTHandler) getBookmarks(w http.ResponseWriter, r *http.Request, format, username string) {
	saved, err := h.bookmarks.ListBookmarks(r.Context(), username)
	if err != nil {
		h.internalError(w, "list bookmarks", err)
		return
	}
	response := apiResponse{Status: "ok", Bookmarks: &bookmarksResponse{Bookmark: []apiBookmark{}}}
	for _, bookmark := range saved {
		entry, err := h.childEntry(r.Context(), bookmark.Item)
		if err != nil {
			h.internalError(w, "build bookmarked chapter", err)
			return
		}
		response.Bookmarks.Bookmark = append(response.Bookmarks.Bookmark, apiBookmark{
			Position: bookmark.PositionMillis,
			Username: username,
			Comment:  bookmark.Comment,
			Created:  bookmark.Created.Format(time.RFC3339),
			Changed:  bookmark.Changed.Format(time.RFC3339),
			Entry:    entry,
		})
	}
	h.writeResponse(w, format, response)
}

func (h *RESTHandler) createBookmark(w http.ResponseWriter, r *http.Request, format, username string) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		h.writeFailed(w, format, 10, "A valid chapter ID is required")
		return
	}
	positionText := r.URL.Query().Get("position")
	if positionText == "" {
		h.writeFailed(w, format, 10, "A position is required")
		return
	}
	position, err := strconv.ParseInt(positionText, 10, 64)
	if err != nil || position < 0 {
		h.writeFailed(w, format, 10, "Position must be a non-negative number")
		return
	}
	if h.scanner == nil {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	item, err := h.scanner.ItemByID(r.Context(), id)
	if errors.Is(err, library.ErrItemNotFound) {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	if err != nil {
		h.internalError(w, "find bookmark chapter", err)
		return
	}
	if item.IsDir {
		h.writeFailed(w, format, 70, "Chapter not found")
		return
	}
	if err := h.bookmarks.CreateOrUpdateBookmark(r.Context(), username, id, position, r.URL.Query().Get("comment")); err != nil {
		h.internalError(w, "create bookmark", err)
		return
	}
	h.writeResponse(w, format, apiResponse{Status: "ok"})
}

func (h *RESTHandler) deleteBookmark(w http.ResponseWriter, r *http.Request, format, username string) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		h.writeFailed(w, format, 10, "A valid chapter ID is required")
		return
	}
	if err := h.bookmarks.DeleteBookmark(r.Context(), username, id); err != nil {
		h.internalError(w, "delete bookmark", err)
		return
	}
	h.writeResponse(w, format, apiResponse{Status: "ok"})
}

func (h *RESTHandler) writeFallbackCover(w http.ResponseWriter) {
	const size = 256
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 36, G: 52, B: 72, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(58, 34, 202, 222), &image.Uniform{C: color.RGBA{R: 231, G: 188, B: 112, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(72, 34, 87, 222), &image.Uniform{C: color.RGBA{R: 190, G: 139, B: 69, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(108, 88, 180, 96), &image.Uniform{C: color.RGBA{R: 83, G: 69, B: 60, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(108, 108, 174, 114), &image.Uniform{C: color.RGBA{R: 83, G: 69, B: 60, A: 255}}, image.Point{}, draw.Src)
	w.Header().Set("Content-Type", "image/png")
	if err := png.Encode(w, canvas); err != nil {
		h.logger.Printf("write fallback cover art: %v", err)
	}
}

func (h *RESTHandler) writeScanStatus(w http.ResponseWriter, format string) {
	status := library.Status{}
	if h.scanner != nil {
		status = h.scanner.Status()
	}
	response := apiResponse{
		Status: "ok",
		ScanStatus: &scanStatusResponse{
			Scanning: status.Scanning,
			Count:    status.Count,
			Error:    status.Error,
		},
	}
	h.writeResponse(w, format, response)
}

func (h *RESTHandler) writeFailed(w http.ResponseWriter, format string, code int, message string) {
	h.writeResponse(w, format, apiResponse{
		Status: "failed",
		Error:  &apiError{Code: code, Message: message},
	})
}

func (h *RESTHandler) internalError(w http.ResponseWriter, operation string, err error) {
	h.logger.Printf("%s: %v", operation, err)
	http.Error(w, "library service unavailable", http.StatusInternalServerError)
}

func (h *RESTHandler) writeResponse(w http.ResponseWriter, format string, response apiResponse) {
	response.Version = "1.15.0"
	response.Type = "booksonic-go"
	response.ServerVersion = "0.1.0"
	w.Header().Set("Content-Type", "application/"+format+"; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	var err error
	if format == "json" {
		err = json.NewEncoder(w).Encode(responseEnvelope{Response: response})
	} else {
		if _, writeErr := fmt.Fprint(w, xml.Header); writeErr != nil {
			h.logger.Printf("write Subsonic XML header: %v", writeErr)
			return
		}
		err = xml.NewEncoder(w).Encode(response)
	}
	if err != nil {
		h.logger.Printf("write Subsonic response: %v", err)
	}
}

func requiredID(query url.Values, key string) (int64, error) {
	value := query.Get(key)
	if value == "" {
		return 0, fmt.Errorf("Missing required parameter: %s", key)
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("Invalid %s", key)
	}
	return id, nil
}

func optionalNonnegativeInt(query url.Values, key string, fallback int) (int, error) {
	value := query.Get(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("Invalid %s", key)
	}
	return parsed, nil
}

func filterFolder(folders []library.Item, id int64) []library.Item {
	for _, folder := range folders {
		if folder.ID == id {
			return []library.Item{folder}
		}
	}
	return []library.Item{}
}
