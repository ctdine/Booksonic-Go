package library

import (
	"context"
	"errors"
	"fmt"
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
	// Unreadable is set while scanning when ffprobe cannot read the audio. It
	// is saved but not returned with library items.
	Unreadable bool
}

type Statistics struct {
	Scanned     bool
	Authors     int
	BookFolders int
	AudioFiles  int
	Unreadable  int
}

type SelectedCover struct {
	Data        []byte
	ContentType string
}

// MissingFilesError reports a scan that was not saved because too many known
// audio files were missing from it.
type MissingFilesError struct {
	Known   int
	Missing int
}

func (e *MissingFilesError) Error() string {
	return fmt.Sprintf("scan not saved: %d of %d known audio files are missing", e.Missing, e.Known)
}

// GuardedRepository can refuse a scan that would remove much of the library,
// along with the bookmarks that belong to it.
type GuardedRepository interface {
	// SaveGuardedScan returns a *MissingFilesError and changes nothing when too
	// many known audio files are missing.
	SaveGuardedScan(ctx context.Context, root string, items []Item) (int64, error)
}

// UnreadableRepository lists the audio files that the last scan could not read.
type UnreadableRepository interface {
	UnreadableFiles(ctx context.Context, root string, limit int) ([]Item, error)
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
