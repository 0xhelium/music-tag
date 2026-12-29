package store

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	pbkdf2Iterations = 210000
	pbkdf2KeyLen     = 32
	sessionTTL       = 30 * 24 * time.Hour
)

type User struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s",
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *Store) HasAnyUser() (bool, error) {
	var cnt int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&cnt)
	return cnt > 0, err
}

func (s *Store) CreateUser(username, password string) (User, error) {
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(username) > 64 {
		return User{}, errors.New("用户名长度需在 2~64 个字符之间")
	}
	if len(password) < 6 {
		return User{}, errors.New("密码长度至少为 6 位")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	u := User{
		ID:        uuid.NewString(),
		Username:  username,
		CreatedAt: time.Now().UTC(),
	}
	_, err = s.db.Exec(`INSERT INTO users(id, username, password_hash, created_at) VALUES(?, ?, ?, ?)`,
		u.ID, u.Username, hash, u.CreatedAt)
	if err != nil {
		return User{}, err
	}
	return u, nil
}

// EnsureEnvAdmin seeds an admin user if no users exist yet and env credentials are provided.
func (s *Store) EnsureEnvAdmin(username, password string) error {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return nil
	}
	has, err := s.HasAnyUser()
	if err != nil || has {
		return err
	}
	_, err = s.CreateUser(username, password)
	return err
}

func (s *Store) AuthenticateUser(username, password string) (*User, error) {
	var u User
	var hash string
	err := s.db.QueryRow(`SELECT id, username, password_hash, created_at FROM users WHERE username = ?`, strings.TrimSpace(username)).
		Scan(&u.ID, &u.Username, &hash, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !VerifyPassword(password, hash) {
		return nil, nil
	}
	return &u, nil
}

func (s *Store) ChangePassword(userID, oldPassword, newPassword string) error {
	if len(newPassword) < 6 {
		return errors.New("新密码长度至少为 6 位")
	}
	var curHash string
	err := s.db.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&curHash)
	if err != nil {
		return errors.New("用户不存在")
	}
	if !VerifyPassword(oldPassword, curHash) {
		return errors.New("当前密码不正确")
	}
	newHash, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, newHash, userID); err != nil {
		return err
	}
	// Revoke all old sessions after password change
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateSession(userID string) (rawToken string, expiresAt time.Time, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(b)
	now := time.Now().UTC()
	expiresAt = now.Add(sessionTTL)

	// Opportunistically clean expired sessions
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now)

	_, err = s.db.Exec(`INSERT INTO sessions(token_hash, user_id, expires_at, created_at) VALUES(?, ?, ?, ?)`,
		hashToken(rawToken), userID, expiresAt, now)
	return rawToken, expiresAt, err
}

func (s *Store) ValidateSession(rawToken string) (*User, error) {
	if rawToken == "" {
		return nil, nil
	}
	var u User
	var expiresAt time.Time
	err := s.db.QueryRow(`
SELECT u.id, u.username, u.created_at, s.expires_at
FROM sessions s
INNER JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ?`, hashToken(rawToken)).Scan(&u.ID, &u.Username, &u.CreatedAt, &expiresAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if time.Now().UTC().After(expiresAt) {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(rawToken))
		return nil, nil
	}
	return &u, nil
}

func (s *Store) DeleteSession(rawToken string) error {
	if rawToken == "" {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(rawToken))
	return err
}
