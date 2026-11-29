package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrUserNotFound       = errors.New("user not found")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrRateLimited        = errors.New("too many failed login attempts")
)

type User struct {
	Username          string
	EncryptedPassword []byte
	Admin             bool
	CredentialVersion [sha256.Size]byte
}

type UserStore interface {
	FindUser(ctx context.Context, username string) (User, error)
}

type Login struct {
	Password string
	Token    string
	Salt     string
}

type attempt struct {
	failures int
	expires  time.Time
}

type attemptKey struct {
	client   string
	username string
}

type Authenticator struct {
	credentials *Credentials
	users       UserStore
	mu          sync.Mutex
	attempts    map[attemptKey]attempt
	now         func() time.Time
}

const (
	maxFailures = 5
	maxClients  = 4096
	maxUsername = 256
	lockPeriod  = time.Minute
)

func NewAuthenticator(credentials *Credentials, users UserStore) (*Authenticator, error) {
	if credentials == nil || users == nil {
		return nil, errors.New("credential encryption and user store are required")
	}
	return &Authenticator{
		credentials: credentials,
		users:       users,
		attempts:    make(map[attemptKey]attempt),
		now:         time.Now,
	}, nil
}

func (a *Authenticator) Authenticate(ctx context.Context, client, username string, login Login) (User, error) {
	if client == "" {
		return User{}, errors.New("client address is required")
	}
	if len(username) > maxUsername {
		return User{}, ErrInvalidCredentials
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now()
	for key, value := range a.attempts {
		if !now.Before(value.expires) {
			delete(a.attempts, key)
		}
	}
	key := attemptKey{client: client, username: username}
	current, exists := a.attempts[key]
	if current.failures >= maxFailures {
		return User{}, ErrRateLimited
	}
	if !exists && len(a.attempts) >= maxClients {
		var oldestKey attemptKey
		var oldestExpiry time.Time
		for candidate, value := range a.attempts {
			if oldestExpiry.IsZero() || value.expires.Before(oldestExpiry) {
				oldestKey = candidate
				oldestExpiry = value.expires
			}
		}
		delete(a.attempts, oldestKey)
	}

	user, err := a.users.FindUser(ctx, username)
	if err != nil {
		if !errors.Is(err, ErrUserNotFound) {
			return User{}, fmt.Errorf("look up user: %w", err)
		}
		// Still perform a secret comparison when the username is unknown.
		VerifyPassword("invalid-user-placeholder", login.Password)
		a.fail(key, current, now)
		return User{}, ErrInvalidCredentials
	}
	password, err := a.credentials.Decrypt(user.Username, user.EncryptedPassword)
	if err != nil {
		return User{}, fmt.Errorf("read encrypted credential: %w", err)
	}
	valid := false
	if login.Token != "" && login.Salt != "" {
		valid = VerifyToken(password, login.Salt, login.Token)
	} else if login.Password != "" {
		valid = VerifyPassword(password, login.Password)
	}
	if !valid {
		a.fail(key, current, now)
		return User{}, ErrInvalidCredentials
	}
	delete(a.attempts, key)
	user.CredentialVersion = sha256.Sum256(user.EncryptedPassword)
	user.EncryptedPassword = nil
	return user, nil
}

func (a *Authenticator) fail(key attemptKey, current attempt, now time.Time) {
	current.expires = now.Add(lockPeriod)
	current.failures++
	a.attempts[key] = current
}
