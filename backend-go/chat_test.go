package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatFiltersCannedHistory(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	uid := seedUser(t, a, "chat@np.ru", "user", scoresJSON)
	h := a.routes()

	seedHistory := []struct{ role, text string }{
		{"user", "что мне делать с классом?"},
		{"ai", "🔍 Анализ дефицитов:\n📚 Предметные (2.0/5) → обновите знания"},
		{"ai", "Живой прежний ответ ассистента."},
	}
	for _, m := range seedHistory {
		if _, err := a.db.Exec("INSERT INTO ai_chats (user_id, role, text) VALUES (?,?,?)", uid, m.role, m.text); err != nil {
			t.Fatalf("seed chat: %v", err)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("POST", "/api/ai/chat", signToken(uid, "test-secret"), `{"text":"Ещё вопрос по карьерe"}`))
	if rec.Code != 200 {
		t.Fatalf("chat: code %d body %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", msgs)
	}
	msg := msgs[0].(map[string]any)
	if msg["role"] != "ai" || msg["text"] != "ЖИВОЙ-ОТВЕТ-ЧАТА" {
		t.Fatalf("msg = %v", msg)
	}

	// Заглушка Tooken должна получить историю без canned-строки.
	sent := f.lastBody["messages"].([]any)
	joined := ""
	for _, m := range sent {
		mm := m.(map[string]any)
		joined += fmt.Sprint(mm["content"]) + "\n"
	}
	if strings.Contains(joined, "Анализ дефицитов") {
		t.Errorf("canned reply leaked into model history:\n%s", joined)
	}
	if !strings.Contains(joined, "Живой прежний ответ") {
		t.Errorf("normal history missing:\n%s", joined)
	}
	if !strings.Contains(joined, "Ещё вопрос по карьерe") {
		t.Errorf("current message missing:\n%s", joined)
	}

	var count int
	_ = a.db.QueryRow("SELECT COUNT(*) FROM ai_chats WHERE user_id = ? AND role = 'ai'", uid).Scan(&count)
	if count != 3 { // 2 из истории + 1 новый ответ
		t.Fatalf("saved ai rows = %d", count)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/chat", signToken(uid, "test-secret"), ""))
	if rec.Code != 200 {
		t.Fatalf("chat get: %d", rec.Code)
	}
	chatBody := decodeBody(t, rec)
	list, _ := chatBody["messages"].([]any)
	if len(list) != 5 {
		t.Fatalf("chat history len = %d", len(list))
	}
	if chatBody["diagnosticActive"] != false {
		t.Fatalf("diagnosticActive = %v", chatBody["diagnosticActive"])
	}
}

func TestChatEmptyAndUnauthorized(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	uid := seedUser(t, a, "empty@np.ru", "user", scoresJSON)
	h := a.routes()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("POST", "/api/ai/chat", signToken(uid, "test-secret"), `{"text":"   "}`))
	if rec.Code != 400 {
		t.Fatalf("empty: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/ai/chat", strings.NewReader(`{"text":"привет"}`)))
	if rec.Code != 401 {
		t.Fatalf("no token: %d", rec.Code)
	}
}
