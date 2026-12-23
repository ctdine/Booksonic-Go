package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
	_ "github.com/mattn/go-sqlite3"
)

var (
	ErrUserExists = errors.New("user already exists")
	ErrLastAdmin  = errors.New("cannot delete the last administrator")
)

type SQLite struct {
	db *sql.DB
}

func OpenSQLite(ctx context.Context, path string) (*SQLite, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolutePath)}).String() +
		"?_busy_timeout=5000&_foreign_keys=on&_journal_mode=WAL"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to SQLite database: %w", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS users (
			username TEXT PRIMARY KEY,
			encrypted_password BLOB NOT NULL,
			is_admin INTEGER NOT NULL CHECK (is_admin IN (0, 1)),
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create user table: %w", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS library_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			library_root TEXT NOT NULL,
			path TEXT NOT NULL,
			parent_path TEXT,
			name TEXT NOT NULL,
			title TEXT NOT NULL,
			is_root INTEGER NOT NULL DEFAULT 0 CHECK (is_root IN (0, 1)),
			is_dir INTEGER NOT NULL CHECK (is_dir IN (0, 1)),
			is_album INTEGER NOT NULL DEFAULT 0 CHECK (is_album IN (0, 1)),
			artist TEXT,
			album TEXT,
			track INTEGER,
			size INTEGER NOT NULL DEFAULT 0,
			modified_ns INTEGER NOT NULL DEFAULT 0,
			generation INTEGER NOT NULL,
			UNIQUE (library_root, path)
		);
		CREATE INDEX IF NOT EXISTS library_items_parent_idx
			ON library_items (library_root, parent_path);
		CREATE INDEX IF NOT EXISTS library_items_album_idx
			ON library_items (library_root, is_album, name);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create library tables: %w", err)
	}
	var hasDuration int
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_items') WHERE name = 'duration_seconds')").Scan(&hasDuration); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("check library duration column: %w", err)
	}
	if hasDuration == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE library_items ADD COLUMN duration_seconds INTEGER"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("add library duration column: %w", err)
		}
	}
	var hasUnreadable int
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_items') WHERE name = 'unreadable')").Scan(&hasUnreadable); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("check library unreadable column: %w", err)
	}
	if hasUnreadable == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE library_items ADD COLUMN unreadable INTEGER NOT NULL DEFAULT 0 CHECK (unreadable IN (0, 1))"); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("add library unreadable column: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS selected_covers (
			library_root TEXT NOT NULL,
			book_path TEXT NOT NULL,
			image BLOB NOT NULL,
			content_type TEXT NOT NULL,
			PRIMARY KEY (library_root, book_path)
		);
		CREATE TABLE IF NOT EXISTS bookmarks (
			username TEXT NOT NULL,
			library_item_id INTEGER NOT NULL,
			position_millis INTEGER NOT NULL CHECK (position_millis >= 0),
			comment TEXT,
			created_at TEXT NOT NULL,
			changed_at TEXT NOT NULL,
			PRIMARY KEY (username, library_item_id),
			FOREIGN KEY (username) REFERENCES users(username) ON DELETE CASCADE,
			FOREIGN KEY (library_item_id) REFERENCES library_items(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS bookmarks_username_idx
			ON bookmarks (username, changed_at);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create bookmark table: %w", err)
	}
	if err := os.Chmod(absolutePath, 0600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("protect SQLite database file: %w", err)
	}
	return &SQLite{db: db}, nil
}

func (s *SQLite) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close SQLite database: %w", err)
	}
	return nil
}

var _ library.Repository = (*SQLite)(nil)

func (s *SQLite) FindUser(ctx context.Context, username string) (auth.User, error) {
	var user auth.User
	var admin int
	err := s.db.QueryRowContext(ctx,
		"SELECT username, encrypted_password, is_admin FROM users WHERE username = ?",
		username,
	).Scan(&user.Username, &user.EncryptedPassword, &admin)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.User{}, auth.ErrUserNotFound
	}
	if err != nil {
		return auth.User{}, fmt.Errorf("query user: %w", err)
	}
	user.Admin = admin == 1
	return user, nil
}

func (s *SQLite) CreateUser(ctx context.Context, user auth.User) error {
	admin := 0
	if user.Admin {
		admin = 1
	}
	result, err := s.db.ExecContext(ctx,
		"INSERT INTO users (username, encrypted_password, is_admin) VALUES (?, ?, ?) ON CONFLICT(username) DO NOTHING",
		user.Username, user.EncryptedPassword, admin,
	)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check user creation: %w", err)
	}
	if rows == 0 {
		return ErrUserExists
	}
	return nil
}

func (s *SQLite) UpdateUserPassword(ctx context.Context, username string, encrypted []byte) error {
	result, err := s.db.ExecContext(ctx,
		"UPDATE users SET encrypted_password = ? WHERE username = ?", encrypted, username)
	if err != nil {
		return fmt.Errorf("update user password: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check password update: %w", err)
	}
	if rows == 0 {
		return auth.ErrUserNotFound
	}
	return nil
}

func (s *SQLite) ListUsers(ctx context.Context) ([]auth.User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT username, is_admin FROM users ORDER BY username")
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]auth.User, 0)
	for rows.Next() {
		var user auth.User
		var admin int
		if err := rows.Scan(&user.Username, &admin); err != nil {
			return nil, fmt.Errorf("read user: %w", err)
		}
		user.Admin = admin == 1
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

func (s *SQLite) SetUserAdmin(ctx context.Context, username string, admin bool) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE users SET is_admin = ?
		WHERE username = ? AND (? = 1 OR is_admin = 0 OR
			(SELECT COUNT(*) FROM users WHERE is_admin = 1) > 1)
	`, boolInt(admin), username, boolInt(admin))
	if err != nil {
		return fmt.Errorf("change user role: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check user role change: %w", err)
	}
	if rows != 0 {
		return nil
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username = ?)", username).Scan(&exists); err != nil {
		return fmt.Errorf("find user for role change: %w", err)
	}
	if exists == 0 {
		return auth.ErrUserNotFound
	}
	return ErrLastAdmin
}

func (s *SQLite) DeleteUser(ctx context.Context, username string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin user deletion: %w", err)
	}
	defer tx.Rollback()

	var admin int
	err = tx.QueryRowContext(ctx, "SELECT is_admin FROM users WHERE username = ?", username).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.ErrUserNotFound
	}
	if err != nil {
		return fmt.Errorf("find user to delete: %w", err)
	}
	if admin == 1 {
		var admins int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE is_admin = 1").Scan(&admins); err != nil {
			return fmt.Errorf("count administrators: %w", err)
		}
		if admins <= 1 {
			return ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM users WHERE username = ?", username); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit user deletion: %w", err)
	}
	return nil
}
