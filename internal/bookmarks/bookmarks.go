package bookmarks

import (
	"context"
	"errors"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

var ErrBookmarkNotFound = errors.New("bookmark not found")

type Bookmark struct {
	PositionMillis int64
	Comment        string
	Created        time.Time
	Changed        time.Time
	Item           library.Item
}

type Store interface {
	CreateOrUpdateBookmark(ctx context.Context, username string, itemID int64, positionMillis int64, comment string) error
	DeleteBookmark(ctx context.Context, username string, itemID int64) error
	ListBookmarks(ctx context.Context, username string) ([]Bookmark, error)
}
