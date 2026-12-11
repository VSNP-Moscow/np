package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

type memoryChatStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (s *memoryChatStorage) Put(_ context.Context, key string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = append([]byte(nil), data...)
	return nil
}

func (s *memoryChatStorage) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

func (s *memoryChatStorage) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func chatUploadJSON(count int) string {
	parts := make([]string, count)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"name":"note%d.txt","data":"%s"}`, i, base64.StdEncoding.EncodeToString([]byte("СЕКРЕТНЫЙ ТЕКСТ")))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func TestChatAttachmentsStoredOutsideDB(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	store := &memoryChatStorage{objects: map[string][]byte{}}
	a.chatStorage = store
	uid := seedUser(t, a, "files@np.ru", "user", scoresJSON)
	other := seedUser(t, a, "other@np.ru", "user", scoresJSON)
	h := a.routes()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("POST", "/api/ai/chat", signToken(uid, "test-secret"), `{"text":"Сделай конспект","format":"md","attachments":`+chatUploadJSON(5)+`}`))
	if rec.Code != 200 {
		t.Fatalf("chat: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(fmt.Sprint(f.lastBody["messages"]), "СЕКРЕТНЫЙ ТЕКСТ") {
		t.Fatal("attachment text was not sent to the model")
	}
	body := decodeBody(t, rec)
	if files := body["message"].(map[string]any)["attachments"].([]any); len(files) != 5 {
		t.Fatalf("user files = %v", files)
	}
	reply := body["messages"].([]any)[0].(map[string]any)
	output := reply["attachments"].([]any)[0].(map[string]any)
	if output["name"] != "Ответ ИИ.md" || len(store.objects) != 6 {
		t.Fatalf("output = %v, stored = %d", output, len(store.objects))
	}
	var columns int
	_ = a.db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('ai_chat_files') WHERE name IN ('data','data_bytes')").Scan(&columns)
	if columns != 0 {
		t.Fatal("binary columns must not be stored in the database")
	}

	id := output["id"].(string)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/chat/files/"+id, signToken(uid, "test-secret"), ""))
	if rec.Code != 200 || rec.Body.String() != "ЖИВОЙ-ОТВЕТ-ЧАТА\n" || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/chat/files/"+id, signToken(other, "test-secret"), ""))
	if rec.Code != 404 {
		t.Fatalf("foreign download: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/chat", signToken(uid, "test-secret"), ""))
	history := decodeBody(t, rec)
	if history["attachmentsEnabled"] != true || strings.Contains(rec.Body.String(), "СЕКРЕТНЫЙ") {
		t.Fatalf("history = %s", rec.Body.String())
	}
	msgs := history["messages"].([]any)
	if len(msgs[len(msgs)-2].(map[string]any)["attachments"].([]any)) != 5 {
		t.Fatalf("history attachments = %v", msgs)
	}
}

func TestChatOnlyRoutes(t *testing.T) {
	a := newApp(Config{ChatOnly: true, JWTSecret: "test-secret"}, newTestDB(t))
	h := a.routes()
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/healthz", 200},
		{"GET", chatPagePath, 200},
		{"POST", chatPagePath, 403},
		{"GET", chatPagePath + "/files/test", 303},
		{"GET", "/api/health", 404},
		{"GET", "/api/ai/chat", 404},
		{"POST", "/api/auth/login", 404},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
	}
}

func TestChatPageMultipart(t *testing.T) {
	t.Setenv("NP_CHAT_PAGE_ORIGIN", "https://demo.example")
	a := newTestApp(t, newFakeTooken(t, nil))
	a.chatStorage = &memoryChatStorage{objects: map[string][]byte{}}
	uid := seedUser(t, a, "page@np.ru", "user", scoresJSON)
	cookie := &http.Cookie{Name: chatPageCookie, Value: signToken(uid, a.chatPageSecret())}
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	if err := writer.WriteField("format", "txt"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("files", "lesson.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("lesson notes")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	for _, tc := range []struct {
		origin string
		status int
	}{
		{"https://other.example", 403}, {"https://demo.example", 303},
	} {
		req := httptest.NewRequest("POST", chatPagePath, bytes.NewReader(form.Bytes()))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("page submit: %d %s", rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest("GET", chatPagePath, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "lesson.txt") {
		t.Fatalf("page history: %d %s", rec.Code, rec.Body.String())
	}
}

func TestChatAttachmentValidation(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	store := &memoryChatStorage{objects: map[string][]byte{}}
	a.chatStorage = store
	uid := seedUser(t, a, "limits@np.ru", "user", scoresJSON)
	h := a.routes()
	for name, body := range map[string]string{
		"six files": `{"attachments":` + chatUploadJSON(6) + `}`,
		"exe":       `{"attachments":[{"name":"run.exe","data":"TVo="}]}`,
		"binary":    `{"attachments":[{"name":"a.txt","data":"AAEC"}]}`,
		"oversized": `{"attachments":[{"name":"a.txt","data":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), chatFileLimit+1)) + `"}]}`,
		"format":    `{"text":"x","format":"pdf"}`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authedRequest("POST", "/api/ai/chat", signToken(uid, "test-secret"), body))
		if rec.Code != 400 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	var count int
	_ = a.db.QueryRow("SELECT COUNT(*) FROM ai_chats").Scan(&count)
	if count != 0 || len(store.objects) != 0 {
		t.Fatalf("invalid requests saved data: rows=%d objects=%d", count, len(store.objects))
	}
}
