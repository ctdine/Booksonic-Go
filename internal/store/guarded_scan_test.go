package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
)

func guardedItems(root string, from, to int) []library.Item {
	items := []library.Item{{Path: root, IsRoot: true, IsDir: true}}
	for i := from; i < to; i++ {
		items = append(items, library.Item{Path: filepath.Join(root, fmt.Sprintf("%03d.mp3", i)), ParentPath: root})
	}
	return items
}

func TestSaveGuardedScan(t *testing.T) {
	const root = "/library"
	for _, test := range []struct {
		name     string
		known    int
		from, to int
		missing  int // zero when the scan should be saved
	}{
		{"first scan of an empty library", 0, 0, 0, 0},
		{"nothing changed", 30, 0, 30, 0},
		{"small removal", 30, 0, 28, 0},
		{"exactly half missing", 20, 0, 10, 0},
		{"just over half missing", 20, 0, 9, 11},
		{"all missing", 30, 0, 0, 30},
		{"all missing from a small library", 1, 0, 0, 1},
		{"most missing from a small library", 19, 0, 1, 0},
		{"replaced by different files", 20, 100, 140, 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rootID, err := db.SaveGuardedScan(ctx, root, guardedItems(root, 0, test.known))
			if err != nil {
				t.Fatalf("first scan: %v", err)
			}
			before, err := db.Children(ctx, rootID)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.CreateUser(ctx, auth.User{Username: "listener", EncryptedPassword: []byte("x")}); err != nil {
				t.Fatal(err)
			}
			for _, item := range before {
				if err := db.CreateOrUpdateBookmark(ctx, "listener", item.ID, 500, ""); err != nil {
					t.Fatal(err)
				}
			}

			next := guardedItems(root, test.from, test.to)
			_, err = db.SaveGuardedScan(ctx, root, next)
			after, listErr := db.Children(ctx, rootID)
			if listErr != nil {
				t.Fatal(listErr)
			}
			marks, listErr := db.ListBookmarks(ctx, "listener")
			if listErr != nil {
				t.Fatal(listErr)
			}
			if test.missing == 0 {
				if err != nil || len(after) != len(next)-1 {
					t.Fatalf("scan was not saved: %d files, %v", len(after), err)
				}
				return
			}
			var missing *library.MissingFilesError
			if !errors.As(err, &missing) || missing.Known != test.known || missing.Missing != test.missing {
				t.Fatalf("got error %v, want %d of %d missing", err, test.missing, test.known)
			}
			if !reflect.DeepEqual(before, after) || len(marks) != test.known {
				t.Fatalf("refused scan changed the library: %d files, %d bookmarks", len(after), len(marks))
			}
			if _, err := db.SaveScan(ctx, root, next); err != nil {
				t.Fatalf("unguarded scan: %v", err)
			}
			if marks, err = db.ListBookmarks(ctx, "listener"); err != nil || len(marks) != test.known-test.missing {
				t.Fatalf("unguarded scan left %d bookmarks, %v; want %d", len(marks), err, test.known-test.missing)
			}
		})
	}
}
