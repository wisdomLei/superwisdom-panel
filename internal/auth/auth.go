package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"time"
)

const CookieName = "superwisdom_session"

var (
	ErrDisabled           = errors.New("login is not configured")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrRateLimited        = errors.New("too many failed login attempts")
)

type Session struct {
	Username string
	Expires  time.Time
}

type sessionRecord struct {
	Session
	createdAt time.Time
	lastSeen  time.Time
}

type loginAttempt struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

type Manager struct {
	mu            sync.Mutex
	username      string
	passwordHash  [32]byte
	passwordSet   bool
	ttl           time.Duration
	sessions      map[string]sessionRecord
	loginAttempts map[string]loginAttempt
	now           func() time.Time
}

func New(username, password string, ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	manager := &Manager{
		username:      username,
		ttl:           ttl,
		sessions:      make(map[string]sessionRecord),
		loginAttempts: make(map[string]loginAttempt),
		now:           time.Now,
	}
	if password != "" {
		manager.passwordHash = sha256.Sum256([]byte(password))
		manager.passwordSet = true
	}
	return manager
}

func (m *Manager) Enabled() bool {
	return m != nil && m.passwordSet
}

func (m *Manager) Username() string {
	if m == nil {
		return ""
	}
	return m.username
}

func (m *Manager) Login(remoteKey, username, password string) (string, Session, error) {
	if !m.Enabled() {
		return "", Session{}, ErrDisabled
	}
	now := m.now().UTC()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)

	attempt := m.loginAttempts[remoteKey]
	if now.Before(attempt.blockedUntil) {
		return "", Session{}, ErrRateLimited
	}
	if !attempt.blockedUntil.IsZero() {
		attempt = loginAttempt{}
	}
	if !attempt.windowStart.IsZero() && now.Sub(attempt.windowStart) > 10*time.Minute {
		attempt = loginAttempt{}
	}

	usernameHash := sha256.Sum256([]byte(username))
	passwordHash := sha256.Sum256([]byte(password))
	usernameOK := subtle.ConstantTimeCompare(usernameHash[:], hashString(m.username))
	passwordOK := subtle.ConstantTimeCompare(passwordHash[:], m.passwordHash[:])
	if usernameOK&passwordOK != 1 {
		attempt.failures++
		if attempt.windowStart.IsZero() {
			attempt.windowStart = now
		}
		if attempt.failures >= 5 {
			attempt.blockedUntil = now.Add(2 * time.Minute)
		}
		m.loginAttempts[remoteKey] = attempt
		return "", Session{}, ErrInvalidCredentials
	}

	delete(m.loginAttempts, remoteKey)
	token, err := randomToken()
	if err != nil {
		return "", Session{}, err
	}
	session := Session{Username: m.username, Expires: now.Add(m.ttl)}
	m.sessions[token] = sessionRecord{
		Session:   session,
		createdAt: now,
		lastSeen:  now,
	}
	m.capSessionsLocked()
	return token, session, nil
}

func (m *Manager) Authenticate(request *http.Request) (Session, bool) {
	if m == nil {
		return Session{}, false
	}
	cookie, err := request.Cookie(CookieName)
	if err != nil || cookie.Value == "" {
		return Session{}, false
	}
	return m.validateToken(cookie.Value)
}

func (m *Manager) validateToken(token string) (Session, bool) {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.sessions[token]
	if !ok {
		return Session{}, false
	}
	if now.After(record.Expires) {
		delete(m.sessions, token)
		return Session{}, false
	}
	if now.Sub(record.lastSeen) > time.Minute {
		record.lastSeen = now
		record.Expires = now.Add(m.ttl)
		m.sessions[token] = record
	}
	return record.Session, true
}

func (m *Manager) Logout(token string) {
	if m == nil || token == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func (m *Manager) TTL() time.Duration {
	if m == nil {
		return 0
	}
	return m.ttl
}

func (m *Manager) pruneLocked(now time.Time) {
	for token, record := range m.sessions {
		if now.After(record.Expires) {
			delete(m.sessions, token)
		}
	}
	for key, attempt := range m.loginAttempts {
		blockExpired := !attempt.blockedUntil.IsZero() && !now.Before(attempt.blockedUntil)
		windowExpired := !attempt.windowStart.IsZero() && now.Sub(attempt.windowStart) > 10*time.Minute
		if blockExpired || windowExpired {
			delete(m.loginAttempts, key)
		}
	}
}

func (m *Manager) capSessionsLocked() {
	if len(m.sessions) <= 256 {
		return
	}
	oldestToken := ""
	var oldest time.Time
	for token, record := range m.sessions {
		if oldestToken == "" || record.createdAt.Before(oldest) {
			oldestToken = token
			oldest = record.createdAt
		}
	}
	delete(m.sessions, oldestToken)
}

func hashString(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func randomToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}
