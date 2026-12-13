package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

const coverPageSize = 25

type coverBook struct {
	Item   library.Item
	Author string
	HasArt bool
}

func coverAuthor(book library.Item) string {
	if book.Artist != "" {
		return book.Artist
	}
	if book.ParentPath != "" && book.ParentPath != book.Library {
		return filepath.Base(book.ParentPath)
	}
	return ""
}

func (h *AdminHandler) coverList(w http.ResponseWriter, r *http.Request, session adminSession) {
	if h.scanner == nil {
		http.Error(w, "Library not configured.", http.StatusServiceUnavailable)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 256 {
		http.Error(w, "Search is too long.", http.StatusBadRequest)
		return
	}
	after := int64(0)
	if value := r.URL.Query().Get("after"); value != "" {
		var err error
		after, err = strconv.ParseInt(value, 10, 64)
		if err != nil || after < 0 {
			http.Error(w, "Invalid page.", http.StatusBadRequest)
			return
		}
	}
	page := adminPage{CSRF: session.csrf, Username: session.username, Query: query, Missing: r.URL.Query().Get("missing") == "1"}
	var lastID int64
	for {
		items, err := h.scanner.Books(r.Context(), query, after, 100)
		if err != nil {
			h.internalError(w, "list books for cover management", err)
			return
		}
		for _, item := range items {
			after = item.ID
			hasArt, err := h.scanner.HasCoverArt(r.Context(), item.ID)
			if err != nil {
				h.internalError(w, "check book cover", err)
				return
			}
			if page.Missing && hasArt {
				continue
			}
			if len(page.Books) == coverPageSize {
				params := url.Values{"after": {strconv.FormatInt(lastID, 10)}}
				if query != "" {
					params.Set("q", query)
				}
				if page.Missing {
					params.Set("missing", "1")
				}
				page.Next = "/admin/covers?" + params.Encode()
				h.render(w, "cover-list", http.StatusOK, page)
				return
			}
			page.Books = append(page.Books, coverBook{Item: item, Author: coverAuthor(item), HasArt: hasArt})
			lastID = item.ID
		}
		if len(items) < 100 {
			break
		}
	}
	h.render(w, "cover-list", http.StatusOK, page)
}

func (h *AdminHandler) coverPage(r *http.Request, session adminSession, id int64) (adminPage, error) {
	if h.scanner == nil {
		return adminPage{}, library.ErrItemNotFound
	}
	book, err := h.scanner.Book(r.Context(), id)
	if err != nil {
		return adminPage{}, err
	}
	hasArt, err := h.scanner.HasCoverArt(r.Context(), id)
	if err != nil {
		return adminPage{}, err
	}
	selected, err := h.scanner.BookSelectedCover(r.Context(), id)
	if err != nil {
		return adminPage{}, err
	}
	return adminPage{
		CSRF: session.csrf, Username: session.username, Book: book, HasArt: hasArt,
		Selected: selected, Title: book.Title, Author: coverAuthor(book),
	}, nil
}

func (h *AdminHandler) coverPageError(w http.ResponseWriter, err error) {
	if errors.Is(err, library.ErrItemNotFound) {
		http.Error(w, "Book not found.", http.StatusNotFound)
		return
	}
	h.internalError(w, "load book cover", err)
}

func (h *AdminHandler) coverBookPage(w http.ResponseWriter, r *http.Request, session adminSession) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil {
		http.Error(w, "A valid book ID is required.", http.StatusBadRequest)
		return
	}
	page, err := h.coverPage(r, session, id)
	if err != nil {
		h.coverPageError(w, err)
		return
	}
	switch r.URL.Query().Get("notice") {
	case "selected":
		page.Notice = "Cover saved."
	case "removed":
		page.Notice = "Selected cover removed. Original artwork is restored when available."
	}
	h.render(w, "cover-book", http.StatusOK, page)
}

func (h *AdminHandler) coverSearch(w http.ResponseWriter, r *http.Request, session adminSession) {
	id, err := requiredID(r.PostForm, "id")
	if err != nil {
		http.Error(w, "A valid book ID is required.", http.StatusBadRequest)
		return
	}
	page, err := h.coverPage(r, session, id)
	if err != nil {
		h.coverPageError(w, err)
		return
	}
	page.Title, page.Author = strings.TrimSpace(r.PostForm.Get("title")), strings.TrimSpace(r.PostForm.Get("author"))
	if page.Title == "" || len(page.Title) > 256 || len(page.Author) > 256 {
		page.Error = "Enter a title and use at most 256 characters for each search field."
		h.render(w, "cover-book", http.StatusBadRequest, page)
		return
	}
	page.Results, err = h.covers.Search(r.Context(), page.Title, page.Author)
	if err != nil {
		h.logger.Printf("search Open Library: %v", err)
		page.Error = "Open Library search is unavailable. Please try again."
		h.render(w, "cover-book", http.StatusBadGateway, page)
		return
	}
	page.Searched = true
	h.render(w, "cover-book", http.StatusOK, page)
}

func (h *AdminHandler) coverSelect(w http.ResponseWriter, r *http.Request) {
	bookID, err := requiredID(r.PostForm, "id")
	if err != nil || h.scanner == nil {
		http.Error(w, "A valid book ID is required.", http.StatusBadRequest)
		return
	}
	coverID, err := requiredID(r.PostForm, "cover_id")
	if err != nil {
		http.Error(w, "A valid cover ID is required.", http.StatusBadRequest)
		return
	}
	if _, err := h.scanner.Book(r.Context(), bookID); err != nil {
		h.coverPageError(w, err)
		return
	}
	cover, err := h.covers.Download(r.Context(), coverID)
	if err != nil {
		h.logger.Printf("download Open Library cover: %v", err)
		http.Error(w, "The cover could not be downloaded or validated. The previous cover has not changed.", http.StatusBadGateway)
		return
	}
	if err := h.scanner.SaveBookCover(r.Context(), bookID, cover); err != nil {
		h.coverPageError(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/covers/book?id=%d&notice=selected", bookID), http.StatusSeeOther)
}

func (h *AdminHandler) coverRemove(w http.ResponseWriter, r *http.Request) {
	id, err := requiredID(r.PostForm, "id")
	if err != nil || h.scanner == nil {
		http.Error(w, "A valid book ID is required.", http.StatusBadRequest)
		return
	}
	if err := h.scanner.DeleteBookCover(r.Context(), id); err != nil {
		h.coverPageError(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/covers/book?id=%d&notice=removed", id), http.StatusSeeOther)
}

func (h *AdminHandler) coverImage(w http.ResponseWriter, r *http.Request) {
	id, err := requiredID(r.URL.Query(), "id")
	if err != nil || h.scanner == nil {
		http.NotFound(w, r)
		return
	}
	if _, err := h.scanner.Book(r.Context(), id); err != nil {
		h.coverPageError(w, err)
		return
	}
	cover, err := h.scanner.CoverArt(r.Context(), id)
	if errors.Is(err, library.ErrCoverArtNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		h.coverPageError(w, err)
		return
	}
	defer func() {
		if err := cover.Close(); err != nil {
			h.logger.Printf("close book cover: %v", err)
		}
	}()
	w.Header().Set("Content-Type", cover.ContentType)
	http.ServeContent(w, r, cover.Name, cover.ModifiedAt, cover)
}
