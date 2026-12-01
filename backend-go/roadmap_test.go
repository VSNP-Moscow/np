package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeSearchPayload — ответ /responses с одним реальным источником.
func fakeSearchPayload(foundURL string) map[string]any {
	return map[string]any{
		"output": []map[string]any{
			{
				"type":   "web_search_call",
				"status": "completed",
				"action": map[string]any{
					"url":     foundURL,
					"sources": []map[string]any{{"url": foundURL}},
				},
			},
			{
				"type": "message",
				"content": []map[string]any{{
					"type": "output_text",
					"text": "Найдено мероприятие [источник](" + foundURL + ").\n```json\n" +
						`{"region":"Москва","summary":"Найдены курсы.","priorities":[{"competency":"subject","score":2,"events":[{"title":"Курс по математике","date":"","url":"` + foundURL + `","source":"ИРО","description":"Курс"}]}]}` +
						"\n```",
				}},
			},
		},
	}
}

func TestRoadmapBackgroundFlow(t *testing.T) {
	foundURL := "https://iro.example.ru/course"
	f := newFakeTooken(t, func(map[string]any) any { return fakeSearchPayload(foundURL) })
	a := newTestApp(t, f)
	uid := seedUser(t, a, "rm@np.ru", "user", scoresJSON)
	h := a.routes()
	token := signToken(uid, "test-secret")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("POST", "/api/ai/roadmap/generate", token, `{"background":true}`))
	if rec.Code != 202 {
		t.Fatalf("generate: %d %s", rec.Code, rec.Body.String())
	}
	jobID, _ := decodeBody(t, rec)["jobId"].(string)
	if jobID == "" {
		t.Fatal("no jobId")
	}

	// Повторный запуск тем же пользователем возвращает тот же job.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("POST", "/api/ai/roadmap/generate", token, `{"background":true}`))
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), jobID) {
		t.Fatalf("second enqueue: %d %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	var final map[string]any
	for time.Now().Before(deadline) {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, authedRequest("GET", "/api/ai/roadmap/generation/"+jobID, token, ""))
		if rec.Code == 200 {
			final = decodeBody(t, rec)
			if final["status"] == "complete" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if final == nil || final["status"] != "complete" {
		t.Fatalf("job did not complete: %v", final)
	}
	rm, _ := final["roadmap"].(map[string]any)
	if rm == nil || rm["mode"] != "live" {
		t.Fatalf("roadmap = %v", rm)
	}
	srcs, _ := rm["sources"].([]any)
	if len(srcs) != 1 || srcs[0] != foundURL {
		t.Fatalf("sources = %v", srcs)
	}

	// GET /ai/roadmap после генерации: текущая версия в mentor_review;
	// proposal появится, только когда была approved-версия (как в Node).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/roadmap", token, ""))
	if rec.Code != 200 {
		t.Fatalf("roadmap get: %d", rec.Code)
	}
	roadmapBody := decodeBody(t, rec)
	rm2, _ := roadmapBody["roadmap"].(map[string]any)
	if rm2 == nil || rm2["status"] != "mentor_review" || rm2["mode"] != "live" {
		t.Fatalf("stored roadmap = %v", rm2)
	}
	if _, has := rm2["proposal"]; has {
		t.Fatalf("unexpected proposal without approved version: %v", rm2["proposal"])
	}

	// Чужой job недоступен.
	other := seedUser(t, a, "other@np.ru", "user", scoresJSON)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/roadmap/generation/"+jobID, signToken(other, "test-secret"), ""))
	if rec.Code != 404 {
		t.Fatalf("foreign job: %d", rec.Code)
	}
}

// TestRoadmapApprovedWithProposal — как в Node: активная версия не approved,
// поэтому клиенту отдаётся последняя approved + proposal (текущая).
func TestRoadmapApprovedWithProposal(t *testing.T) {
	f := newFakeTooken(t, nil)
	a := newTestApp(t, f)
	uid := seedUser(t, a, "appr@np.ru", "user", scoresJSON)
	h := a.routes()
	token := signToken(uid, "test-secret")

	_, err := a.db.Exec(
		`INSERT INTO roadmaps (user_id, region, summary, priorities, mode, status, version, source, change_reason)
		 VALUES (?,?,'Черновик ИИ',?, 'offline', 'mentor_review', 0, 'ai', 'ИИ обновил предложение')`,
		uid, "Москва", `[{"competency":"subject","score":2,"events":[]}]`)
	if err != nil {
		t.Fatalf("seed draft: %v", err)
	}
	_, err = a.db.Exec(
		`INSERT INTO roadmap_versions (user_id, version, region, summary, priorities, mode, source)
		 VALUES (?, 3, 'Москва', 'Утверждённая версия', '[{"competency":"method","score":4,"events":[]}]', 'live', 'mentor')`,
		uid)
	if err != nil {
		t.Fatalf("seed version: %v", err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedRequest("GET", "/api/ai/roadmap", token, ""))
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	rm, _ := decodeBody(t, rec)["roadmap"].(map[string]any)
	if rm["status"] != "approved" || rm["version"] != float64(3) {
		t.Fatalf("active = %v", rm)
	}
	if rm["summary"] != "Утверждённая версия" {
		t.Fatalf("summary = %v", rm["summary"])
	}
	proposal, _ := rm["proposal"].(map[string]any)
	if proposal == nil || proposal["summary"] != "Черновик ИИ" {
		t.Fatalf("proposal = %v", rm["proposal"])
	}
	if rm["proposalStatus"] != "mentor_review" {
		t.Fatalf("proposalStatus = %v", rm["proposalStatus"])
	}
}
