package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func jsonDecode(r *http.Request, out any) error {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// schemaSQL — путь к общей схеме Node.
const schemaSQL = "../backend/src/data/schema.sqlite.sql"

// newTestDB — SQLite во временном каталоге со схемой из репозитория Node.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.sqlite")
	script, err := os.ReadFile(schemaSQL)
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatalf("exec schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// fakeTooken — HTTP-заглушка Tooken: /chat/completions и /responses.
type fakeTooken struct {
	server    *httptest.Server
	chatCalls int
	lastBody  map[string]any
	responses func(body map[string]any) any
}

func newFakeTooken(t *testing.T, respond func(body map[string]any) any) *fakeTooken {
	t.Helper()
	f := &fakeTooken{responses: respond}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = jsonDecode(r, &body)
		f.lastBody = body
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/chat/completions" {
			f.chatCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": "ЖИВОЙ-ОТВЕТ-ЧАТА"}}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(f.responses(body))
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeTooken) client() *TookenClient {
	return &TookenClient{
		BaseURL:     f.server.URL,
		APIKey:      "test-key",
		Model:       "qwen3.8-flash",
		SearchModel: "gpt-5.6-luna",
		HTTP:        f.server.Client(),
	}
}

// newTestApp — приложение с тестовой базой и заглушкой Tooken.
func newTestApp(t *testing.T, f *fakeTooken) *app {
	t.Helper()
	a := newApp(Config{JWTSecret: "test-secret"}, newTestDB(t))
	a.tooken = f.client()
	return a
}

// seedUser — пользователь с паролем 123456 (как в демо) и диагностикой.
func seedUser(t *testing.T, a *app, email, role, scoresJSON string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("123456"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	id := newUUID()
	_, err = a.db.Exec(
		`INSERT INTO users (id, full_name, email, password_hash, role, subject, school, region, years_experience, current_stage, approved_by_admin, scores, avatar_color, email_verified, coins, xp)
		 VALUES (?,?,?,?,?,'Математика','Школа 1','Москва',2,1,1,?,'purple',1,0,0)`,
		id, "Тестов Тест", email, string(hash), role, scoresJSON)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return id
}

// authedRequest — запрос с Bearer-токеном пользователя.
func authedRequest(method, url, token, body string) *http.Request {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, url, nil)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}
