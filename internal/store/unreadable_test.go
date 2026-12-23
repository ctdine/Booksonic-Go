package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
)

func TestUnreadableMigrationKeepsDataAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "booksonic.db")
	items := []library.Item{
		{Path: "/library", IsRoot: true, IsDir: true},
		{Path: "/library/one.mp3", ParentPath: "/library", Name: "one.mp3"},
	}
	db, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	rootID, err := db.SaveScan(ctx, "/library", items)
	if err != nil {
		t.Fatal(err)
	}
	files, err := db.Children(ctx, rootID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files: %+v, %v", files, err)
	}
	if err := db.CreateUser(ctx, auth.User{Username: "listener", EncryptedPassword: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateOrUpdateBookmark(ctx, "listener", files[0].ID, 500, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Return the database to the layout used before this column was added.
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec("ALTER TABLE library_items DROP COLUMN unreadable"); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	for _, want := range []int{0, 1} {
		db, err := OpenSQLite(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		marks, err := db.ListBookmarks(ctx, "listener")
		if err != nil || len(marks) != 1 {
			t.Fatalf("bookmarks: %+v, %v", marks, err)
		}
		unreadable, err := db.UnreadableFiles(ctx, "/library", 10)
		if err != nil || len(unreadable) != want {
			t.Fatalf("got %d unreadable files, %v; want %d", len(unreadable), err, want)
		}
		items[1].Unreadable = true
		if _, err := db.SaveScan(ctx, "/library", items); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
