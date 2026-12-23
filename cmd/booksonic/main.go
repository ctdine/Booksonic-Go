package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/ctdine/Booksonic-Go/internal/auth"
	"github.com/ctdine/Booksonic-Go/internal/library"
	"github.com/ctdine/Booksonic-Go/internal/server"
	"github.com/ctdine/Booksonic-Go/internal/store"
	"github.com/ctdine/Booksonic-Go/internal/users"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: booksonic serve | booksonic user add|list|remove")
	}
	switch args[0] {
	case "serve":
		if len(args) != 1 {
			return errors.New("serve does not accept arguments")
		}
		return serve()
	case "user":
		return runUser(args[1:], stdin, stdout)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve() error {
	credentials, err := credentialsFromEnvironment()
	if err != nil {
		return err
	}
	database, err := openDatabase(context.Background())
	if err != nil {
		return err
	}
	defer closeDatabase(database)

	authenticator, err := auth.NewAuthenticator(credentials, database)
	if err != nil {
		return fmt.Errorf("configure login: %w", err)
	}
	streamLimits, err := streamLimitsFromEnvironment()
	if err != nil {
		return err
	}
	trustedProxies, err := server.ParseTrustedProxies(os.Getenv("BOOKSONIC_TRUSTED_PROXIES"))
	if err != nil {
		return fmt.Errorf("read BOOKSONIC_TRUSTED_PROXIES: %w", err)
	}
	var scanner *library.Scanner
	if libraryDir := os.Getenv("BOOKSONIC_LIBRARY_DIR"); libraryDir != "" {
		scanner, err = library.NewScanner(libraryDir, database, log.Default())
		if err != nil {
			return fmt.Errorf("configure audiobook library: %w", err)
		}
		defer func() {
			if err := scanner.Close(); err != nil {
				log.Printf("close audiobook library: %v", err)
			}
		}()
	}
	restHandler, err := server.NewRESTHandlerWithLimits(authenticator, scanner, database, streamLimits, log.Default())
	if err != nil {
		return fmt.Errorf("configure REST API: %w", err)
	}
	manager, err := users.NewManager(credentials, database)
	if err != nil {
		return fmt.Errorf("configure user management: %w", err)
	}
	adminHandler, err := server.NewAdminHandler(authenticator, manager, database, scanner, log.Default())
	if err != nil {
		return fmt.Errorf("configure administration: %w", err)
	}
	handler := http.NewServeMux()
	handler.Handle("/admin", adminHandler)
	handler.Handle("/admin/", adminHandler)
	handler.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/admin/", http.StatusSeeOther)
			return
		}
		restHandler.ServeHTTP(w, r)
	})
	httpServer := newHTTPServer(listenAddress(), trustedProxies.Handler(handler), streamLimits.MaxHeaderBytes)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- httpServer.ListenAndServe()
	}()
	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("stop HTTP server: %w", err)
		}
		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP: %w", err)
		}
		return nil
	}
}

func listenAddress() string {
	address := os.Getenv("BOOKSONIC_ADDR")
	if address == "" {
		address = "127.0.0.1:4041"
	}
	return address
}

func newHTTPServer(address string, handler http.Handler, maxHeaderBytes int) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

func runUser(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: booksonic user add|list|remove")
	}
	if args[0] != "add" && args[0] != "list" && args[0] != "remove" {
		return fmt.Errorf("unknown user command %q", args[0])
	}
	var credentials *auth.Credentials
	if args[0] == "add" {
		var err error
		credentials, err = credentialsFromEnvironment()
		if err != nil {
			return err
		}
	}
	ctx := context.Background()
	database, err := openDatabase(ctx)
	if err != nil {
		return err
	}
	defer closeDatabase(database)

	switch args[0] {
	case "add":
		flags := flag.NewFlagSet("user add", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		username := flags.String("username", "", "user name")
		admin := flags.Bool("admin", false, "grant administrator access")
		if err := flags.Parse(args[1:]); err != nil {
			return fmt.Errorf("parse user add options: %w", err)
		}
		if flags.NArg() != 0 || *username == "" {
			return errors.New("usage: booksonic user add --username NAME [--admin]; read the password from standard input")
		}
		password, err := readPassword(stdin)
		if err != nil {
			return err
		}
		manager, err := users.NewManager(credentials, database)
		if err != nil {
			return fmt.Errorf("configure user management: %w", err)
		}
		if err := manager.Create(ctx, *username, password, *admin); err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, "User created.")
		return err
	case "list":
		if len(args) != 1 {
			return errors.New("usage: booksonic user list")
		}
		list, err := database.ListUsers(ctx)
		if err != nil {
			return err
		}
		writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "USERNAME\tADMIN"); err != nil {
			return err
		}
		for _, user := range list {
			if _, err := fmt.Fprintf(writer, "%s\t%t\n", user.Username, user.Admin); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return fmt.Errorf("write user list: %w", err)
		}
		return nil
	case "remove":
		flags := flag.NewFlagSet("user remove", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		username := flags.String("username", "", "user name")
		confirm := flags.Bool("confirm", false, "confirm removal")
		if err := flags.Parse(args[1:]); err != nil {
			return fmt.Errorf("parse user remove options: %w", err)
		}
		if flags.NArg() != 0 || *username == "" || !*confirm {
			return errors.New("usage: booksonic user remove --username NAME --confirm")
		}
		if err := database.DeleteUser(ctx, *username); err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, "User removed.")
		return err
	default:
		return fmt.Errorf("unknown user command %q", args[0])
	}
}

func openDatabase(ctx context.Context) (*store.SQLite, error) {
	dataDir := os.Getenv("BOOKSONIC_DATA_DIR")
	if dataDir == "" {
		dataDir = "./data"
	}
	database, err := store.OpenSQLite(ctx, filepath.Join(dataDir, "booksonic.db"))
	if err != nil {
		return nil, fmt.Errorf("open user database: %w", err)
	}
	return database, nil
}

func streamLimitsFromEnvironment() (server.StreamLimits, error) {
	limits := server.DefaultStreamLimits()
	settings := []struct {
		name   string
		target *int
	}{
		{"BOOKSONIC_MAX_STREAMS_PER_USER", &limits.MaxStreamsPerUser},
		{"BOOKSONIC_MAX_STREAMS_TOTAL", &limits.MaxStreamsTotal},
		{"BOOKSONIC_MAX_TRANSCODES_PER_USER", &limits.MaxTranscodesPerUser},
		{"BOOKSONIC_MAX_TRANSCODES_TOTAL", &limits.MaxTranscodesTotal},
		{"BOOKSONIC_MAX_HEADER_BYTES", &limits.MaxHeaderBytes},
	}
	for _, setting := range settings {
		value := os.Getenv(setting.name)
		if value == "" {
			continue
		}
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return server.StreamLimits{}, fmt.Errorf("%s must be a whole number: %w", setting.name, err)
		}
		*setting.target = parsed
	}
	if value := os.Getenv("BOOKSONIC_TRANSCODE_TIMEOUT"); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil {
			return server.StreamLimits{}, fmt.Errorf("BOOKSONIC_TRANSCODE_TIMEOUT must be a duration such as 8h: %w", err)
		}
		limits.TranscodeTimeout = timeout
	}
	if err := limits.Validate(); err != nil {
		return server.StreamLimits{}, fmt.Errorf("invalid stream settings: %w", err)
	}
	return limits, nil
}

func credentialsFromEnvironment() (*auth.Credentials, error) {
	if keyPath := os.Getenv("BOOKSONIC_CREDENTIAL_KEY_FILE"); keyPath != "" {
		key, err := credentialKeyFromFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("read credential key file: %w", err)
		}
		credentials, err := auth.NewCredentials(key)
		if err != nil {
			return nil, fmt.Errorf("configure credential encryption: %w", err)
		}
		return credentials, nil
	}

	keyHex := os.Getenv("BOOKSONIC_CREDENTIAL_KEY")
	if keyHex == "" {
		return nil, errors.New("BOOKSONIC_CREDENTIAL_KEY must contain a 64-character hexadecimal key")
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil || len(key) != 32 {
		return nil, errors.New("BOOKSONIC_CREDENTIAL_KEY must contain a 64-character hexadecimal key")
	}
	credentials, err := auth.NewCredentials(key)
	if err != nil {
		return nil, fmt.Errorf("configure credential encryption: %w", err)
	}
	return credentials, nil
}

func credentialKeyFromFile(path string) (key []byte, returnErr error) {
	// #nosec G703 G304 -- this path comes from operator configuration, not an HTTP request.
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			if returnErr == nil {
				returnErr = fmt.Errorf("close file: %w", err)
			}
			key = nil
		}
	}()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("key file must be a regular file")
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("key file must not be readable or writable by other users")
	}

	data, err := io.ReadAll(io.LimitReader(file, 67))
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}
	if len(data) > 66 {
		return nil, errors.New("key file must contain a 64-character hexadecimal key")
	}
	keyHex := strings.TrimSpace(string(data))
	key, err = hex.DecodeString(keyHex)
	if err != nil || len(key) != 32 {
		return nil, errors.New("key file must contain a 64-character hexadecimal key")
	}
	return key, nil
}

func readPassword(stdin io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(stdin, 1027))
	if err != nil {
		return "", fmt.Errorf("read password from standard input: %w", err)
	}
	if len(data) > 1026 {
		return "", errors.New("password input is too long")
	}
	password := strings.TrimSuffix(string(data), "\n")
	password = strings.TrimSuffix(password, "\r")
	if strings.ContainsAny(password, "\r\n") {
		return "", errors.New("password input must contain one line")
	}
	return password, nil
}

func closeDatabase(database *store.SQLite) {
	if err := database.Close(); err != nil {
		log.Printf("close user database: %v", err)
	}
}
