package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/bookmarks"
	"github.com/ctdine/Booksonic-Go/internal/library"
)

func (s *SQLite) CreateOrUpdateBookmark(ctx context.Context, username string, itemID int64, positionMillis int64, comment string) error {
	if positionMillis < 0 {
		return errors.New("bookmark position must not be negative")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO bookmarks (
			username, library_item_id, position_millis, comment, created_at, changed_at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(username, library_item_id) DO UPDATE SET
			position_millis = excluded.position_millis,
			comment = excluded.comment,
			changed_at = excluded.changed_at
	`, username, itemID, positionMillis, nullableString(comment), now, now)
	if err != nil {
		return fmt.Errorf("save bookmark: %w", err)
	}
	return nil
}

func (s *SQLite) DeleteBookmark(ctx context.Context, username string, itemID int64) error {
	if _, err := s.db.ExecContext(ctx,
		"DELETE FROM bookmarks WHERE username = ? AND library_item_id = ?",
		username, itemID,
	); err != nil {
		return fmt.Errorf("delete bookmark: %w", err)
	}
	return nil
}

func (s *SQLite) ListBookmarks(ctx context.Context, username string) ([]bookmarks.Bookmark, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT library_item_id, position_millis, comment, created_at, changed_at
		FROM bookmarks
		WHERE username = ?
		ORDER BY changed_at DESC
	`, username)
	if err != nil {
		return nil, fmt.Errorf("list bookmarks: %w", err)
	}
	defer rows.Close()

	type savedBookmark struct {
		itemID      int64
		position    int64
		comment     sql.NullString
		createdText string
		changedText string
	}
	saved := make([]savedBookmark, 0)
	for rows.Next() {
		var row savedBookmark
		if err := rows.Scan(&row.itemID, &row.position, &row.comment, &row.createdText, &row.changedText); err != nil {
			return nil, fmt.Errorf("read bookmark: %w", err)
		}
		saved = append(saved, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bookmarks: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close bookmark rows: %w", err)
	}

	result := make([]bookmarks.Bookmark, 0, len(saved))
	for _, row := range saved {
		item, err := s.ItemByID(ctx, row.itemID)
		if err != nil {
			if errors.Is(err, library.ErrItemNotFound) {
				continue
			}
			return nil, fmt.Errorf("find bookmarked library item: %w", err)
		}
		created, err := time.Parse(time.RFC3339Nano, row.createdText)
		if err != nil {
			return nil, fmt.Errorf("parse bookmark created time: %w", err)
		}
		changed, err := time.Parse(time.RFC3339Nano, row.changedText)
		if err != nil {
			return nil, fmt.Errorf("parse bookmark changed time: %w", err)
		}
		result = append(result, bookmarks.Bookmark{
			PositionMillis: row.position,
			Comment:        row.comment.String,
			Created:        created,
			Changed:        changed,
			Item:           item,
		})
	}
	return result, nil
}
