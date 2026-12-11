package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// app — зависимости приложения.
type app struct {
	db          *sql.DB
	tooken      *TookenClient
	jobs        *JobRegistry
	limiter     *rateLimiter
	proxy       http.Handler
	secret      string
	chatStorage chatStorage
	chatOnly    bool
}

// requireAuth — порт middleware/auth.js: Bearer-токен -> загрузка пользователя.
func (a *app) requireAuth(w http.ResponseWriter, r *http.Request) (*User, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) <= 7 {
		apiError(w, http.StatusUnauthorized, "Нет токена авторизации")
		return nil, false
	}
	uid, err := parseToken(header[7:], a.secret)
	if err != nil {
		apiError(w, http.StatusUnauthorized, "Недействительный токен")
		return nil, false
	}
	u, err := loadUserByID(a.db, uid)
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, http.StatusUnauthorized, "Пользователь не найден")
		return nil, false
	}
	if err != nil {
		log.Printf("[auth] load user: %v", err)
		apiError(w, http.StatusInternalServerError, "Internal error")
		return nil, false
	}
	return u, true
}

// handleLogin — порт POST /api/auth/login.
func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		apiError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, "Некорректный запрос")
		return
	}
	u, err := loadUserByEmail(a.db, body.Email)
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, http.StatusUnauthorized, "Неверная почта или пароль")
		return
	}
	if err != nil {
		log.Printf("[login] db: %v", err)
		apiError(w, http.StatusInternalServerError, "Internal error")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(body.Password)) != nil {
		apiError(w, http.StatusUnauthorized, "Неверная почта или пароль")
		return
	}
	if u.EmailVerified == 0 {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Подтвердите электронную почту", "code": "EMAIL_NOT_VERIFIED"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": signToken(u.ID, a.secret), "user": u.Public()})
}

// handleMe — порт GET /api/auth/me.
func (a *app) handleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		apiError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	u, ok := a.requireAuth(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u.Public()})
}

// handleHealth — порт GET /api/health.
func (a *app) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"liveAiMode":   a.tooken.available(),
		"mailDelivery": false,
		"provider":     a.providerName(),
		"model":        nilOrEmpty(a.tooken.Model),
		"searchModel":  nilOrEmpty(a.tooken.SearchModel),
		"database":     "sqlite",
		"runtime":      "go",
		"time":         time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (a *app) providerName() string {
	if a.tooken.available() {
		return "tooken"
	}
	return "offline"
}

func nilOrEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// handleHealthz — проверка для systemd/балансировщика.
func handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
