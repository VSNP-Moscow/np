package main

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	chatPagePath       = "/api/ai/chat/view"
	chatPageCookie     = "__Secure-np-chat"
	chatPageTextLimit  = 16 << 10
	chatPageFormLimit  = chatFileCount*chatFileLimit + 64<<10
	chatPageWrongLogin = "Неверная почта или пароль."
)

//go:embed chat_page.html
var chatPageHTML string

var chatPageTemplate = template.Must(template.New("chat-page").Parse(chatPageHTML))
var chatPagePathPrefix = regexp.MustCompile(`^(?:/[A-Za-z0-9_-]+)*$`)
var chatPageFileID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type chatPageMessage struct {
	Role, Text  string
	Attachments []chatFile
}

type chatPageData struct {
	SignedIn, HistoryUnavailable, AttachmentsEnabled bool
	Messages                                         []chatPageMessage
	Error, Email, Text, Format                       string
	FileCount, FileKiB                               int
}

type chatPageSubmission struct {
	Text        string       `json:"text"`
	Format      string       `json:"format,omitempty"`
	Attachments []chatUpload `json:"attachments,omitempty"`
}

func chatPageHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
}

func renderChatPage(w http.ResponseWriter, status int, data chatPageData) {
	data.FileCount, data.FileKiB = chatFileCount, chatFileLimit>>10
	var out bytes.Buffer
	if err := chatPageTemplate.ExecuteTemplate(&out, "chat-page", data); err != nil {
		log.Printf("[chat page] template: %v", err)
		http.Error(w, "Не удалось открыть страницу", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
}

// A path-rewriting proxy must configure the public cookie path; links and
// redirects themselves are relative to the browser's URL, not the backend's.
func chatPageCookiePath() string {
	if p := os.Getenv("NP_CHAT_PAGE_PATH"); strings.HasSuffix(p, chatPagePath) && chatPagePathPrefix.MatchString(strings.TrimSuffix(p, chatPagePath)) {
		return p
	}
	return chatPagePath
}

func setChatPageCookie(w http.ResponseWriter, value string, maxAge int) {
	cookie := &http.Cookie{Name: chatPageCookie, Value: value, Path: chatPageCookiePath(), MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if maxAge < 0 {
		cookie.Expires = time.Unix(1, 0).UTC()
	}
	http.SetCookie(w, cookie)
}

func chatPageSameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	expected := os.Getenv("NP_CHAT_PAGE_ORIGIN")
	if expected == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected = scheme + "://" + r.Host
	}
	want, err := url.Parse(expected)
	if err != nil || want.Host == "" || want.User != nil || (want.Scheme != "http" && want.Scheme != "https") ||
		(want.Path != "" && want.Path != "/") || want.RawQuery != "" || want.Fragment != "" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 1 {
		return false
	}
	source := r.Referer()
	if len(origins) == 1 {
		source = origins[0]
	}
	got, err := url.Parse(source)
	if err != nil || got.User != nil || got.Host == "" || (len(origins) == 1 && (got.Path != "" || got.RawQuery != "" || got.Fragment != "")) {
		return false
	}
	return want.Scheme == got.Scheme && strings.EqualFold(want.Host, got.Host)
}

func (a *app) chatPageSecret() string { return a.secret + "\x00np-chat-page-v1" }

func (a *app) chatPageUserID(r *http.Request) string {
	cookie, err := r.Cookie(chatPageCookie)
	if err != nil {
		return ""
	}
	id, _ := parseToken(cookie.Value, a.chatPageSecret())
	return id
}

// Reuse API authorization and business rules without forwarding browser cookies,
// inbound Authorization, arbitrary headers, or internal responses to the client.
func (a *app) chatPageAPIRequest(ctx context.Context, id, method, target string, body io.Reader) *http.Request {
	r, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		panic(err) // All targets are internal constants.
	}
	r.Header.Set("Authorization", "Bearer "+signToken(id, a.secret))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func chatPageRedirect(w http.ResponseWriter, target string) {
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

func (a *app) handleChatPageGet(w http.ResponseWriter, r *http.Request) {
	chatPageHeaders(w)
	a.renderChatHistory(w, r, a.chatPageUserID(r), http.StatusOK, chatPageData{})
}

func (a *app) renderChatHistory(w http.ResponseWriter, r *http.Request, id string, status int, data chatPageData) {
	if id == "" {
		renderChatPage(w, status, data)
		return
	}
	rec := httptest.NewRecorder()
	a.handleChatGet(rec, a.chatPageAPIRequest(r.Context(), id, http.MethodGet, "/api/ai/chat", nil))
	if rec.Code == http.StatusUnauthorized {
		setChatPageCookie(w, "", -1)
		renderChatPage(w, rec.Code, chatPageData{Error: "Войдите снова, чтобы открыть чат."})
		return
	}
	data.SignedIn = true
	var result struct {
		Messages           []chatPageMessage
		AttachmentsEnabled bool `json:"attachmentsEnabled"`
		DiagnosticActive   bool `json:"diagnosticActive"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		data.HistoryUnavailable = true
		if status == http.StatusOK {
			status = http.StatusBadGateway
		}
	} else {
		data.AttachmentsEnabled = result.AttachmentsEnabled && !result.DiagnosticActive
		data.Messages = result.Messages
		for i := range data.Messages {
			files := data.Messages[i].Attachments[:0]
			for _, file := range data.Messages[i].Attachments {
				if chatPageFileID.MatchString(file.ID) {
					files = append(files, file)
				}
			}
			data.Messages[i].Attachments = files
		}
	}
	renderChatPage(w, status, data)
}

func (a *app) handleChatPagePost(w http.ResponseWriter, r *http.Request) {
	chatPageHeaders(w)
	if !chatPageSameOrigin(r) {
		http.Error(w, "Запрос должен быть отправлен со страницы чата.", http.StatusForbidden)
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch kind {
	case "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Некорректная форма", chatPageReadStatus(err))
			return
		}
		switch r.PostForm.Get("intent") {
		case "login":
			a.chatPageLogin(w, r)
		case "logout":
			setChatPageCookie(w, "", -1)
			chatPageRedirect(w, "./view")
		default:
			http.Error(w, "Неизвестное действие", http.StatusBadRequest)
		}
	case "multipart/form-data":
		a.chatPageSend(w, r)
	default:
		http.Error(w, "Неподдерживаемый тип формы", http.StatusUnsupportedMediaType)
	}
}

func (a *app) chatPageLogin(w http.ResponseWriter, r *http.Request) {
	email, password := strings.TrimSpace(r.PostForm.Get("email")), r.PostForm.Get("password")
	data := chatPageData{Email: email, Error: chatPageWrongLogin}
	if email == "" || len(email) > 320 || password == "" || len(password) > 72 {
		renderChatPage(w, http.StatusBadRequest, data)
		return
	}
	remoteHost, _, _ := net.SplitHostPort(r.RemoteAddr)
	if a.limiter != nil && !a.limiter.allow("chat-login:"+remoteHost) {
		w.Header().Set("Retry-After", "60")
		data.Error = "Слишком много попыток. Попробуйте через минуту."
		renderChatPage(w, http.StatusTooManyRequests, data)
		return
	}
	u, err := loadUserByEmail(a.db, email)
	if errors.Is(err, sql.ErrNoRows) {
		// Use a dummy hash to avoid an immediate return for unknown accounts.
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"), []byte(password))
		renderChatPage(w, http.StatusUnauthorized, data)
		return
	}
	if err != nil {
		log.Printf("[chat page] login: %v", err)
		data.Error = "Не удалось войти. Попробуйте позже."
		renderChatPage(w, http.StatusInternalServerError, data)
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		renderChatPage(w, http.StatusUnauthorized, data)
		return
	}
	if u.EmailVerified == 0 {
		data.Error = "Подтвердите электронную почту перед входом."
		renderChatPage(w, http.StatusForbidden, data)
		return
	}
	setChatPageCookie(w, signToken(u.ID, a.chatPageSecret()), int(tokenTTL/time.Second))
	chatPageRedirect(w, "./view#compose")
}

func chatPageReadStatus(err error) int {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func readChatPageSubmission(w http.ResponseWriter, r *http.Request) (chatPageSubmission, int, string) {
	var submission chatPageSubmission
	const badForm = "Некорректная форма. Попробуйте ещё раз."
	const tooLarge = "Размер сообщения или файлов превышает допустимый."
	if r.ContentLength > chatPageFormLimit {
		return submission, http.StatusRequestEntityTooLarge, tooLarge
	}
	r.Body = http.MaxBytesReader(w, r.Body, chatPageFormLimit)
	reader, err := r.MultipartReader()
	if err != nil {
		return submission, http.StatusBadRequest, badForm
	}
	seen := map[string]bool{}
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return submission, chatPageReadStatus(err), badForm
		}
		name, filename := part.FormName(), part.FileName()
		if count >= chatFileCount+2 || (name != "files" && name != "text" && name != "format") ||
			(name != "files" && (filename != "" || seen[name])) {
			return submission, http.StatusBadRequest, badForm
		}
		seen[name] = true
		var limit int64 = chatPageTextLimit
		switch name {
		case "format":
			limit = int64(len("txt"))
		case "files":
			if filename == "" {
				limit = 0 // An unselected file input sends an empty part.
			} else {
				limit = chatFileLimit
				if len(submission.Attachments) >= chatFileCount {
					return submission, http.StatusBadRequest, "Слишком много файлов."
				}
			}
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return submission, chatPageReadStatus(err), badForm
		}
		if int64(len(data)) > limit {
			return submission, http.StatusRequestEntityTooLarge, tooLarge
		}
		switch name {
		case "text":
			submission.Text = string(data)
		case "format":
			submission.Format = string(data)
		case "files":
			if filename != "" {
				submission.Attachments = append(submission.Attachments, chatUpload{Name: filename, Data: encodeChatPageFile(data)})
			}
		}
	}
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return submission, chatPageReadStatus(err), tooLarge
	}
	if submission.Format != "" && submission.Format != "txt" && submission.Format != "md" {
		return submission, http.StatusBadRequest, "Неизвестный формат ответа."
	}
	if strings.TrimSpace(submission.Text) == "" && len(submission.Attachments) == 0 {
		return submission, http.StatusBadRequest, "Введите сообщение или прикрепите файл."
	}
	return submission, http.StatusOK, ""
}

func (a *app) chatPageSend(w http.ResponseWriter, r *http.Request) {
	id := a.chatPageUserID(r)
	if id == "" {
		renderChatPage(w, http.StatusUnauthorized, chatPageData{Error: "Войдите, чтобы отправить сообщение."})
		return
	}
	submission, status, message := readChatPageSubmission(w, r)
	data := chatPageData{Text: submission.Text, Format: submission.Format, Error: message}
	if status != http.StatusOK {
		a.renderChatHistory(w, r, id, status, data)
		return
	}
	payload, err := json.Marshal(submission)
	if err != nil {
		http.Error(w, "Не удалось отправить сообщение", http.StatusInternalServerError)
		return
	}
	rec := httptest.NewRecorder()
	a.handleChatPost(rec, a.chatPageAPIRequest(r.Context(), id, http.MethodPost, "/api/ai/chat", bytes.NewReader(payload)))
	if rec.Code >= 200 && rec.Code < 300 {
		chatPageRedirect(w, "./view#compose")
		return
	}
	if rec.Code == http.StatusUnauthorized {
		setChatPageCookie(w, "", -1)
		renderChatPage(w, rec.Code, chatPageData{Error: "Войдите снова, чтобы отправить сообщение."})
		return
	}
	data.Error = "Не удалось отправить сообщение. Попробуйте ещё раз."
	if rec.Code == http.StatusBadRequest || rec.Code == http.StatusRequestEntityTooLarge {
		var problem struct{ Error string }
		if json.Unmarshal(rec.Body.Bytes(), &problem) == nil && problem.Error != "" {
			data.Error = problem.Error
		}
	}
	a.renderChatHistory(w, r, id, rec.Code, data)
}

func encodeChatPageFile(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func (a *app) handleChatPageFile(w http.ResponseWriter, r *http.Request) {
	chatPageHeaders(w)
	id := a.chatPageUserID(r)
	fileID := r.PathValue("id")
	if id == "" {
		chatPageRedirect(w, "../../view")
		return
	}
	if !chatPageFileID.MatchString(fileID) {
		http.NotFound(w, r)
		return
	}
	internal := a.chatPageAPIRequest(r.Context(), id, r.Method, path.Join("/api/ai/chat/files", fileID), nil)
	internal.SetPathValue("id", fileID)
	a.handleChatFile(w, internal)
}
