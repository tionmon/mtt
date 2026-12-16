package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
)

const sessionCookieName = "mtt_session"

type authState struct {
	Username     string `json:"username"`
	PasswordSalt string `json:"password_salt"`
	PasswordHash string `json:"password_hash"`
	APIKey       string `json:"api_key"`
}

type AuthManager struct {
	store        *db.Store
	hmacSecret   string
	authDisabled bool
	mu           sync.RWMutex
	state        *authState
}

func NewAuthManager(store *db.Store, boot *config.Bootstrap, hmacSecret string) (*AuthManager, error) {
	am := &AuthManager{
		store:        store,
		hmacSecret:   hmacSecret,
		authDisabled: boot.AuthDisabled,
	}
	if err := am.loadOrSeed(boot); err != nil {
		return nil, err
	}
	return am, nil
}

func (a *AuthManager) loadOrSeed(boot *config.Bootstrap) error {
	raw, ok, err := a.store.GetSetting("auth_state")
	if err != nil {
		return err
	}
	if ok && strings.TrimSpace(raw) != "" {
		var st authState
		if json.Unmarshal([]byte(raw), &st) == nil && st.Username != "" {
			if st.APIKey == "" {
				st.APIKey = generateAPIKey()
				_ = a.persist(&st)
			}
			a.state = &st
			return nil
		}
	}

	// Seed from bootstrap env vars if provided (MTT_USERNAME / MTT_PASSWORD)
	if boot.InitialUser != "" && boot.InitialPass != "" {
		apiKey := strings.TrimSpace(boot.APIKey)
		if apiKey == "" {
			apiKey = generateAPIKey()
		}
		salt := randomHex(16)
		st := &authState{
			Username:     boot.InitialUser,
			PasswordSalt: salt,
			PasswordHash: hashPassword(boot.InitialPass, salt),
			APIKey:       apiKey,
		}
		if err := a.persist(st); err != nil {
			return err
		}
		a.state = st
		return nil
	}

	// Even before initial setup, preserve an explicit MTT_API_KEY if supplied
	if strings.TrimSpace(boot.APIKey) != "" {
		a.state = &authState{APIKey: strings.TrimSpace(boot.APIKey)}
	}
	return nil
}

func (a *AuthManager) persist(st *authState) error {
	b, _ := json.Marshal(st)
	return a.store.SetSetting("auth_state", string(b))
}

func (a *AuthManager) NeedsSetup() bool {
	if a.authDisabled {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state == nil || a.state.Username == "" || a.state.PasswordHash == ""
}

func (a *AuthManager) APIKey() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.state == nil {
		return ""
	}
	return a.state.APIKey
}

func (a *AuthManager) Setup(username, password string) (string, error) {
	username = strings.TrimSpace(username)
	if len(username) < 2 || len(password) < 6 {
		return "", errors.New("用户名至少 2 位，密码至少 6 位")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state != nil && a.state.Username != "" && a.state.PasswordHash != "" {
		return "", errors.New("管理员账号已初始化")
	}
	apiKey := ""
	if a.state != nil && a.state.APIKey != "" {
		apiKey = a.state.APIKey
	} else {
		apiKey = generateAPIKey()
	}
	salt := randomHex(16)
	st := &authState{
		Username:     username,
		PasswordSalt: salt,
		PasswordHash: hashPassword(password, salt),
		APIKey:       apiKey,
	}
	if err := a.persist(st); err != nil {
		return "", err
	}
	a.state = st
	return apiKey, nil
}

func (a *AuthManager) VerifyPassword(username, password string) bool {
	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()
	if st == nil || st.Username == "" || st.PasswordHash == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(username), []byte(st.Username)) != 1 {
		return false
	}
	got := hashPassword(password, st.PasswordSalt)
	return subtle.ConstantTimeCompare([]byte(got), []byte(st.PasswordHash)) == 1
}

func (a *AuthManager) RotateAPIKey() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == nil {
		a.state = &authState{}
	}
	a.state.APIKey = generateAPIKey()
	if err := a.persist(a.state); err != nil {
		return "", err
	}
	return a.state.APIKey, nil
}

func (a *AuthManager) IssueSessionCookie(w http.ResponseWriter, r *http.Request, username string) {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%d", username, exp)
	sig := a.sign(payload)
	token := base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + sig))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   7 * 24 * 3600,
	})
}

func (a *AuthManager) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
}

func (a *AuthManager) IsAuthenticated(r *http.Request) (bool, string) {
	if a.authDisabled {
		return true, "anonymous"
	}

	// 1. Check API Key (header X-API-Key, Authorization: Bearer, or ?api_key= for webhooks)
	a.mu.RLock()
	st := a.state
	a.mu.RUnlock()

	if st != nil && st.APIKey != "" {
		candidates := []string{
			strings.TrimSpace(r.Header.Get("X-API-Key")),
			strings.TrimSpace(r.URL.Query().Get("api_key")),
		}
		if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			candidates = append(candidates, strings.TrimSpace(authz[7:]))
		}
		for _, c := range candidates {
			if c != "" && subtle.ConstantTimeCompare([]byte(c), []byte(st.APIKey)) == 1 {
				return true, "api_key"
			}
		}
	}

	// 2. Check HttpOnly session cookie
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false, ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return false, ""
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return false, ""
	}
	user, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false, ""
	}
	expected := a.sign(user + "|" + expStr)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return false, ""
	}
	return true, user
}

func (a *AuthManager) sign(payload string) string {
	mac := hmac.New(sha256.New, []byte(a.hmacSecret))
	mac.Write([]byte("session|" + payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// hashPassword computes iterated HMAC-SHA256 key stretching (100,000 rounds, zero external deps).
func hashPassword(password, salt string) string {
	h := sha256.Sum256([]byte(salt + ":" + password))
	for i := 0; i < 100000; i++ {
		mac := hmac.New(sha256.New, []byte(salt))
		mac.Write(h[:])
		copy(h[:], mac.Sum(nil))
	}
	return hex.EncodeToString(h[:])
}

func generateAPIKey() string {
	return "mtt_" + randomHex(20)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
