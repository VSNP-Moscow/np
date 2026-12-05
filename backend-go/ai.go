package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// handleAIStatus — порт GET /api/ai/status.
func (a *app) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	_ = u
	writeJSON(w, http.StatusOK, map[string]any{
		"liveMode":     a.tooken.available(),
		"provider":     a.providerName(),
		"model":        nilOrEmpty(a.tooken.Model),
		"searchModel":  nilOrEmpty(a.tooken.SearchModel),
		"quickActions": QUICK_ACTIONS,
	})
}

// handleQuickActions — порт GET /api/ai/quick-actions.
func (a *app) handleQuickActions(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	actions := make([]map[string]string, 0, len(QUICK_ACTIONS))
	for _, qa := range QUICK_ACTIONS {
		actions = append(actions, map[string]string{"id": qa.ID, "label": qa.Label, "prompt": quickActionText(qa.ID, u)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": actions})
}

// isDiagnosticActive — SELECT done FROM ai_profiles.
func (a *app) isDiagnosticActive(userID string) bool {
	var done int
	err := a.db.QueryRow("SELECT done FROM ai_profiles WHERE user_id = ?", userID).Scan(&done)
	if err != nil {
		return false
	}
	return done == 0
}

// diagnosticProgress — порт getDiagnosticProgress.
func (a *app) diagnosticProgress(userID string) map[string]any {
	var stepIndex, done, awaiting int
	err := a.db.QueryRow("SELECT step_index, awaiting_followup, done FROM ai_profiles WHERE user_id = ?", userID).Scan(&stepIndex, &awaiting, &done)
	total := len(DIALOG_ITEMS)
	if err != nil {
		return map[string]any{"started": false, "done": false, "current": 0, "total": total, "percent": 0}
	}
	current := stepIndex
	if current > total-1 {
		current = total - 1
	}
	if current < 0 {
		current = 0
	}
	var competency any
	if !boolDone(done) {
		if current < len(DIALOG_ITEMS) {
			competency = DIALOG_ITEMS[current].ID
		}
	}
	shownCurrent := current + 1
	percent := current * 100 / total
	if boolDone(done) {
		shownCurrent = total
		percent = 100
		competency = nil
	}
	return map[string]any{
		"started":          true,
		"done":             boolDone(done),
		"current":          shownCurrent,
		"total":            total,
		"percent":          percent,
		"competency":       competency,
		"awaitingFollowup": awaiting != 0,
	}
}

func boolDone(v int) bool { return v != 0 }

// handleChatGet — порт GET /api/ai/chat.
func (a *app) handleChatGet(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT m.id, m.role, m.text, m.chips, m.action, f.id, f.name, f.mime_type, f.size
		FROM ai_chats m LEFT JOIN ai_chat_files f ON m.id = f.message_id
		WHERE m.user_id = ? ORDER BY m.id, f.id`, u.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	defer rows.Close()
	messages := []map[string]any{}
	var lastID int64
	for rows.Next() {
		var id int64
		var role, text string
		var chips, action, fileID, name, mimeType sql.NullString
		var size sql.NullInt64
		if err := rows.Scan(&id, &role, &text, &chips, &action, &fileID, &name, &mimeType, &size); err != nil {
			apiError(w, http.StatusInternalServerError, "Internal error")
			return
		}
		if len(messages) > 0 && id == lastID {
			msg := messages[len(messages)-1]
			files, _ := msg["attachments"].([]chatFile)
			msg["attachments"] = append(files, chatFile{ID: fileID.String, Name: name.String, Type: mimeType.String, Size: int(size.Int64)})
			continue
		}
		lastID = id
		msg := map[string]any{"role": role, "text": text}
		if fileID.Valid {
			msg["attachments"] = []chatFile{{ID: fileID.String, Name: name.String, Type: mimeType.String, Size: int(size.Int64)}}
		}
		if chips.Valid && chips.String != "" && chips.String != "null" {
			var parsed any
			if json.Unmarshal([]byte(chips.String), &parsed) == nil && parsed != nil {
				msg["chips"] = parsed
			}
		}
		if action.Valid && action.String != "" {
			msg["action"] = action.String
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"attachmentsEnabled": a.chatStorage != nil,
		"messages":           messages,
		"diagnosticActive":   a.isDiagnosticActive(u.ID),
		"diagnosticProgress": a.diagnosticProgress(u.ID),
	})
}

// handleChatPost — порт POST /api/ai/chat (с патчем фильтрации canned-истории).
func (a *app) handleChatPost(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	var body struct {
		Text        string       `json:"text"`
		Format      string       `json:"format"`
		Attachments []chatUpload `json:"attachments"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	err := dec.Decode(&body)
	if err == nil {
		if trailing := dec.Decode(new(any)); trailing != io.EOF {
			err = trailing
			if err == nil {
				err = errors.New("extra JSON value")
			}
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			apiError(w, http.StatusRequestEntityTooLarge, "Запрос слишком большой")
		} else {
			apiError(w, http.StatusBadRequest, "Некорректный запрос")
		}
		return
	}
	text := strings.TrimSpace(body.Text)
	if len(text) > 16<<10 || (text == "" && len(body.Attachments) == 0) {
		apiError(w, http.StatusBadRequest, "Добавьте файл или введите сообщение не длиннее 16 КБ")
		return
	}
	format := body.Format
	if format != "" && format != "txt" && format != "md" {
		apiError(w, http.StatusBadRequest, "Выберите TXT или MD")
		return
	}
	if format == "" && a.chatStorage != nil {
		format = requestedChatFormat(text)
	}
	files, err := parseChatUploads(body.Attachments)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(files) > 0 || format != "" {
		if a.isDiagnosticActive(u.ID) {
			apiError(w, http.StatusBadRequest, "Во время диагностики чат принимает только текст")
			return
		}
		if a.chatStorage == nil {
			apiError(w, http.StatusServiceUnavailable, "Хранилище вложений не настроено")
			return
		}
	}
	rows, err := a.db.QueryContext(r.Context(), "SELECT role, text FROM ai_chats WHERE user_id = ? ORDER BY id DESC LIMIT 8", u.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	history := []chatRow{}
	for rows.Next() {
		var role, msgText string
		if err := rows.Scan(&role, &msgText); err == nil {
			history = append(history, chatRow{role, msgText})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	// в обратном порядке + фильтр canned-ответов (патч Node)
	ordered := make([]chatRow, 0, len(history))
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if isCannedReply(m.role, m.text) {
			continue
		}
		ordered = append(ordered, m)
	}
	msgs := make([]ChatMessage, 0, len(ordered))
	for _, m := range ordered {
		role := "user"
		if m.role == "ai" {
			role = "assistant"
		}
		msgs = append(msgs, ChatMessage{Role: role, Content: m.text})
	}
	ctx := r.Context()
	var replyText string
	var replyFiles []chatFile
	if len(files) > 0 || format != "" {
		replyText, replyFiles = a.replyWithChatFiles(ctx, text, msgs, files, format)
	} else {
		replyText = assistantReply(ctx, a, u, text, msgs)
	}
	if err := a.saveChatExchange(ctx, u.ID, text, replyText, files, replyFiles); err != nil {
		apiError(w, http.StatusInternalServerError, "Не удалось сохранить сообщения")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"message":  chatMessagePayload("user", text, files),
		"messages": []map[string]any{chatMessagePayload("ai", replyText, replyFiles)},
	})
}

type chatRow struct {
	role string
	text string
}

// handleRoadmapGet — порт GET /api/ai/roadmap.
func (a *app) handleRoadmapGet(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	rm, err := a.getStoredRoadmap(u.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roadmap": rm})
}

// handleGenerationGet — порт GET /api/ai/roadmap/generation/:id.
func (a *app) handleGenerationGet(w http.ResponseWriter, r *http.Request) {
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	jobID := r.PathValue("id")
	job := a.jobs.get(jobID)
	if job == nil || job.OwnerID != u.ID {
		apiError(w, http.StatusNotFound, "Запрос не найден. Обновите карту или запустите поиск повторно.")
		return
	}
	if job.Status == "failed" {
		apiError(w, http.StatusInternalServerError, "Не удалось построить карту. Попробуйте ещё раз.")
		return
	}
	body := map[string]any{"status": job.Status}
	for k, v := range job.Result {
		body[k] = v
	}
	writeJSON(w, http.StatusOK, body)
}
