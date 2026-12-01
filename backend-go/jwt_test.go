package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJWTShapeAndRoundTrip(t *testing.T) {
	tok := signToken("uid-123", "s3cr3t")
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d", len(parts))
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var h map[string]string
	_ = json.Unmarshal(header, &h)
	if h["alg"] != "HS256" || h["typ"] != "JWT" {
		t.Fatalf("header = %v", h)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	_ = json.Unmarshal(payload, &claims)
	if claims["uid"] != "uid-123" {
		t.Fatalf("uid = %v", claims["uid"])
	}
	if exp, ok := claims["exp"].(float64); !ok || exp <= float64(time.Now().Unix()) {
		t.Fatalf("exp = %v", claims["exp"])
	}
	uid, err := parseToken(tok, "s3cr3t")
	if err != nil || uid != "uid-123" {
		t.Fatalf("parseToken -> %q, %v", uid, err)
	}
}

func TestJWTRejectsBadToken(t *testing.T) {
	if _, err := parseToken("not.a.token", "s"); err == nil {
		t.Fatal("malformed token accepted")
	}
	tok := signToken("uid", "secret-a")
	if _, err := parseToken(tok, "secret-b"); err == nil {
		t.Fatal("wrong secret accepted")
	}
}

func TestCannedReplyFilter(t *testing.T) {
	canned := []string{
		"🔍 Анализ дефицитов:\n📚 Предметные (2.0/5)",
		"Подсказка из встроенного справочника:\n\nЧто-то",
		"ИИ временно недоступен. Пока — подсказка из встроенного справочника:\n\n📅 План",
		"Чтобы найти актуальные мероприятия в вашем регионе — используйте кнопку",
	}
	for _, c := range canned {
		if !isCannedReply("ai", c) {
			t.Errorf("canned reply not filtered: %q", c[:40])
		}
	}
	normal := "Обычный живой ответ ассистента."
	if isCannedReply("ai", normal) {
		t.Error("normal reply filtered")
	}
	if isCannedReply("user", "🔍 Анализ дефицитов: продолжение") {
		t.Error("user message must never be filtered")
	}
}

func TestExtractJSONBlockTakesLast(t *testing.T) {
	text := "intro ```json {\"a\":1} ``` middle ```json {\"region\":\"Москва\",\"priorities\":[]} ``` tail"
	parsed := extractJSONBlock(text)
	if parsed == nil {
		t.Fatal("nil")
	}
	if parsed["region"] != "Москва" {
		t.Fatalf("region = %v", parsed["region"])
	}
	if extractJSONBlock("no json here") != nil {
		t.Fatal("should be nil")
	}
}

func TestPublicSourceURL(t *testing.T) {
	cases := map[string]string{
		"https://x.ru/a?utm_source=y&keep=1#frag": "https://x.ru/a?keep=1",
		"http://x.ru/page":                        "http://x.ru/page",
		"ftp://x.ru":                              "",
		"":                                        "",
	}
	for in, want := range cases {
		if got := publicSourceURL(in); got != want {
			t.Errorf("publicSourceURL(%q) = %q, want %q", in, got, want)
		}
	}
}
