package repository

import (
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/google/uuid"
	"github.com/govengers/auth/password"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func newTestUsers(t *testing.T, clientset *fake.Clientset) *UserRepository {
	t.Helper()
	users, err := NewUserRepository(&UserRepositoryOptions{ClientSet: clientset, Namespace: "cryo"})
	if err != nil {
		t.Fatalf("NewUserRepository: %v", err)
	}
	return users
}

// TestUserRepositoryConformance ports the contract cases of govengers/auth's password/passwordtest suite,
// which v1.4.0 does not ship yet; replace it with passwordtest.Run once a release carries the package.
func TestUserRepositoryConformance(t *testing.T) {
	testCases := []struct {
		name string
		run  func(t *testing.T, storage password.Storage)
	}{
		{name: "create user refuses used IDs, usernames and emails ignoring case", run: testCreateUser},
		{name: "lookups ignore case and find nothing for identifiers no user has", run: testLookups},
		{name: "storage shares nothing with callers", run: testSharesNothingWithCallers},
		{name: "update password hash is a compare and swap", run: testUpdatePasswordHash},
		{name: "totp attempts count down and reset", run: testTOTPAttempts},
		{name: "totp step is consumed once and only forward", run: testConsumeTOTPStep},
		{name: "set totp only while disabled, clear totp", run: testSetAndClearTOTP},
		{name: "backup code is consumed once", run: testConsumeBackupCode},
		{name: "concurrent backup code consumption succeeds once", run: testConsumeBackupCodeOnceUnderRace},
		{name: "concurrent totp attempts never pass the maximum", run: testTOTPAttemptsUnderRace},
		{name: "unknown user", run: testUnknownUser},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.run(t, newTestUsers(t, fake.NewClientset()))
		})
	}
}

func newPasswordUser(username, email string) *password.User {
	user := &password.User{ID: uuid.New(), PasswordHash: "hash"}
	if username != "" {
		user.Username = &username
	}
	if email != "" {
		user.Email = &email
	}
	return user
}

func testCreateUser(t *testing.T, storage password.Storage) {
	existing := createPasswordUser(t, storage, "ada", "ada@example.com")
	testCases := []struct {
		name      string
		user      *password.User
		wantError error
	}{
		{name: "another user", user: newPasswordUser("grace", "grace@example.com")},
		{name: "username only", user: newPasswordUser("linus", "")},
		{name: "email only", user: newPasswordUser("", "margaret@example.com")},
		{name: "same ID", user: &password.User{ID: existing.ID, Username: new("other-id"), PasswordHash: "hash"}, wantError: password.ErrUserExists},
		{name: "same username in another case", user: newPasswordUser("ADA", "other@example.com"), wantError: password.ErrUserExists},
		{name: "same email in another case", user: newPasswordUser("other", "Ada@Example.com"), wantError: password.ErrUserExists},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if err := storage.CreateUser(t.Context(), testCase.user); !errors.Is(err, testCase.wantError) {
				t.Fatalf("CreateUser error = %v, want %v", err, testCase.wantError)
			}
		})
	}
	if err := storage.CreateUser(t.Context(), nil); err == nil {
		t.Fatal("CreateUser(nil) succeeded")
	}
}

func testLookups(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "ada@example.com")

	byUsername, err := storage.GetUserByUsername(t.Context(), "Ada")
	requireUser(t, user, byUsername, err)
	byEmail, err := storage.GetUserByEmail(t.Context(), "ADA@example.com")
	requireUser(t, user, byEmail, err)
	byID, err := storage.GetUserByID(t.Context(), user.ID)
	requireUser(t, user, byID, err)

	if _, err := storage.GetUserByUsername(t.Context(), "grace"); !errors.Is(err, password.ErrUserNotFound) {
		t.Fatalf("unknown username: %v", err)
	}
	if _, err := storage.GetUserByEmail(t.Context(), "ada"); !errors.Is(err, password.ErrUserNotFound) {
		t.Fatalf("a username as email: %v", err)
	}
	if _, err := storage.GetUserByID(t.Context(), uuid.New()); !errors.Is(err, password.ErrUserNotFound) {
		t.Fatalf("unknown ID: %v", err)
	}
}

func testSharesNothingWithCallers(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "ada@example.com")
	setTOTP(t, storage, user.ID, "secret", []string{"first", "second"})

	*user.Username = "changed"
	read := readUser(t, storage, user.ID)
	*read.Email = "changed@example.com"
	*read.TOTPSecret = "changed"
	read.BackupCodeHashes[0] = "changed"

	again := readUser(t, storage, user.ID)
	if *again.Username != "ada" || *again.Email != "ada@example.com" || *again.TOTPSecret != "secret" ||
		!reflect.DeepEqual(again.BackupCodeHashes, []string{"first", "second"}) {
		t.Fatalf("stored user changed through a caller's copy: %+v", again)
	}
}

func testUpdatePasswordHash(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")

	if err := storage.UpdatePasswordHash(t.Context(), user.ID, "stale", "ignored"); err != nil {
		t.Fatalf("stale UpdatePasswordHash: %v", err)
	}
	if hash := readUser(t, storage, user.ID).PasswordHash; hash != "hash" {
		t.Fatalf("a stale current hash replaced the hash: %q", hash)
	}
	if err := storage.UpdatePasswordHash(t.Context(), user.ID, "hash", "new"); err != nil {
		t.Fatalf("UpdatePasswordHash: %v", err)
	}
	if hash := readUser(t, storage, user.ID).PasswordHash; hash != "new" {
		t.Fatalf("hash = %q, want new", hash)
	}
}

func testTOTPAttempts(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")
	spendAll := func() {
		t.Helper()
		for _, want := range []int{2, 1, 0} {
			remaining, err := storage.ConsumeTOTPAttempt(t.Context(), user.ID, 3)
			if err != nil || remaining != want {
				t.Fatalf("ConsumeTOTPAttempt = %d, %v, want %d", remaining, err, want)
			}
		}
		if _, err := storage.ConsumeTOTPAttempt(t.Context(), user.ID, 3); !errors.Is(err, password.ErrTOTPAttemptsExhausted) {
			t.Fatalf("attempt past the maximum: %v", err)
		}
	}

	spendAll()
	if err := storage.ResetTOTPAttempts(t.Context(), user.ID); err != nil {
		t.Fatalf("ResetTOTPAttempts: %v", err)
	}
	spendAll()
	setTOTP(t, storage, user.ID, "secret", nil)
	spendAll()
	if err := storage.ClearTOTP(t.Context(), user.ID); err != nil {
		t.Fatalf("ClearTOTP: %v", err)
	}
	spendAll()
}

func testConsumeTOTPStep(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")
	step := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	consume := func(step time.Time) bool {
		t.Helper()
		consumed, err := storage.ConsumeTOTPStep(t.Context(), user.ID, step)
		if err != nil {
			t.Fatalf("ConsumeTOTPStep: %v", err)
		}
		return consumed
	}

	if !consume(step) || consume(step) || consume(step.Add(-30*time.Second)) {
		t.Fatal("a step was not consumed exactly once, or an earlier step after it")
	}
	setTOTP(t, storage, user.ID, "secret", nil)
	if err := storage.ClearTOTP(t.Context(), user.ID); err != nil {
		t.Fatalf("ClearTOTP: %v", err)
	}
	if consume(step) {
		t.Fatal("SetTOTP and ClearTOTP must keep the step")
	}
	if !consume(step.Add(30 * time.Second)) {
		t.Fatal("the next step was refused")
	}
}

func testSetAndClearTOTP(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")
	hashes := []string{"first"}

	setTOTP(t, storage, user.ID, "secret", hashes)
	hashes[0] = "changed"
	enabled := readUser(t, storage, user.ID)
	if !enabled.TOTPEnabled || *enabled.TOTPSecret != "secret" || !reflect.DeepEqual(enabled.BackupCodeHashes, []string{"first"}) {
		t.Fatalf("enabled user = %+v", enabled)
	}

	replaced, err := storage.SetTOTP(t.Context(), user.ID, "other", []string{"other"})
	if err != nil || replaced {
		t.Fatalf("SetTOTP on an enabled second factor = %v, %v, want false", replaced, err)
	}
	if again := readUser(t, storage, user.ID); !reflect.DeepEqual(enabled, again) {
		t.Fatalf("an enabled second factor was replaced: %+v", again)
	}

	if err := storage.ClearTOTP(t.Context(), user.ID); err != nil {
		t.Fatalf("ClearTOTP: %v", err)
	}
	cleared := readUser(t, storage, user.ID)
	if cleared.TOTPEnabled || cleared.TOTPSecret != nil || len(cleared.BackupCodeHashes) != 0 {
		t.Fatalf("cleared user = %+v", cleared)
	}
}

func testConsumeBackupCode(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")
	setTOTP(t, storage, user.ID, "secret", []string{"first", "second"})
	consume := func(hash string) bool {
		t.Helper()
		consumed, err := storage.ConsumeBackupCode(t.Context(), user.ID, hash)
		if err != nil {
			t.Fatalf("ConsumeBackupCode: %v", err)
		}
		return consumed
	}

	if !consume("first") || consume("first") || consume("unknown") {
		t.Fatal("a backup code was not consumed exactly once")
	}
	if left := readUser(t, storage, user.ID).BackupCodeHashes; !reflect.DeepEqual(left, []string{"second"}) {
		t.Fatalf("backup codes left = %v", left)
	}
}

func testConsumeBackupCodeOnceUnderRace(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")
	setTOTP(t, storage, user.ID, "secret", []string{"only"})

	var consumedCount atomic.Int32
	results := make([]error, 20)
	var waitGroup sync.WaitGroup
	for index := range results {
		waitGroup.Go(func() {
			consumed, err := storage.ConsumeBackupCode(t.Context(), user.ID, "only")
			results[index] = err
			if consumed {
				consumedCount.Add(1)
			}
		})
	}
	waitGroup.Wait()
	if err := errors.Join(results...); err != nil {
		t.Fatalf("ConsumeBackupCode: %v", err)
	}
	if consumedCount.Load() != 1 {
		t.Fatalf("backup code consumed %d times", consumedCount.Load())
	}
}

func testTOTPAttemptsUnderRace(t *testing.T, storage password.Storage) {
	user := createPasswordUser(t, storage, "ada", "")

	var reserved atomic.Int32
	results := make([]error, 20)
	var waitGroup sync.WaitGroup
	for index := range results {
		waitGroup.Go(func() {
			_, err := storage.ConsumeTOTPAttempt(t.Context(), user.ID, 5)
			results[index] = err
			if err == nil {
				reserved.Add(1)
			}
		})
	}
	waitGroup.Wait()
	for _, err := range results {
		if err != nil && !errors.Is(err, password.ErrTOTPAttemptsExhausted) {
			t.Fatalf("ConsumeTOTPAttempt: %v", err)
		}
	}
	if reserved.Load() != 5 {
		t.Fatalf("%d attempts reserved, want 5", reserved.Load())
	}
}

func testUnknownUser(t *testing.T, storage password.Storage) {
	unknown := uuid.New()
	operations := map[string]func() error{
		"UpdatePasswordHash": func() error { return storage.UpdatePasswordHash(t.Context(), unknown, "a", "b") },
		"ConsumeTOTPAttempt": func() error {
			_, err := storage.ConsumeTOTPAttempt(t.Context(), unknown, 5)
			return err
		},
		"ResetTOTPAttempts": func() error { return storage.ResetTOTPAttempts(t.Context(), unknown) },
		"ConsumeTOTPStep": func() error {
			_, err := storage.ConsumeTOTPStep(t.Context(), unknown, time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC))
			return err
		},
		"ConsumeBackupCode": func() error {
			_, err := storage.ConsumeBackupCode(t.Context(), unknown, "hash")
			return err
		},
		"SetTOTP": func() error {
			_, err := storage.SetTOTP(t.Context(), unknown, "secret", nil)
			return err
		},
		"ClearTOTP": func() error { return storage.ClearTOTP(t.Context(), unknown) },
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			if err := operation(); !errors.Is(err, password.ErrUserNotFound) {
				t.Fatalf("%s on an unknown user: %v", name, err)
			}
		})
	}
}

func createPasswordUser(t *testing.T, storage password.Storage, username, email string) *password.User {
	t.Helper()
	user := newPasswordUser(username, email)
	if err := storage.CreateUser(t.Context(), user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

func readUser(t *testing.T, storage password.Storage, id uuid.UUID) *password.User {
	t.Helper()
	user, err := storage.GetUserByID(t.Context(), id)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	return user
}

func requireUser(t *testing.T, want, got *password.User, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("user = %+v, want %+v", got, want)
	}
}

func setTOTP(t *testing.T, storage password.Storage, id uuid.UUID, secret string, hashes []string) {
	t.Helper()
	enabled, err := storage.SetTOTP(t.Context(), id, secret, hashes)
	if err != nil || !enabled {
		t.Fatalf("SetTOTP = %v, %v, want true", enabled, err)
	}
}

// legacyAdminSecret is the Secret the go-basicauth based bootstrap wrote.
func legacyAdminSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cryo-admin-credentials",
			Namespace: "cryo",
			Labels:    map[string]string{cryokubernetes.LabelAuthUser: "true"},
		},
		Data: map[string][]byte{
			"USER_ID":       []byte("7d1f6c2e-3b4a-4c5d-8e9f-0a1b2c3d4e5f"),
			"USERNAME":      []byte("admin"),
			"EMAIL":         []byte(""),
			"PASSWORD_HASH": []byte("$argon2id$v=19$m=65536,t=3,p=2$hJ7S3VfPsthNLDvQ9gZ0HQ$Ujvai8GBDz0zAa2w3nnCt3sCTnc/xK528oXEvFuysWY"),
			"PASSWORD":      []byte("correct horse battery"),
			"CREATED_AT":    []byte("2026-01-01T00:00:00Z"),
			"UPDATED_AT":    []byte("2026-01-01T00:00:00Z"),
		},
	}
}

func TestUserRepositoryReadsTheLegacyAdminSecret(t *testing.T) {
	users := newTestUsers(t, fake.NewClientset(legacyAdminSecret()))

	user, err := users.GetUserByUsername(t.Context(), "ADMIN")
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	if user.ID.String() != "7d1f6c2e-3b4a-4c5d-8e9f-0a1b2c3d4e5f" || *user.Username != "admin" || user.Email != nil || user.TOTPEnabled {
		t.Fatalf("legacy admin read as %+v", user)
	}
	if _, err := users.GetUserByEmail(t.Context(), ""); !errors.Is(err, password.ErrUserNotFound) {
		t.Fatalf("an empty email matched: %v", err)
	}
}

func TestUserRepositorySkipsUnreadableSecrets(t *testing.T) {
	broken := legacyAdminSecret()
	broken.Name = "broken"
	broken.Data = map[string][]byte{"USER_ID": []byte("not-a-uuid"), "USERNAME": []byte("admin")}
	users := newTestUsers(t, fake.NewClientset(broken))

	if _, err := users.GetUserByUsername(t.Context(), "admin"); !errors.Is(err, password.ErrUserNotFound) {
		t.Fatalf("a Secret without a valid USER_ID was read as a user: %v", err)
	}
	if hasUsers, err := users.HasUsers(t.Context()); err != nil || !hasUsers {
		t.Fatalf("HasUsers = %v, %v; the broken Secret still blocks a second admin", hasUsers, err)
	}
}

func TestUserRepositoryCreateAdminKeepsThePlainPassword(t *testing.T) {
	clientset := fake.NewClientset()
	users := newTestUsers(t, clientset)
	if hasUsers, err := users.HasUsers(t.Context()); err != nil || hasUsers {
		t.Fatalf("HasUsers on an empty namespace = %v, %v", hasUsers, err)
	}

	if err := users.CreateAdmin(t.Context(), "cryo-admin-credentials", newPasswordUser("admin", ""), "plain"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}
	secret, err := clientset.CoreV1().Secrets("cryo").Get(t.Context(), "cryo-admin-credentials", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("admin Secret: %v", err)
	}
	if string(secret.Data["PASSWORD"]) != "plain" || secret.Labels[cryokubernetes.LabelAuthUser] != "true" {
		t.Fatalf("admin Secret = %+v", secret)
	}
	if err := users.CreateAdmin(t.Context(), "cryo-admin-credentials", newPasswordUser("other", ""), "plain"); !errors.Is(err, password.ErrUserExists) {
		t.Fatalf("second Secret of the same name: %v", err)
	}
}

func TestUserRepositoryRetriesAConflictingWrite(t *testing.T) {
	clientset := fake.NewClientset(legacyAdminSecret())
	conflicts := 0
	clientset.PrependReactor("update", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		if conflicts > 0 {
			return false, nil, nil
		}
		conflicts++
		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, "cryo-admin-credentials", errors.New("changed meanwhile"))
	})
	users := newTestUsers(t, clientset)
	id := uuid.MustParse("7d1f6c2e-3b4a-4c5d-8e9f-0a1b2c3d4e5f")
	current := string(legacyAdminSecret().Data["PASSWORD_HASH"])

	if err := users.UpdatePasswordHash(t.Context(), id, current, "rehashed"); err != nil {
		t.Fatalf("UpdatePasswordHash: %v", err)
	}
	if hash := readUser(t, users, id).PasswordHash; conflicts != 1 || hash != "rehashed" {
		t.Fatalf("after %d conflicts the hash is %q, want rehashed", conflicts, hash)
	}
}
