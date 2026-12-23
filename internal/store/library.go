package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/library"
)

const libraryItemColumns = `
	id, library_root, path, parent_path, name, title, is_root, is_dir,
	is_album, artist, album, track, size, modified_ns, duration_seconds
`

func (s *SQLite) LibraryStatistics(ctx context.Context, root string) (library.Statistics, error) {
	var stats library.Statistics
	var scanned int
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(CASE WHEN is_root = 1 THEN 1 END),
			COUNT(CASE WHEN is_dir = 1 AND is_root = 0 AND parent_path = ? THEN 1 END),
			COUNT(CASE WHEN is_album = 1 THEN 1 END),
			COUNT(CASE WHEN is_dir = 0 THEN 1 END),
			COUNT(CASE WHEN unreadable = 1 THEN 1 END)
		FROM library_items WHERE library_root = ?
	`, root, root).Scan(&scanned, &stats.Authors, &stats.BookFolders, &stats.AudioFiles, &stats.Unreadable)
	if err != nil {
		return library.Statistics{}, fmt.Errorf("read library statistics: %w", err)
	}
	stats.Scanned = scanned > 0
	return stats, nil
}

var _ library.UnreadableRepository = (*SQLite)(nil)

func (s *SQLite) UnreadableFiles(ctx context.Context, root string, limit int) ([]library.Item, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+libraryItemColumns+" FROM library_items WHERE library_root = ? AND unreadable = 1 ORDER BY path LIMIT ?",
		root, max(limit, 0),
	)
	if err != nil {
		return nil, fmt.Errorf("list unreadable files: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

// largeLibrary is the number of known audio files from which a scan missing
// more than half of them is refused. Smaller libraries are refused only when
// the scan finds no audio files at all.
const largeLibrary = 20

var _ library.GuardedRepository = (*SQLite)(nil)

// SaveScan replaces the saved library, removing items that are not in items
// together with their bookmarks.
func (s *SQLite) SaveScan(ctx context.Context, root string, items []library.Item) (int64, error) {
	return s.saveScan(ctx, root, items, false)
}

// SaveGuardedScan is SaveScan, but changes nothing and returns a
// *library.MissingFilesError if too many known audio files are missing.
func (s *SQLite) SaveGuardedScan(ctx context.Context, root string, items []library.Item) (int64, error) {
	return s.saveScan(ctx, root, items, true)
}

func checkMissingFiles(ctx context.Context, tx *sql.Tx, root string, items []library.Item) error {
	found := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !item.IsDir {
			found[item.Path] = struct{}{}
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT path FROM library_items WHERE library_root = ? AND is_dir = 0", root)
	if err != nil {
		return fmt.Errorf("list known audio files: %w", err)
	}
	defer rows.Close()
	known, missing := 0, 0
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return fmt.Errorf("read known audio file: %w", err)
		}
		known++
		if _, ok := found[path]; !ok {
			missing++
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate known audio files: %w", err)
	}
	if (known > 0 && len(found) == 0) || (known >= largeLibrary && missing*2 > known) {
		return &library.MissingFilesError{Known: known, Missing: missing}
	}
	return nil
}

func (s *SQLite) saveScan(ctx context.Context, root string, items []library.Item, guarded bool) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin library scan save: %w", err)
	}
	defer tx.Rollback()

	if guarded {
		if err := checkMissingFiles(ctx, tx, root, items); err != nil {
			return 0, err
		}
	}

	var rootID, generation int64
	err = tx.QueryRowContext(ctx,
		"SELECT id, generation FROM library_items WHERE library_root = ? AND is_root = 1",
		root,
	).Scan(&rootID, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		generation = 1
		rootItem := rootItem(items, root)
		rootID, err = insertItem(ctx, tx, root, rootItem, generation)
		if err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, fmt.Errorf("find library root: %w", err)
	} else {
		generation++
		if _, err := tx.ExecContext(ctx,
			"UPDATE library_items SET generation = ? WHERE id = ?",
			generation, rootID,
		); err != nil {
			return 0, fmt.Errorf("mark library scan generation: %w", err)
		}
	}

	for _, item := range items {
		track := any(nil)
		if item.Track != nil {
			track = *item.Track
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO library_items (
				library_root, path, parent_path, name, title, is_root, is_dir,
				is_album, artist, album, track, size, modified_ns, generation, duration_seconds, unreadable
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(library_root, path) DO UPDATE SET
				parent_path = excluded.parent_path,
				name = excluded.name,
				title = excluded.title,
				is_root = excluded.is_root,
				is_dir = excluded.is_dir,
				is_album = excluded.is_album,
				artist = excluded.artist,
				album = excluded.album,
				track = excluded.track,
				duration_seconds = CASE
					WHEN excluded.duration_seconds IS NULL
						AND library_items.size = excluded.size
						AND library_items.modified_ns = excluded.modified_ns
					THEN library_items.duration_seconds
					ELSE excluded.duration_seconds END,
				size = excluded.size,
				modified_ns = excluded.modified_ns,
				generation = excluded.generation,
				unreadable = excluded.unreadable
		`,
			root, item.Path, item.ParentPath, item.Name, item.Title,
			boolInt(item.IsRoot), boolInt(item.IsDir), boolInt(item.IsAlbum),
			nullableString(item.Artist), nullableString(item.Album), track,
			item.Size, item.ModifiedAt.UnixNano(), generation, nullableTrack(item.Duration), boolInt(item.Unreadable),
		); err != nil {
			return 0, fmt.Errorf("save scanned library item: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM library_items WHERE library_root = ? AND generation <> ?",
		root, generation,
	); err != nil {
		return 0, fmt.Errorf("remove missing library items: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit library scan: %w", err)
	}
	return rootID, nil
}

func rootItem(items []library.Item, root string) library.Item {
	for _, item := range items {
		if item.IsRoot {
			return item
		}
	}
	return library.Item{
		Library: root,
		Path:    root,
		Name:    root,
		Title:   root,
		IsRoot:  true,
		IsDir:   true,
	}
}

func insertItem(ctx context.Context, tx *sql.Tx, root string, item library.Item, generation int64) (int64, error) {
	result, err := tx.ExecContext(ctx, `
		INSERT INTO library_items (
			library_root, path, parent_path, name, title, is_root, is_dir,
			is_album, artist, album, track, size, modified_ns, generation
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		root, item.Path, item.ParentPath, item.Name, item.Title,
		boolInt(item.IsRoot), boolInt(item.IsDir), boolInt(item.IsAlbum),
		nullableString(item.Artist), nullableString(item.Album), nullableTrack(item.Track),
		item.Size, item.ModifiedAt.UnixNano(), generation,
	)
	if err != nil {
		return 0, fmt.Errorf("insert library root: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("read library root ID: %w", err)
	}
	return id, nil
}

func (s *SQLite) Libraries(ctx context.Context) ([]library.Item, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+libraryItemColumns+" FROM library_items WHERE is_root = 1 ORDER BY name COLLATE NOCASE",
	)
	if err != nil {
		return nil, fmt.Errorf("list library roots: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func (s *SQLite) ItemByID(ctx context.Context, id int64) (library.Item, error) {
	item, err := scanItem(s.db.QueryRowContext(ctx,
		"SELECT "+libraryItemColumns+" FROM library_items WHERE id = ?",
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return library.Item{}, library.ErrItemNotFound
	}
	if err != nil {
		return library.Item{}, fmt.Errorf("find library item: %w", err)
	}
	return item, nil
}

func (s *SQLite) Children(ctx context.Context, parentID int64) ([]library.Item, error) {
	parent, err := s.ItemByID(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if !parent.IsDir {
		return []library.Item{}, nil
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+libraryItemColumns+" FROM library_items WHERE library_root = ? AND parent_path = ? ORDER BY is_dir DESC, CASE WHEN track IS NULL THEN 1 ELSE 0 END, track, name COLLATE NOCASE, path",
		parent.Library, parent.Path,
	)
	if err != nil {
		return nil, fmt.Errorf("list library children: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func (s *SQLite) Books(ctx context.Context, root, query string, afterID int64, limit int) ([]library.Item, error) {
	_, limit = normalizeSearchPage(0, limit)
	if limit == 0 {
		return []library.Item{}, nil
	}
	pattern := "%" + escapeLike(strings.TrimSpace(query)) + "%"
	prefix := root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+libraryItemColumns+` FROM library_items
		WHERE library_root = ? AND is_album = 1 AND id > ?
			AND (name LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\'
				OR artist LIKE ? ESCAPE '\' OR substr(parent_path, length(?) + 1) LIKE ? ESCAPE '\')
		ORDER BY id LIMIT ?
	`, root, afterID, pattern, pattern, pattern, prefix, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("list book folders: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func (s *SQLite) HasSelectedCover(ctx context.Context, root, path string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM selected_covers WHERE library_root = ? AND book_path = ?)", root, path).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check selected cover: %w", err)
	}
	return exists == 1, nil
}

func (s *SQLite) SelectedCover(ctx context.Context, root, path string) (library.SelectedCover, error) {
	var cover library.SelectedCover
	err := s.db.QueryRowContext(ctx, `
		SELECT image, content_type FROM selected_covers
		WHERE library_root = ? AND book_path = ?
	`, root, path).Scan(&cover.Data, &cover.ContentType)
	if errors.Is(err, sql.ErrNoRows) {
		return library.SelectedCover{}, library.ErrCoverArtNotFound
	}
	if err != nil {
		return library.SelectedCover{}, fmt.Errorf("read selected cover: %w", err)
	}
	return cover, nil
}

func (s *SQLite) SaveSelectedCover(ctx context.Context, root, path string, cover library.SelectedCover) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO selected_covers (library_root, book_path, image, content_type)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(library_root, book_path) DO UPDATE SET
			image = excluded.image, content_type = excluded.content_type
	`, root, path, cover.Data, cover.ContentType)
	if err != nil {
		return fmt.Errorf("save selected cover: %w", err)
	}
	return nil
}

func (s *SQLite) DeleteSelectedCover(ctx context.Context, root, path string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM selected_covers WHERE library_root = ? AND book_path = ?", root, path)
	if err != nil {
		return fmt.Errorf("delete selected cover: %w", err)
	}
	return nil
}

func (s *SQLite) SearchArtists(ctx context.Context, rootID int64, query string, offset, limit int) ([]library.Item, error) {
	root, err := s.ItemByID(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if !root.IsRoot {
		return nil, library.ErrItemNotFound
	}
	if strings.TrimSpace(query) == "" {
		return []library.Item{}, nil
	}
	offset, limit = normalizeSearchPage(offset, limit)
	if limit == 0 {
		return []library.Item{}, nil
	}
	pattern := "%" + escapeLike(strings.TrimSpace(query)) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+libraryItemColumns+`
		FROM library_items
		WHERE library_root = ? AND is_dir = 1 AND is_root = 0 AND parent_path = ?
			AND (name LIKE ? ESCAPE '\' OR artist LIKE ? ESCAPE '\')
		ORDER BY name COLLATE NOCASE, path
		LIMIT ? OFFSET ?
	`, root.Library, root.Path, pattern, pattern, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("search library authors: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func (s *SQLite) SearchAlbums(ctx context.Context, rootID int64, query string, offset, limit int) ([]library.Item, error) {
	root, err := s.ItemByID(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if !root.IsRoot {
		return nil, library.ErrItemNotFound
	}
	if strings.TrimSpace(query) == "" {
		return []library.Item{}, nil
	}
	offset, limit = normalizeSearchPage(offset, limit)
	if limit == 0 {
		return []library.Item{}, nil
	}
	pattern := "%" + escapeLike(strings.TrimSpace(query)) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+libraryItemColumns+`
		FROM library_items
		WHERE library_root = ? AND is_album = 1
			AND (name LIKE ? ESCAPE '\' OR album LIKE ? ESCAPE '\' OR artist LIKE ? ESCAPE '\')
		ORDER BY name COLLATE NOCASE, path
		LIMIT ? OFFSET ?
	`, root.Library, pattern, pattern, pattern, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("search library albums: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func (s *SQLite) SearchSongs(ctx context.Context, rootID int64, query string, offset, limit int) ([]library.Item, error) {
	root, err := s.ItemByID(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if !root.IsRoot {
		return nil, library.ErrItemNotFound
	}
	if strings.TrimSpace(query) == "" {
		return []library.Item{}, nil
	}
	offset, limit = normalizeSearchPage(offset, limit)
	if limit == 0 {
		return []library.Item{}, nil
	}
	pattern := "%" + escapeLike(strings.TrimSpace(query)) + "%"
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+libraryItemColumns+`
		FROM library_items
		WHERE library_root = ? AND is_dir = 0
			AND (title LIKE ? ESCAPE '\' OR artist LIKE ? ESCAPE '\')
		ORDER BY name COLLATE NOCASE, path
		LIMIT ? OFFSET ?
	`, root.Library, pattern, pattern, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("search library chapters: %w", err)
	}
	defer rows.Close()
	return collectItems(rows)
}

func normalizeSearchPage(offset, limit int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if limit < 0 {
		limit = 0
	}
	if limit > 500 {
		limit = 500
	}
	return offset, limit
}

func collectItems(rows *sql.Rows) ([]library.Item, error) {
	items := make([]library.Item, 0)
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, fmt.Errorf("read library item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate library items: %w", err)
	}
	return items, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanItem(row rowScanner) (library.Item, error) {
	var item library.Item
	var root, dir, album int
	var parent, artist, albumName sql.NullString
	var track, duration sql.NullInt64
	var modified int64
	err := row.Scan(
		&item.ID, &item.Library, &item.Path, &parent, &item.Name, &item.Title,
		&root, &dir, &album, &artist, &albumName, &track, &item.Size, &modified, &duration,
	)
	if err != nil {
		return library.Item{}, err
	}
	item.ParentPath = parent.String
	item.IsRoot = root == 1
	item.IsDir = dir == 1
	item.IsAlbum = album == 1
	item.Artist = artist.String
	item.Album = albumName.String
	if track.Valid {
		value := int(track.Int64)
		item.Track = &value
	}
	if duration.Valid {
		value := int(duration.Int64)
		item.Duration = &value
	}
	item.ModifiedAt = time.Unix(0, modified)
	return item, nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullableTrack(track *int) any {
	if track == nil {
		return nil
	}
	return *track
}

func escapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	return strings.ReplaceAll(value, `_`, `\_`)
}
