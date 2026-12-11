package main

import (
	"database/sql"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
)

// newApp собирает приложение. db == nil — режим «только прокси» (используется
// тестами реверс-прокси и стартом без базы).
func newApp(cfg Config, db *sql.DB) *app {
	a := &app{db: db, secret: cfg.JWTSecret, jobs: newJobRegistry(), limiter: newRateLimiter(), chatOnly: cfg.ChatOnly}
	// Клиент создаём всегда: available() проверяет ключ, а поля
	// model/searchModel нужны для /api/health и /api/ai/status даже офлайн.
	a.tooken = &TookenClient{
		BaseURL:     cfg.TookenBaseURL,
		APIKey:      cfg.TookenKey,
		Model:       cfg.TookenModel,
		SearchModel: cfg.TookenSearchModel,
	}
	if cfg.NodeUpstream != nil {
		proxy := httputil.NewSingleHostReverseProxy(cfg.NodeUpstream)
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("upstream error: %v", err)
			http.Error(w, "Node upstream unavailable", http.StatusBadGateway)
		}
		a.proxy = proxy
	}
	return a
}

// routes — нативные маршруты Go-инкремента; всё остальное уходит в Node.
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	if a.db != nil {
		mux.HandleFunc("GET /api/ai/chat/view", a.handleChatPageGet)
		mux.HandleFunc("POST /api/ai/chat/view", a.handleChatPagePost)
		mux.HandleFunc("GET /api/ai/chat/view/files/{id}", a.handleChatPageFile)
	}
	if a.chatOnly {
		return mux
	}
	if a.db != nil {
		mux.HandleFunc("GET /api/health", a.handleHealth)
		mux.HandleFunc("POST /api/auth/login", a.handleLogin)
		mux.HandleFunc("GET /api/auth/me", a.handleMe)
		mux.HandleFunc("GET /api/ai/status", a.handleAIStatus)
		mux.HandleFunc("GET /api/ai/quick-actions", a.handleQuickActions)
		mux.HandleFunc("GET /api/ai/chat", a.handleChatGet)
		mux.HandleFunc("POST /api/ai/chat", a.handleChatPost)
		mux.HandleFunc("GET /api/ai/chat/files/{id}", a.handleChatFile)
		mux.HandleFunc("GET /api/ai/roadmap", a.handleRoadmapGet)
		mux.HandleFunc("POST /api/ai/roadmap/generate", a.handleRoadmapGenerate)
		mux.HandleFunc("GET /api/ai/roadmap/generation/{id}", a.handleGenerationGet)
	}
	mux.HandleFunc("/", a.proxyFallback)
	return mux
}

func (a *app) proxyFallback(w http.ResponseWriter, r *http.Request) {
	if a.proxy == nil {
		http.Error(w, "Node upstream unavailable", http.StatusBadGateway)
		return
	}
	a.proxy.ServeHTTP(w, r)
}

// newHandler — конструктор для тестов реверс-прокси (без базы).
func newHandler(target *url.URL) http.Handler {
	cfg := Config{NodeUpstream: target, JWTSecret: "test-secret"}
	return newApp(cfg, nil).routes()
}
