package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// createNotification — порт services/notifications.js.
func (a *app) createNotification(userID, typ, title, body, link string) {
	if userID == "" {
		return
	}
	if _, err := a.db.Exec(
		"INSERT INTO notifications (user_id, type, title, body, link) VALUES (?,?,?,?,?)",
		userID, orDefault(typ, "info"), title, body, nilIfEmpty(link)); err != nil {
		log.Printf("[notification] insert: %v", err)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// handleRoadmapGenerate — порт POST /api/ai/roadmap/generate (sync + background).
func (a *app) handleRoadmapGenerate(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	// В Node лимит считается по IP; за PHP-прокси демо IP один на всех,
	// поэтому здесь ключ — пользователь.
	if !a.limiter.allow("rm:" + u.ID) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Слишком много запросов на построение карты — подождите минуту."})
		return
	}
	var body struct {
		Region     string `json:"region"`
		Background bool   `json:"background"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body)

	if u.Role != "user" {
		apiError(w, http.StatusForbidden, "Для наставника обновление ИИ доступно в карточке педагога")
		return
	}
	region := strings.TrimSpace(body.Region)
	if region == "" {
		region = strings.TrimSpace(u.Region)
	}
	if region == "" {
		apiError(w, http.StatusBadRequest, "Укажите регион в профиле или в запросе")
		return
	}
	if !u.HasScores() {
		apiError(w, http.StatusBadRequest, "Сначала пройдите диагностику с ИИ-наставником")
		return
	}

	// ctx фоновой задачи не привязан к запросу: клиент получает 202 сразу,
	// а поиск продолжает работать (как Promise в Node).
	generate := func(ctx context.Context, searchTimeout time.Duration) (map[string]any, error) {
		if region != u.Region {
			if _, err := a.db.Exec("UPDATE users SET region = ? WHERE id = ?", region, u.ID); err != nil {
				log.Printf("[roadmap] update region: %v", err)
			}
		}
		withRegion := *u
		withRegion.Region = region
		rm, err := a.generateRoadmap(ctx, &withRegion, searchTimeout)
		if err != nil {
			return nil, err
		}
		if u.MentorID.Valid && u.MentorID.String != "" {
			a.createNotification(u.MentorID.String, "roadmap", "Новая редакция карты ждёт согласования",
				u.FullName+": проверьте предложение и опубликуйте подходящие варианты.", "#/mentees/"+u.ID)
		}
		return map[string]any{"roadmap": rm}, nil
	}

	if body.Background {
		jobID, outcome := a.jobs.enqueue(u.ID, u.ID, func() (map[string]any, error) {
			return generate(context.Background(), 75*time.Second)
		})
		switch outcome {
		case enqueueConflict:
			apiError(w, http.StatusConflict, "Поиск для этого педагога уже идёт.")
		case enqueueOverloaded:
			apiError(w, http.StatusServiceUnavailable, "Сейчас идут другие поиски. Попробуйте чуть позже.")
		default:
			writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID})
		}
		return
	}

	result, err := generate(r.Context(), 35*time.Second)
	if err != nil {
		if errors.Is(err, errNoScores) {
			apiError(w, http.StatusBadRequest, "Сначала пройдите диагностику с ИИ-наставником")
			return
		}
		apiError(w, http.StatusInternalServerError, "Не удалось построить карту: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}
