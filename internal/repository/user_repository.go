package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/google/uuid"
	"github.com/govengers/auth/password"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

const userSelector = cryokubernetes.LabelAuthUser + "=true"

// Data keys of a user Secret. USER_ID, USERNAME, EMAIL and PASSWORD_HASH are the format the admin
// bootstrap has always written; the TOTP keys are absent until a second factor is enrolled.
const (
	keyUserID           = "USER_ID"
	keyUsername         = "USERNAME"
	keyEmail            = "EMAIL"
	keyPasswordHash     = "PASSWORD_HASH"
	keyPlainPassword    = "PASSWORD" // the generated admin password, for the operator to read
	keyTOTPEnabled      = "TOTP_ENABLED"
	keyTOTPSecret       = "TOTP_SECRET"
	keyBackupCodeHashes = "BACKUP_CODE_HASHES" // newline separated
	// labelTrue is the value of a set flag, in the user label and in TOTP_ENABLED.
	labelTrue       = "true"
	keyTOTPAttempts = "TOTP_ATTEMPTS"
	keyTOTPStep     = "TOTP_STEP" // RFC 3339 with nanoseconds
)

// UserRepositoryOptions configures a UserRepository.
type UserRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // where the user Secrets live; empty means "default"
}

// UserRepository is the password.Storage of the password login: one labeled Secret per user. Usernames
// and emails are matched ignoring case. Every write is a compare-and-swap on the read resourceVersion,
// retried on a conflict; a mutex serializes the writes of this process, so the uniqueness checks of
// CreateUser and the counters hold within the single controller replica.
type UserRepository struct {
	clientSet kubernetes.Interface
	namespace string
	writes    sync.Mutex
}

var _ password.Storage = (*UserRepository)(nil)

func NewUserRepository(options *UserRepositoryOptions) (*UserRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("user repository: ClientSet is required")
	}
	return &UserRepository{clientSet: options.ClientSet, namespace: targetNamespace(options.Namespace, "")}, nil
}

// HasUsers reports whether any user exists.
func (r *UserRepository) HasUsers(ctx context.Context) (bool, error) {
	secrets, err := r.clientSet.CoreV1().Secrets(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: userSelector})
	if err != nil {
		return false, fmt.Errorf("listing user secrets: %w", mapError(err))
	}
	return len(secrets.Items) > 0, nil
}

// CreateUser stores a new user in the Secret cryo-user-<id>.
func (r *UserRepository) CreateUser(ctx context.Context, user *password.User) error {
	if user == nil {
		return errors.New("creating user: user is nil")
	}
	return r.create(ctx, "cryo-user-"+user.ID.String(), user, nil)
}

// CreateAdmin stores the bootstrap admin in the Secret secretName, together with its plaintext password
// for the operator to read.
func (r *UserRepository) CreateAdmin(ctx context.Context, secretName string, user *password.User, plainPassword string) error {
	if user == nil {
		return errors.New("creating admin: user is nil")
	}
	return r.create(ctx, secretName, user, map[string][]byte{keyPlainPassword: []byte(plainPassword)})
}

func (r *UserRepository) create(ctx context.Context, secretName string, user *password.User, extra map[string][]byte) error {
	r.writes.Lock()
	defer r.writes.Unlock()
	users, err := r.list(ctx)
	if err != nil {
		return err
	}
	for _, existing := range users {
		if existing.ID == user.ID || sameIdentifier(existing.Username, user.Username) || sameIdentifier(existing.Email, user.Email) {
			return password.ErrUserExists
		}
	}
	data := map[string][]byte{
		keyUserID:       []byte(user.ID.String()),
		keyUsername:     []byte(valueOrEmpty(user.Username)),
		keyEmail:        []byte(valueOrEmpty(user.Email)),
		keyPasswordHash: []byte(user.PasswordHash),
	}
	for key, value := range extra {
		data[key] = value
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: r.namespace,
			Labels:    map[string]string{cryokubernetes.LabelAuthUser: labelTrue},
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
	_, err = r.clientSet.CoreV1().Secrets(r.namespace).Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("creating user secret %s: %w: %w", secretName, password.ErrUserExists, err)
	}
	if err != nil {
		return fmt.Errorf("creating user secret %s: %w", secretName, mapError(err))
	}
	return nil
}

// GetUserByUsername returns the user with username, ignoring case.
func (r *UserRepository) GetUserByUsername(ctx context.Context, username string) (*password.User, error) {
	return r.find(ctx, func(user *password.User) bool { return sameIdentifier(user.Username, &username) })
}

// GetUserByEmail returns the user with email, ignoring case.
func (r *UserRepository) GetUserByEmail(ctx context.Context, email string) (*password.User, error) {
	return r.find(ctx, func(user *password.User) bool { return sameIdentifier(user.Email, &email) })
}

// GetUserByID returns the user with id.
func (r *UserRepository) GetUserByID(ctx context.Context, id uuid.UUID) (*password.User, error) {
	return r.find(ctx, func(user *password.User) bool { return user.ID == id })
}

// UpdatePasswordHash replaces the hash only while the stored one is still currentHash.
func (r *UserRepository) UpdatePasswordHash(ctx context.Context, id uuid.UUID, currentHash, newHash string) error {
	return r.modify(ctx, id, func(data map[string][]byte) bool {
		if string(data[keyPasswordHash]) != currentHash {
			return false
		}
		data[keyPasswordHash] = []byte(newHash)
		return true
	})
}

// ConsumeTOTPAttempt reserves one second-factor attempt below maximum.
func (r *UserRepository) ConsumeTOTPAttempt(ctx context.Context, id uuid.UUID, maximum int) (int, error) {
	remaining, exhausted := 0, false
	err := r.modify(ctx, id, func(data map[string][]byte) bool {
		remaining, exhausted = 0, false                            // reset for a retried read
		attempts, _ := strconv.Atoi(string(data[keyTOTPAttempts])) // absent or unreadable counts as none used
		if attempts >= maximum {
			exhausted = true
			return false
		}
		data[keyTOTPAttempts] = []byte(strconv.Itoa(attempts + 1))
		remaining = maximum - attempts - 1
		return true
	})
	if err == nil && exhausted {
		err = password.ErrTOTPAttemptsExhausted
	}
	return remaining, err
}

// ResetTOTPAttempts sets the attempt counter to zero.
func (r *UserRepository) ResetTOTPAttempts(ctx context.Context, id uuid.UUID) error {
	return r.modify(ctx, id, func(data map[string][]byte) bool {
		data[keyTOTPAttempts] = []byte("0")
		return true
	})
}

// ConsumeTOTPStep records step when it is later than the stored one.
func (r *UserRepository) ConsumeTOTPStep(ctx context.Context, id uuid.UUID, step time.Time) (bool, error) {
	consumed := false
	err := r.modify(ctx, id, func(data map[string][]byte) bool {
		consumed = false // reset for a retried read
		if stored, err := time.Parse(time.RFC3339Nano, string(data[keyTOTPStep])); err == nil && !stored.Before(step) {
			return false
		}
		data[keyTOTPStep] = []byte(step.UTC().Format(time.RFC3339Nano))
		consumed = true
		return true
	})
	return consumed, err
}

// ConsumeBackupCode removes hash from the backup codes and reports whether it was there.
func (r *UserRepository) ConsumeBackupCode(ctx context.Context, id uuid.UUID, hash string) (bool, error) {
	consumed := false
	err := r.modify(ctx, id, func(data map[string][]byte) bool {
		consumed = false // reset for a retried read
		hashes := splitLines(data[keyBackupCodeHashes])
		index := slices.Index(hashes, hash)
		if index < 0 {
			return false
		}
		data[keyBackupCodeHashes] = []byte(strings.Join(slices.Delete(hashes, index, index+1), "\n"))
		consumed = true
		return true
	})
	return consumed, err
}

// SetTOTP enables TOTP while it is disabled and resets the attempt counter.
func (r *UserRepository) SetTOTP(ctx context.Context, id uuid.UUID, secret string, backupCodeHashes []string) (bool, error) {
	enabled := false
	err := r.modify(ctx, id, func(data map[string][]byte) bool {
		enabled = false // reset for a retried read
		if string(data[keyTOTPEnabled]) == labelTrue {
			return false
		}
		data[keyTOTPEnabled] = []byte(labelTrue)
		data[keyTOTPSecret] = []byte(secret)
		data[keyBackupCodeHashes] = []byte(strings.Join(backupCodeHashes, "\n"))
		data[keyTOTPAttempts] = []byte("0")
		enabled = true
		return true
	})
	return enabled, err
}

// ClearTOTP disables TOTP, drops the secret and the backup codes and resets the attempt counter; the last
// used time step stays.
func (r *UserRepository) ClearTOTP(ctx context.Context, id uuid.UUID) error {
	return r.modify(ctx, id, func(data map[string][]byte) bool {
		delete(data, keyTOTPEnabled)
		delete(data, keyTOTPSecret)
		delete(data, keyBackupCodeHashes)
		data[keyTOTPAttempts] = []byte("0")
		return true
	})
}

// modify runs change on the data of the user's Secret and writes it back when change reports a change,
// guarded by the read resourceVersion and retried on a conflict (DAT-008).
func (r *UserRepository) modify(ctx context.Context, id uuid.UUID, change func(data map[string][]byte) bool) error {
	r.writes.Lock()
	defer r.writes.Unlock()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret, err := r.secretOf(ctx, id)
		if err != nil {
			return err
		}
		if secret.Data == nil {
			secret.Data = map[string][]byte{}
		}
		if !change(secret.Data) {
			return nil
		}
		_, err = r.clientSet.CoreV1().Secrets(r.namespace).Update(ctx, secret, metav1.UpdateOptions{})
		return err
	})
	if errors.Is(err, password.ErrUserNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("updating user secret of %s: %w", id, mapError(err))
	}
	return nil
}

func (r *UserRepository) secretOf(ctx context.Context, id uuid.UUID) (*corev1.Secret, error) {
	secrets, err := r.clientSet.CoreV1().Secrets(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: userSelector})
	if err != nil {
		return nil, err
	}
	for index := range secrets.Items {
		if string(secrets.Items[index].Data[keyUserID]) == id.String() {
			return &secrets.Items[index], nil
		}
	}
	return nil, password.ErrUserNotFound
}

func (r *UserRepository) find(ctx context.Context, match func(user *password.User) bool) (*password.User, error) {
	users, err := r.list(ctx)
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		if match(user) {
			return user, nil
		}
	}
	return nil, password.ErrUserNotFound
}

// list reads every user; Secrets without a valid USER_ID are left out and recorded on the wide event.
func (r *UserRepository) list(ctx context.Context) ([]*password.User, error) {
	secrets, err := r.clientSet.CoreV1().Secrets(r.namespace).List(ctx, metav1.ListOptions{LabelSelector: userSelector})
	if err != nil {
		return nil, fmt.Errorf("listing user secrets: %w", mapError(err))
	}
	users := make([]*password.User, 0, len(secrets.Items))
	skipped, firstError := 0, error(nil)
	for index := range secrets.Items {
		user, err := toUser(&secrets.Items[index])
		if err != nil {
			skipped++
			if firstError == nil {
				firstError = err
			}
			continue
		}
		users = append(users, user)
	}
	recordSkipped(ctx, "users", skipped, firstError)
	return users, nil
}

func toUser(secret *corev1.Secret) (*password.User, error) {
	id, err := uuid.Parse(string(secret.Data[keyUserID]))
	if err != nil {
		return nil, fmt.Errorf("user secret %s/%s: %w: USER_ID: %w", secret.Namespace, secret.Name, model.ErrInvalid, err)
	}
	return &password.User{
		ID:               id,
		Username:         optional(secret.Data[keyUsername]),
		Email:            optional(secret.Data[keyEmail]),
		PasswordHash:     string(secret.Data[keyPasswordHash]),
		TOTPEnabled:      string(secret.Data[keyTOTPEnabled]) == labelTrue,
		TOTPSecret:       optional(secret.Data[keyTOTPSecret]),
		BackupCodeHashes: splitLines(secret.Data[keyBackupCodeHashes]),
	}, nil
}

// sameIdentifier compares two optional usernames or emails ignoring case; absent never matches.
func sameIdentifier(left, right *string) bool {
	return left != nil && right != nil && *left != "" && strings.EqualFold(*left, *right)
}

func optional(value []byte) *string {
	if len(value) == 0 {
		return nil
	}
	text := string(value)
	return &text
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func splitLines(value []byte) []string {
	if len(value) == 0 {
		return nil
	}
	return strings.Split(string(value), "\n")
}
