package main

import (
	"encoding/json"
	"net/http"
)

// writeJSON отдаёт тело в том же виде, что res.json у Express.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// apiError — стандартная ошибка {"error": "..."} как в Node-роутах.
func apiError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}
