package auth

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type testStore struct {
	user User
	err  error
}

func (s testStore) FindUser(_ context.Context, username string) (User, error) {
	if s.err != nil {
		return User{}, s.err
	}
	if username != s.user.Username {
		return User{}, ErrUserNotFound
	}
	return s.user, nil
}

func testAuthenticator(t *testing.T) (*Authenticator, *time.Time) {
	t.Helper()
	credentials, err := NewCredentials(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := credentials.Encrypt("listener", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAuthenticator(credentials, testStore{user: User{Username: "listener", EncryptedPassword: encrypted}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	a.now = func() time.Time { return now }
	return a, &now
}

func TestAuthenticate(t *testing.T) {
	a, _ := testAuthenticator(t)
	ctx := context.Background()
	token := md5.Sum([]byte("test-passwordsalt"))
	for _, login := range []Login{
		{Password: "test-password"},
		{Token: hex.EncodeToString(token[:]), Salt: "salt"},
	} {
		user, err := a.Authenticate(ctx, "client", "listener", login)
		if err != nil || user.Username != "listener" || user.EncryptedPassword != nil {
			t.Fatalf("valid login failed or exposed encrypted credential: %v", err)
		}
	}
	if _, err := a.Authenticate(ctx, "client", "listener", Login{Password: "wrong"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := a.Authenticate(ctx, "client", "missing", Login{Password: "wrong"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("missing user: %v", err)
	}
}

func TestLoginLimitAndExpiry(t *testing.T) {
	a, now := testAuthenticator(t)
	ctx := context.Background()
	for i := 0; i < maxFailures; i++ {
		if _, err := a.Authenticate(ctx, "client", "listener", Login{Password: "wrong"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.Authenticate(ctx, "client", "listener", Login{Password: "test-password"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	if _, err := a.Authenticate(ctx, "other-client", "listener", Login{Password: "test-password"}); err != nil {
		t.Fatalf("different client blocked: %v", err)
	}
	*now = now.Add(lockPeriod)
	if _, err := a.Authenticate(ctx, "client", "listener", Login{Password: "test-password"}); err != nil {
		t.Fatalf("login after lock expiry: %v", err)
	}
}

func TestLoginLimitConcurrentFailures(t *testing.T) {
	a, _ := testAuthenticator(t)
	var wg sync.WaitGroup
	errs := make(chan error, maxFailures*2)
	for i := 0; i < maxFailures*2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.Authenticate(context.Background(), "client", "listener", Login{Password: "wrong"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	var invalid, limited int
	for err := range errs {
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			invalid++
		case errors.Is(err, ErrRateLimited):
			limited++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if invalid != maxFailures || limited != maxFailures {
		t.Fatalf("got %d invalid and %d limited attempts", invalid, limited)
	}
}

func TestLoginLimitSeparatesUsers(t *testing.T) {
	a, _ := testAuthenticator(t)
	ctx := context.Background()
	for i := 0; i < maxFailures; i++ {
		if _, err := a.Authenticate(ctx, "client", "missing", Login{Password: "wrong"}); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.Authenticate(ctx, "client", "listener", Login{Password: "test-password"}); err != nil {
		t.Fatalf("a different user's failures blocked a valid login: %v", err)
	}
	if _, err := a.Authenticate(ctx, "client", "missing", Login{Password: "wrong"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("a different user's login cleared the limit: %v", err)
	}
}

func TestLoginLimiterCapacityDoesNotBlockNewKeys(t *testing.T) {
	a, now := testAuthenticator(t)
	for i := 0; i < maxClients; i++ {
		a.attempts[attemptKey{
			client:   fmt.Sprintf("client-%d", i),
			username: "made-up-user",
		}] = attempt{failures: 1, expires: now.Add(lockPeriod)}
	}

	if _, err := a.Authenticate(context.Background(), "new-client", "listener", Login{Password: "test-password"}); err != nil {
		t.Fatalf("new valid login was blocked when the limiter was full: %v", err)
	}
	if len(a.attempts) > maxClients {
		t.Fatalf("limiter grew to %d entries, maximum is %d", len(a.attempts), maxClients)
	}
}

func TestAuthenticateRejectsOverlongUsernameWithoutRecordingIt(t *testing.T) {
	a, _ := testAuthenticator(t)
	username := strings.Repeat("x", 257)
	if _, err := a.Authenticate(context.Background(), "client", username, Login{Password: "wrong"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("overlong username returned %v, want invalid credentials", err)
	}
	if len(a.attempts) != 0 {
		t.Fatalf("overlong username created %d limiter entries", len(a.attempts))
	}
}

func TestStoreFailureIsNotAnAuthenticationFailure(t *testing.T) {
	a, _ := testAuthenticator(t)
	failure := errors.New("database unavailable")
	a.users = testStore{err: failure}
	if _, err := a.Authenticate(context.Background(), "client", "listener", Login{Password: "wrong"}); !errors.Is(err, failure) {
		t.Fatalf("store failure not surfaced: %v", err)
	}
}
