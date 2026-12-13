package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

func TestDurationMigrationPreservesExistingLibrary(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`
		CREATE TABLE library_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT, library_root TEXT NOT NULL, path TEXT NOT NULL,
			parent_path TEXT, name TEXT NOT NULL, title TEXT NOT NULL, is_root INTEGER NOT NULL DEFAULT 0,
			is_dir INTEGER NOT NULL, is_album INTEGER NOT NULL DEFAULT 0, artist TEXT, album TEXT,
			track INTEGER, size INTEGER NOT NULL DEFAULT 0, modified_ns INTEGER NOT NULL DEFAULT 0,
			generation INTEGER NOT NULL, UNIQUE (library_root, path)
		);
		INSERT INTO library_items (library_root, path, name, title, is_root, is_dir, generation)
		VALUES ('/library', '/library', 'library', 'library', 1, 1, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	roots, err := db.Libraries(ctx)
	if err != nil || len(roots) != 1 || roots[0].Duration != nil {
		t.Fatalf("migrated roots = %+v, %v", roots, err)
	}
	duration := 123
	item := library.Item{Library: "/library", Path: "/library/book.mp3", ParentPath: "/library",
		Name: "book.mp3", Title: "book", Duration: &duration, Size: 42, ModifiedAt: time.Unix(100, 0)}
	if _, err := db.SaveScan(ctx, "/library", []library.Item{roots[0], item}); err != nil {
		t.Fatal(err)
	}
	item.Duration = nil
	if _, err := db.SaveScan(ctx, "/library", []library.Item{roots[0], item}); err != nil {
		t.Fatal(err)
	}
	chapters, err := db.Children(ctx, roots[0].ID)
	if err != nil || len(chapters) != 1 || chapters[0].Duration == nil || *chapters[0].Duration != 123 {
		t.Fatalf("unchanged duration not preserved: %+v, %v", chapters, err)
	}
	item.Size++
	if _, err := db.SaveScan(ctx, "/library", []library.Item{roots[0], item}); err != nil {
		t.Fatal(err)
	}
	chapters, err = db.Children(ctx, roots[0].ID)
	if err != nil || len(chapters) != 1 || chapters[0].Duration != nil {
		t.Fatalf("changed file retained stale duration: %+v, %v", chapters, err)
	}
}

func TestSelectedCoverPersistsIndependentlyOfCatalog(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "booksonic.db")
	db, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	cover := library.SelectedCover{Data: []byte("cover"), ContentType: "image/jpeg"}
	if err := db.SaveSelectedCover(ctx, "/library", "Author/Book", cover); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveScan(ctx, "/library", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved, err := db.SelectedCover(ctx, "/library", "Author/Book")
	if err != nil || !bytes.Equal(saved.Data, cover.Data) || saved.ContentType != cover.ContentType {
		t.Fatalf("reopened cover: %+v, %v", saved, err)
	}
	if _, err := db.SelectedCover(ctx, "/another-library", "Author/Book"); !errors.Is(err, library.ErrCoverArtNotFound) {
		t.Fatalf("cover leaked across library roots: %v", err)
	}
	if err := db.DeleteSelectedCover(ctx, "/library", "Author/Book"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SelectedCover(ctx, "/library", "Author/Book"); !errors.Is(err, library.ErrCoverArtNotFound) {
		t.Fatalf("deleted cover still exists: %v", err)
	}
}

func TestSQLiteUserPersistenceAndManagement(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "data", "booksonic.db")
	database, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}

	credentials, err := auth.NewCredentials(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := users.NewManager(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "admin", "secret-password", true); err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "listener", "another-password", false); err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "listener", "duplicate-password", false); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate user returned %v", err)
	}

	user, err := database.FindUser(ctx, "listener")
	if err != nil {
		t.Fatal(err)
	}
	if !userMatchesPassword(t, credentials, user, "another-password") {
		t.Fatal("stored password did not decrypt to the supplied password")
	}
	if user.Admin || len(user.EncryptedPassword) == 0 {
		t.Fatalf("unexpected stored user: %+v", user)
	}

	list, err := database.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Username != "admin" || list[1].Username != "listener" {
		t.Fatalf("unexpected users: %+v", list)
	}
	if list[0].Admin != true || len(list[0].EncryptedPassword) != 0 {
		t.Fatalf("user list exposed credentials or lost admin status: %+v", list[0])
	}

	if err := database.DeleteUser(ctx, "listener"); err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteUser(ctx, "admin"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("deleting last administrator returned %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database, err = OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.FindUser(ctx, "admin"); err != nil {
		t.Fatalf("user data did not persist after reopening: %v", err)
	}
	if _, err := database.FindUser(ctx, "listener"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("deleted user still exists: %v", err)
	}
}

func userMatchesPassword(t *testing.T, credentials *auth.Credentials, user auth.User, want string) bool {
	t.Helper()
	got, err := credentials.Decrypt(user.Username, user.EncryptedPassword)
	if err != nil {
		t.Fatal(err)
	}
	return got == want
}

func TestChangePasswordPersistsEncryptedCredential(t *testing.T) {
	ctx := context.Background()
	database, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	credentials, err := auth.NewCredentials(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := users.NewManager(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "listener", "old-password", false); err != nil {
		t.Fatal(err)
	}
	if err := manager.ChangePassword(ctx, "listener", "new-password"); err != nil {
		t.Fatal(err)
	}
	user, err := database.FindUser(ctx, "listener")
	if err != nil {
		t.Fatal(err)
	}
	if string(user.EncryptedPassword) == "new-password" || !userMatchesPassword(t, credentials, user, "new-password") {
		t.Fatal("new password was not stored encrypted")
	}
	authenticator, err := auth.NewAuthenticator(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authenticator.Authenticate(ctx, "client", "listener", auth.Login{Password: "old-password"}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("old password authentication: %v", err)
	}
	if _, err := authenticator.Authenticate(ctx, "client", "listener", auth.Login{Password: "new-password"}); err != nil {
		t.Fatalf("new password authentication: %v", err)
	}
	if err := manager.ChangePassword(ctx, "missing", "new-password"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("changing a missing user's password: %v", err)
	}
	if err := manager.ChangePassword(ctx, "listener", ""); !errors.Is(err, users.ErrInvalidInput) {
		t.Fatalf("empty password: %v", err)
	}
}

func TestLibraryScanPersistenceAndReplacement(t *testing.T) {
	ctx := context.Background()
	database, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	root := filepath.Join(t.TempDir(), "library")
	authorPath := filepath.Join(root, "Alex Example")
	bookPath := filepath.Join(authorPath, "The Quiet Voyage")
	chapterPath := filepath.Join(bookPath, "01 - Chapter 1.mp3")
	now := time.Now().UTC()
	track := 1
	items := []library.Item{
		{Library: root, Path: root, Name: "library", Title: "library", IsRoot: true, IsDir: true, ModifiedAt: now},
		{Library: root, Path: authorPath, ParentPath: root, Name: "Alex Example", Title: "Alex Example", IsDir: true, ModifiedAt: now},
		{Library: root, Path: bookPath, ParentPath: authorPath, Name: "The Quiet Voyage", Title: "The Quiet Voyage", IsDir: true, IsAlbum: true, ModifiedAt: now},
		{Library: root, Path: chapterPath, ParentPath: bookPath, Name: "01 - Chapter 1.mp3", Title: "Chapter 1", Track: &track, ModifiedAt: now},
	}
	rootID, err := database.SaveScan(ctx, root, items)
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := database.Libraries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(libraries) != 1 || libraries[0].ID != rootID {
		t.Fatalf("unexpected libraries: %+v", libraries)
	}
	authors, err := database.Children(ctx, rootID)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 || authors[0].Name != "Alex Example" {
		t.Fatalf("unexpected author directories: %+v", authors)
	}
	authorMatches, err := database.SearchArtists(ctx, rootID, "alex", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(authorMatches) != 1 || authorMatches[0].ID != authors[0].ID {
		t.Fatalf("unexpected author search results: %+v", authorMatches)
	}
	books, err := database.Children(ctx, authors[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Name != "The Quiet Voyage" {
		t.Fatalf("unexpected book directories: %+v", books)
	}
	matches, err := database.SearchAlbums(ctx, rootID, "Quiet Voyage", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].ID != books[0].ID {
		t.Fatalf("unexpected album search results: %+v", matches)
	}
	songMatches, err := database.SearchSongs(ctx, rootID, "chapter", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(songMatches) != 1 || songMatches[0].Title != "Chapter 1" || songMatches[0].Track == nil || *songMatches[0].Track != 1 {
		t.Fatalf("unexpected chapter search results: %+v", songMatches)
	}

	rootIDAfterRescan, err := database.SaveScan(ctx, root, items[:3])
	if err != nil {
		t.Fatal(err)
	}
	if rootIDAfterRescan != rootID {
		t.Fatalf("root ID changed from %d to %d after rescan", rootID, rootIDAfterRescan)
	}
	books, err = database.Children(ctx, authors[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	chapters, err := database.Children(ctx, books[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 0 {
		t.Fatalf("removed chapter remained after rescan: %+v", chapters)
	}
	if _, err := database.ItemByID(ctx, -1); !errors.Is(err, library.ErrItemNotFound) {
		t.Fatalf("missing library item returned %v", err)
	}
}

func TestLibraryStatisticsTrackCompletedScans(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := filepath.Join(t.TempDir(), "library")
	other := filepath.Join(t.TempDir(), "other")
	author := filepath.Join(root, "author")
	book := filepath.Join(author, "book")
	items := []library.Item{
		{Path: root, IsRoot: true, IsDir: true},
		{Path: author, ParentPath: root, IsDir: true},
		{Path: book, ParentPath: author, IsDir: true, IsAlbum: true},
		{Path: filepath.Join(book, "one.mp3"), ParentPath: book},
		{Path: filepath.Join(book, "two.mp3"), ParentPath: book},
	}
	stats, err := db.LibraryStatistics(ctx, root)
	if err != nil || stats != (library.Statistics{}) {
		t.Fatalf("unscanned library: %+v, %v", stats, err)
	}
	if _, err := db.SaveScan(ctx, root, items); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveScan(ctx, other, []library.Item{
		{Path: other, IsRoot: true, IsDir: true},
		{Path: filepath.Join(other, "unrelated.mp3"), ParentPath: other},
	}); err != nil {
		t.Fatal(err)
	}
	stats, err = db.LibraryStatistics(ctx, root)
	want := library.Statistics{Scanned: true, Authors: 1, BookFolders: 1, AudioFiles: 2}
	if err != nil || stats != want {
		t.Fatalf("scanned library: got %+v, %v; want %+v", stats, err, want)
	}
	if _, err := db.SaveScan(ctx, root, items[:1]); err != nil {
		t.Fatal(err)
	}
	stats, err = db.LibraryStatistics(ctx, root)
	if err != nil || stats != (library.Statistics{Scanned: true}) {
		t.Fatalf("empty rescanned library: %+v, %v", stats, err)
	}
}

func TestBookmarkPersistenceIsPerUser(t *testing.T) {
	ctx := context.Background()
	database, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "booksonic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	credentials, err := auth.NewCredentials(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := users.NewManager(credentials, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "first", "password-one", false); err != nil {
		t.Fatal(err)
	}
	if err := manager.Create(ctx, "second", "password-two", false); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(t.TempDir(), "library")
	chapterPath := filepath.Join(root, "01 - Chapter.mp3")
	now := time.Now().UTC()
	rootID, err := database.SaveScan(ctx, root, []library.Item{
		{Library: root, Path: root, Name: "library", Title: "library", IsRoot: true, IsDir: true, ModifiedAt: now},
		{Library: root, Path: chapterPath, ParentPath: root, Name: "01 - Chapter.mp3", Title: "Chapter", ModifiedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := database.Children(ctx, rootID)
	if err != nil {
		t.Fatal(err)
	}
	if len(libraries) != 1 {
		t.Fatalf("unexpected root children: %+v", libraries)
	}

	if err := database.CreateOrUpdateBookmark(ctx, "first", libraries[0].ID, 500, "first note"); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateOrUpdateBookmark(ctx, "second", libraries[0].ID, 1000, ""); err != nil {
		t.Fatal(err)
	}
	first, err := database.ListBookmarks(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := database.ListBookmarks(ctx, "second")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].PositionMillis != 500 || first[0].Comment != "first note" {
		t.Fatalf("unexpected first bookmark: %+v", first)
	}
	if len(second) != 1 || second[0].PositionMillis != 1000 {
		t.Fatalf("unexpected second bookmark: %+v", second)
	}
	if err := database.DeleteBookmark(ctx, "first", libraries[0].ID); err != nil {
		t.Fatal(err)
	}
	first, err = database.ListBookmarks(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 0 {
		t.Fatalf("deleted bookmark remained: %+v", first)
	}
}
