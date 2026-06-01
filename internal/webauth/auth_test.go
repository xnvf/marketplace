package webauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewManagerDefaults(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	if m == nil {
		t.Fatal("manager is nil")
	}
	if m.cfg.Username != "admin" {
		t.Errorf("username: %s", m.cfg.Username)
	}
}

func TestLoginPage(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	req := httptest.NewRequest("GET", "/login", nil)
	w := httptest.NewRecorder()
	m.HandleLoginPage(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login page status: %d", w.Code)
	}
	body := w.Body.String()
	if body == "" {
		t.Error("login page body is empty")
	}
}

func TestLoginAPI(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	// Test successful login
	t.Run("success", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
			"username": "admin", "password": "secret",
		}))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.HandleLoginAPI(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("login status: %d, body: %s", w.Code, w.Body.String())
		}
		cookies := w.Result().Cookies()
		if len(cookies) == 0 {
			t.Fatal("no session cookie set")
		}
	})

	// Test failed login
	t.Run("bad_password", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
			"username": "admin", "password": "wrong",
		}))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		m.HandleLoginAPI(w, req)
		if w.Code == http.StatusOK {
			t.Error("bad password should not return 200")
		}
	})
}

func TestSessionAPI(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	// Login first
	req := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
		"username": "admin", "password": "secret",
	}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m.HandleLoginAPI(w, req)
	cookie := w.Result().Cookies()[0].Value

	// Check session
	req2 := httptest.NewRequest("GET", "/api/auth/session", nil)
	req2.AddCookie(&http.Cookie{Name: "test_session", Value: cookie})
	w2 := httptest.NewRecorder()
	m.HandleSessionAPI(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("session status: %d", w2.Code)
	}
}

func TestHandleSessionUser(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	// Without session
	req := httptest.NewRequest("GET", "/", nil)
	user, ok := m.HandleSessionUser(req)
	if ok {
		t.Errorf("expected no session, got user=%q", user)
	}
}

func TestAPIMiddleware(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	handler := m.API(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})

	// Log in first
	reqLogin := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
		"username": "admin", "password": "secret",
	}))
	reqLogin.Header.Set("Content-Type", "application/json")
	wLogin := httptest.NewRecorder()
	m.HandleLoginAPI(wLogin, reqLogin)
	cookie := wLogin.Result().Cookies()[0].Value

	// Call protected endpoint
	req := httptest.NewRequest("GET", "/api/admin/summary", nil)
	req.AddCookie(&http.Cookie{Name: "test_session", Value: cookie})
	w := httptest.NewRecorder()
	handler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("protected API status: %d", w.Code)
	}

	// Unauthorized
	req2 := httptest.NewRequest("GET", "/api/admin/summary", nil)
	w2 := httptest.NewRecorder()
	handler(w2, req2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized should return 401, got %d", w2.Code)
	}
}

func TestPageMiddleware(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	handler := m.Page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("page"))
	}))

	// Unauthorized access should redirect
	req := httptest.NewRequest("GET", "/admin/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("redirect expected, got %d", w.Code)
	}

	reqLogin := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
		"username": "admin", "password": "secret",
	}))
	reqLogin.Header.Set("Content-Type", "application/json")
	wLogin := httptest.NewRecorder()
	m.HandleLoginAPI(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login status = %d", wLogin.Code)
	}
	cookies := wLogin.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no session cookie set")
	}
	req = httptest.NewRequest("GET", "/admin/", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("authorized page status = %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestLogout(t *testing.T) {
	m := New(Config{
		ServiceName:    "Test",
		Username:       "admin",
		Password:       "secret",
		CookieName:     "test_session",
		DefaultNextURL: "/admin/",
	})
	// Login
	req := httptest.NewRequest("POST", "/api/auth/login", jsonBody(map[string]string{
		"username": "admin", "password": "secret",
	}))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	m.HandleLoginAPI(w, req)
	cookie := w.Result().Cookies()[0].Value

	// Logout
	req2 := httptest.NewRequest("POST", "/api/auth/logout", nil)
	req2.AddCookie(&http.Cookie{Name: "test_session", Value: cookie})
	w2 := httptest.NewRecorder()
	m.HandleLogoutAPI(w2, req2)

	// Session should be cleared — API still returns 200 but authenticated=false
	req3 := httptest.NewRequest("GET", "/api/auth/session", nil)
	req3.AddCookie(&http.Cookie{Name: "test_session", Value: cookie})
	w3 := httptest.NewRecorder()
	m.HandleSessionAPI(w3, req3)
	var resp map[string]any
	json.NewDecoder(w3.Body).Decode(&resp)
	if resp["authenticated"] != false {
		t.Errorf("session should be invalid after logout, got authenticated=%v", resp["authenticated"])
	}
}

func jsonBody(v any) *jsonBodyReader {
	data, _ := json.Marshal(v)
	return &jsonBodyReader{data: data}
}

type jsonBodyReader struct{ data []byte }

func (r *jsonBodyReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	if n < len(r.data) {
		return n, nil
	}
	return n, nil
}

func (r *jsonBodyReader) Close() error { return nil }

func (r *jsonBodyReader) Len() int64 { return int64(len(r.data)) }
