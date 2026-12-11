package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	cfg := configFromEnv()
	if cfg.JWTSecret == developmentJWTSecret {
		log.Fatal("set JWT_SECRET before starting the Go backend")
	}
	if !cfg.ChatOnly {
		if cfg.NodeUpstream == nil {
			log.Fatal("NODE_UPSTREAM must be an http(s) origin, e.g. http://127.0.0.1:4000")
		}
		if err := validateUpstream(cfg.NodeUpstream); err != nil {
			log.Fatal(err)
		}
	}
	dbPath := cfg.DBPath
	if dbPath == "" {
		dbPath = "navpedagoga.sqlite"
	}
	if cfg.ChatOnly {
		info, err := os.Stat(dbPath)
		if err != nil || !info.Mode().IsRegular() {
			log.Fatal("NP_CHAT_ONLY requires an existing SQLite database file")
		}
	}
	db, err := openDB(dbPath)
	if err != nil {
		log.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	defer db.Close()

	a := newApp(cfg, db)
	a.chatStorage, err = openS3ChatStorageFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if dir := os.Getenv("NP_CHAT_FILES_DIR"); dir != "" {
		if a.chatStorage != nil {
			log.Fatal("configure either S3 or NP_CHAT_FILES_DIR, not both")
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			log.Fatalf("open private chat storage: %v", err)
		}
		defer root.Close()
		a.chatStorage = localChatStorage{root: root}
	}
	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           a.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("np-go listening on %s; chat-only: %v; attachments: %v; tooken: %v", cfg.Addr, cfg.ChatOnly, a.chatStorage != nil, cfg.TookenKey != "")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func validateUpstream(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("NODE_UPSTREAM must be an http(s) origin without credentials, path, query or fragment")
	}
	return nil
}
