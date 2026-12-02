package authentication

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/go-cryo/cryo/internal/repository"
	"github.com/google/uuid"
	"github.com/govengers/auth/password"
)

// EnsureAdmin creates the admin user when no user exists yet (AUTH-008): a random password, stored as an
// Argon2id hash and, for the operator to read, in the PASSWORD key of the Secret secretName. It reports
// whether it created the admin; existing users are never touched.
func EnsureAdmin(ctx context.Context, users *repository.UserRepository, username, secretName string) (bool, error) {
	hasUsers, err := users.HasUsers(ctx)
	if err != nil {
		return false, fmt.Errorf("checking for users: %w", err)
	}
	if hasUsers {
		return false, nil
	}
	plainPassword := rand.Text() // 26 base32 characters, 128 bits
	hash, err := password.Hash(plainPassword, password.DefaultParameters())
	if err != nil {
		return false, fmt.Errorf("hashing the admin password: %w", err)
	}
	admin := &password.User{ID: uuid.New(), Username: &username, PasswordHash: hash}
	if err := users.CreateAdmin(ctx, secretName, admin, plainPassword); err != nil {
		return false, fmt.Errorf("creating the admin user: %w", err)
	}
	return true, nil
}
