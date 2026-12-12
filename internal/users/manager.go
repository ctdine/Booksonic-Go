package users

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ctdine/Booksonic-Go/internal/auth"
)

type Store interface {
	CreateUser(ctx context.Context, user auth.User) error
	UpdateUserPassword(ctx context.Context, username string, encrypted []byte) error
}

var ErrInvalidInput = errors.New("invalid user information")

type Manager struct {
	credentials *auth.Credentials
	store       Store
}

func NewManager(credentials *auth.Credentials, store Store) (*Manager, error) {
	if credentials == nil || store == nil {
		return nil, errors.New("credential encryption and user store are required")
	}
	return &Manager{credentials: credentials, store: store}, nil
}

func (m *Manager) Create(ctx context.Context, username, password string, admin bool) error {
	if err := validate(username, password); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	encrypted, err := m.credentials.Encrypt(username, password)
	if err != nil {
		return fmt.Errorf("encrypt user password: %w", err)
	}
	if err := m.store.CreateUser(ctx, auth.User{
		Username:          username,
		EncryptedPassword: encrypted,
		Admin:             admin,
	}); err != nil {
		return fmt.Errorf("save user: %w", err)
	}
	return nil
}

func (m *Manager) ChangePassword(ctx context.Context, username, password string) error {
	if err := validate(username, password); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	encrypted, err := m.credentials.Encrypt(username, password)
	if err != nil {
		return fmt.Errorf("encrypt user password: %w", err)
	}
	if err := m.store.UpdateUserPassword(ctx, username, encrypted); err != nil {
		return fmt.Errorf("change user password: %w", err)
	}
	return nil
}

func validate(username, password string) error {
	if !utf8.ValidString(username) || strings.TrimSpace(username) != username || len(username) == 0 || len(username) > 64 {
		return errors.New("username must be 1 to 64 bytes with no leading or trailing whitespace")
	}
	for _, r := range username {
		if unicode.IsControl(r) {
			return errors.New("username cannot contain control characters")
		}
	}
	if !utf8.ValidString(password) || len(password) == 0 || len(password) > 1024 {
		return errors.New("password must be 1 to 1024 bytes")
	}
	return nil
}
