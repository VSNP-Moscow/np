package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return out
}

const scoresJSON = `{"subject":2,"pedagogy":3,"method":4,"digital":2.5,"communication":3,"personal":4}`

func TestLoginFlow(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	seedUser(t, a, "user@np.ru", "user", scoresJSON)
	h := a.routes()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"email":"user@np.ru","password":"wrong"}`)))
	if rec.Code != 401 {
		t.Fatalf("wrong password: code %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"email":"user@np.ru","password":"123456"}`)))
	if rec.Code != 200 {
		t.Fatalf("login: code %d body %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	token, _ := body["token"].(string)
	if token == "" {
		t.Fatal("no token")
	}
	user, _ := body["user"].(map[string]any)
	if user["fullName"] != "Тестов Тест" || user["region"] != "Москва" {
		t.Fatalf("user = %v", user)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/auth/me", token, ""))
	if rec.Code != 200 {
		t.Fatalf("me: code %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/auth/me", token+"x", ""))
	if rec.Code != 401 {
		t.Fatalf("bad token: code %d", rec.Code)
	}
}

func TestLoginUnverifiedEmail(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	id := seedUser(t, a, "new@np.ru", "user", scoresJSON)
	_, _ = a.db.Exec("UPDATE users SET email_verified = 0 WHERE id = ?", id)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"email":"new@np.ru","password":"123456"}`)))
	if rec.Code != 403 {
		t.Fatalf("code %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "EMAIL_NOT_VERIFIED") {
		t.Fatalf("body %s", rec.Body.String())
	}
}
