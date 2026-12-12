package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ctdine/Booksonic-Go/internal/store"
)

func TestUserCommands(t *testing.T) {
	t.Setenv("BOOKSONIC_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY", strings.Repeat("07", 32))

	var output bytes.Buffer
	if err := run([]string{"user", "add", "--username", "admin", "--admin"}, strings.NewReader("admin-password\n"), &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != "User created.\n" {
		t.Fatalf("add output = %q", output.String())
	}

	output.Reset()
	if err := run([]string{"user", "add", "--username", "listener"}, strings.NewReader("listener-password\n"), &output); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := run([]string{"user", "list"}, nil, &output); err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(output.String())
	want := []string{"USERNAME", "ADMIN", "admin", "true", "listener", "false"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("user list = %v, want %v", got, want)
	}

	if err := run([]string{"user", "remove", "--username", "admin", "--confirm"}, nil, &output); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("removing the only administrator returned %v", err)
	}
	if err := run([]string{"user", "remove", "--username", "listener", "--confirm"}, nil, &output); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"user", "remove", "--username", "admin"}, nil, &output); err == nil {
		t.Fatal("removing a user without confirmation unexpectedly succeeded")
	}
}

func TestUserAddRequiresEncryptionKey(t *testing.T) {
	t.Setenv("BOOKSONIC_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY", "")
	if err := run([]string{"user", "add", "--username", "admin", "--admin"}, strings.NewReader("password\n"), &bytes.Buffer{}); err == nil {
		t.Fatal("user add succeeded without an encryption key")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("BOOKSONIC_DATA_DIR"), "booksonic.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("database was created despite invalid key: %v", err)
	}
}

func TestReadPasswordRejectsMultipleLines(t *testing.T) {
	if _, err := readPassword(strings.NewReader("first\nsecond\n")); err == nil {
		t.Fatal("multiple password lines were accepted")
	}
}

func TestDefaultListenAddressIsLoopback(t *testing.T) {
	t.Setenv("BOOKSONIC_ADDR", "")
	if got, want := listenAddress(), "127.0.0.1:4041"; got != want {
		t.Fatalf("default listen address = %q, want %q", got, want)
	}
}
