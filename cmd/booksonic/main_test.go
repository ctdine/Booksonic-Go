package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/server"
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

func TestCredentialsFromProtectedFile(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "credential-key")
	if err := os.WriteFile(keyPath, []byte(strings.Repeat("08", 32)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY_FILE", keyPath)
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY", "")

	credentials, err := credentialsFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := credentials.Encrypt("listener", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := auth.NewCredentials(bytes.Repeat([]byte{8}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expected.Decrypt("listener", ciphertext); err != nil {
		t.Fatalf("credential file key was not used: %v", err)
	}
}

func TestCredentialsFromFileRejectsReadableByOthers(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "credential-key")
	if err := os.WriteFile(keyPath, []byte(strings.Repeat("08", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keyPath, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY_FILE", keyPath)
	t.Setenv("BOOKSONIC_CREDENTIAL_KEY", strings.Repeat("07", 32))

	if _, err := credentialsFromEnvironment(); err == nil {
		t.Fatal("credential key file readable by other users was accepted")
	}
}

func TestStreamLimitSettingsUseDefaultsAndAllowOverrides(t *testing.T) {
	for _, name := range []string{
		"BOOKSONIC_MAX_STREAMS_PER_USER",
		"BOOKSONIC_MAX_STREAMS_TOTAL",
		"BOOKSONIC_MAX_TRANSCODES_PER_USER",
		"BOOKSONIC_MAX_TRANSCODES_TOTAL",
		"BOOKSONIC_MAX_HEADER_BYTES",
		"BOOKSONIC_TRANSCODE_TIMEOUT",
	} {
		t.Setenv(name, "")
	}
	got, err := streamLimitsFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if want := server.DefaultStreamLimits(); got != want {
		t.Fatalf("default stream settings = %+v, want %+v", got, want)
	}

	t.Setenv("BOOKSONIC_MAX_STREAMS_PER_USER", "3")
	t.Setenv("BOOKSONIC_MAX_STREAMS_TOTAL", "6")
	t.Setenv("BOOKSONIC_MAX_TRANSCODES_PER_USER", "1")
	t.Setenv("BOOKSONIC_MAX_TRANSCODES_TOTAL", "2")
	t.Setenv("BOOKSONIC_MAX_HEADER_BYTES", "32768")
	t.Setenv("BOOKSONIC_TRANSCODE_TIMEOUT", "2h")
	got, err = streamLimitsFromEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	want := server.StreamLimits{
		MaxStreamsPerUser:    3,
		MaxStreamsTotal:      6,
		MaxTranscodesPerUser: 1,
		MaxTranscodesTotal:   2,
		MaxHeaderBytes:       32768,
		TranscodeTimeout:     2 * time.Hour,
	}
	if got != want {
		t.Fatalf("overridden stream settings = %+v, want %+v", got, want)
	}
}

func TestHTTPServerRejectsOversizedHeadersWithoutWriteTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpServer := newHTTPServer(listener.Addr().String(), http.NotFoundHandler(), 16*1024)
	if httpServer.WriteTimeout != 0 {
		t.Fatalf("HTTP write timeout = %s, want no blanket timeout", httpServer.WriteTimeout)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- httpServer.Serve(listener) }()
	defer func() {
		_ = httpServer.Close()
		<-serveDone
	}()

	connection, err := net.DialTimeout("tcp", listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(connection, "GET / HTTP/1.1\r\nHost: localhost\r\nX-Large: %s\r\n\r\n",
		strings.Repeat("x", 20*1024)); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(connection).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if fields := strings.Fields(status); len(fields) < 2 || fields[1] != "431" {
		t.Fatalf("oversized request returned %q, want HTTP 431", status)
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
