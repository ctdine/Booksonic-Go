package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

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
