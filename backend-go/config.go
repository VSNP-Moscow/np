package main

import (
	"net/url"
	"os"
)

const developmentJWTSecret = "dev-insecure-secret-change-me"

// Config — конфигурация Go-бэкенда из переменных окружения.
// Имена переменных совпадают с Node-бэкендом (JWT_SECRET, TOOKEN_API_KEY и т.д.),
// чтобы оба сервиса работали рядом с одной базой и одним ключом ИИ.
type Config struct {
	Addr              string
	NodeUpstream      *url.URL
	DBPath            string
	JWTSecret         string
	ChatOnly          bool
	TookenKey         string
	TookenBaseURL     string
	TookenModel       string
	TookenSearchModel string
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func configFromEnv() Config {
	cfg := Config{
		Addr: envOr("GO_PROXY_ADDR", "127.0.0.1:8080"),
		// Node хранит путь к базе в DB_PATH — читаем оба имени,
		// чтобы EnvironmentFile=/opt/np/backend/.env работал без правок.
		// Дефолт — то же место, что у Node (db.js: src/data/navpedagoga.sqlite).
		DBPath:            envOr("NP_DB_PATH", envOr("DB_PATH", "/opt/np/backend/src/data/navpedagoga.sqlite")),
		JWTSecret:         envOr("JWT_SECRET", developmentJWTSecret),
		ChatOnly:          os.Getenv("NP_CHAT_ONLY") == "1",
		TookenKey:         os.Getenv("TOOKEN_API_KEY"),
		TookenBaseURL:     envOr("TOOKEN_BASE_URL", "https://tooken.club/v1"),
		TookenModel:       envOr("TOOKEN_MODEL", "qwen3.8-flash"),
		TookenSearchModel: envOr("TOOKEN_SEARCH_MODEL", "gpt-5.6-luna"),
	}
	if raw := os.Getenv("NODE_UPSTREAM"); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
			cfg.NodeUpstream = u
		}
	}
	return cfg
}
