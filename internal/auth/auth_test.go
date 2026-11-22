package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLoginAndSessionLifecycle(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	manager := New("admin", "correct horse battery staple", time.Hour)
	manager.now = func() time.Time { return now }

	token, session, err := manager.Login("192.0.2.50", "admin", "correct horse battery staple")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if token == "" || session.Username != "admin" {
		t.Fatalf("token = %q, session = %#v", token, session)
	}

	request := httptest.NewRequest("GET", "/", nil)
	request.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	got, ok := manager.Authenticate(request)
	if !ok || got.Username != "admin" {
		t.Fatalf("Authenticate() = %#v, %v", got, ok)
	}

	now = now.Add(59 * time.Minute)
	if _, ok := manager.Authenticate(request); !ok {
		t.Fatal("session should be valid before expiry")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := manager.Authenticate(request); !ok {
		t.Fatal("session should slide after activity")
	}
	now = now.Add(61 * time.Minute)
	if _, ok := manager.Authenticate(request); ok {
		t.Fatal("session should expire after inactivity")
	}

	token, _, err = manager.Login("192.0.2.50", "admin", "correct horse battery staple")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	request = httptest.NewRequest("GET", "/", nil)
	request.AddCookie(&http.Cookie{Name: CookieName, Value: token})
	manager.Logout(token)
	if _, ok := manager.Authenticate(request); ok {
		t.Fatal("logged out session is still valid")
	}
}

func TestLoginRateLimitResetsAfterBlock(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	manager := New("admin", "secret", time.Hour)
	manager.now = func() time.Time { return now }

	for i := 0; i < 5; i++ {
		if _, _, err := manager.Login("192.0.2.50", "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d error = %v", i+1, err)
		}
	}
	if _, _, err := manager.Login("192.0.2.50", "admin", "secret"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("blocked login error = %v", err)
	}

	now = now.Add(2*time.Minute + time.Second)
	if _, _, err := manager.Login("192.0.2.50", "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("first attempt after block error = %v", err)
	}
	if _, _, err := manager.Login("192.0.2.50", "admin", "secret"); err != nil {
		t.Fatalf("successful login after block error = %v", err)
	}
}

func TestLoginRateLimitIsPerRemote(t *testing.T) {
	manager := New("admin", "secret", time.Hour)
	for i := 0; i < 5; i++ {
		_, _, _ = manager.Login("192.0.2.50", "admin", "wrong")
	}
	if _, _, err := manager.Login("192.0.2.50", "admin", "secret"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("blocked remote error = %v", err)
	}
	if _, _, err := manager.Login("192.0.2.51", "admin", "secret"); err != nil {
		t.Fatalf("other remote error = %v", err)
	}
}

func TestDisabledLogin(t *testing.T) {
	manager := New("admin", "", time.Hour)
	if manager.Enabled() {
		t.Fatal("manager with an empty credential is enabled")
	}
	if _, _, err := manager.Login("127.0.0.1", "admin", ""); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Login() error = %v", err)
	}
}
