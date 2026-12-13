package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/auth"
)

func TestConcurrentAdminDemotionsPreserveAdministrator(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "booksonic.db")
	first, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, name := range []string{"alice", "bob"} {
		if err := first.CreateUser(ctx, auth.User{Username: name, Admin: true, EncryptedPassword: []byte("encrypted")}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; results <- first.SetUserAdmin(ctx, "alice", false) }()
	go func() { <-start; results <- second.SetUserAdmin(ctx, "bob", false) }()
	close(start)
	succeeded, blocked := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrLastAdmin):
			blocked++
		default:
			t.Fatalf("unexpected role update error: %v", err)
		}
	}
	if succeeded != 1 || blocked != 1 {
		t.Fatalf("concurrent role updates: %d succeeded, %d blocked", succeeded, blocked)
	}
	list, err := first.ListUsers(ctx)
	if err != nil || len(list) != 2 || list[0].Admin == list[1].Admin {
		t.Fatalf("expected one administrator: %+v, %v", list, err)
	}
}
