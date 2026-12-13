package library

import (
	"context"
	"errors"
	"time"
)

var (
	ErrItemNotFound     = errors.New("library item not found")
	ErrCoverArtNotFound = errors.New("cover art not found")
)

type Item struct {
	ID         int64
	Library    string
	Path       string
	ParentPath string
	Name       string
	Title      string
	IsRoot     bool
	IsDir      bool
	IsAlbum    bool
	Artist     string
	Album      string
	Track      *int
	Duration   *int
	Size       int64
	ModifiedAt time.Time
}

type Statistics struct {
	Scanned     bool
	Authors     int
	BookFolders int
	AudioFiles  int
}

type SelectedCover struct {
	Data        []byte
	ContentType string
}

type Repository interface {
	SaveScan(ctx context.Context, root string, items []Item) (int64, error)
	LibraryStatistics(ctx context.Context, root string) (Statistics, error)
	Libraries(ctx context.Context) ([]Item, error)
	ItemByID(ctx context.Context, id int64) (Item, error)
	Children(ctx context.Context, parentID int64) ([]Item, error)
	SearchArtists(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error)
	SearchAlbums(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error)
	SearchSongs(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error)
	Books(ctx context.Context, root, query string, afterID int64, limit int) ([]Item, error)
	HasSelectedCover(ctx context.Context, root, path string) (bool, error)
	SelectedCover(ctx context.Context, root, path string) (SelectedCover, error)
	SaveSelectedCover(ctx context.Context, root, path string, cover SelectedCover) error
	DeleteSelectedCover(ctx context.Context, root, path string) error
}
