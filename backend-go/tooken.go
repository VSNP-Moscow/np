package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// TookenClient — порт адаптера tooken.js: обычный чат и веб-поиск через /responses.
type TookenClient struct {
	BaseURL     string
	APIKey      string
	Model       string
	SearchModel string
	HTTP        *http.Client
}

func (t *TookenClient) available() bool { return t != nil && t.APIKey != "" }

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatTemplateKwargs struct {
	EnableThinking bool `json:"enable_thinking"`
}

type chatRequest struct {
	Model              string              `json:"model"`
	Messages           []ChatMessage       `json:"messages"`
	MaxTokens          int                 `json:"max_tokens"`
	Temperature        float64             `json:"temperature"`
	ChatTemplateKwargs *chatTemplateKwargs `json:"chat_template_kwargs,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (t *TookenClient) post(ctx context.Context, endpoint string, body any, timeout time.Duration, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.BaseURL+endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := t.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Tooken API HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("Tooken API: некорректный ответ: %w", err)
	}
	return nil
}

// Chat — POST /chat/completions без веб-поиска (порт callTooken).
func (t *TookenClient) Chat(ctx context.Context, system string, msgs []ChatMessage, maxTokens int) (string, error) {
	all := make([]ChatMessage, 0, len(msgs)+1)
	if system != "" {
		all = append(all, ChatMessage{Role: "system", Content: system})
	}
	all = append(all, msgs...)
	req := chatRequest{Model: t.Model, Messages: all, MaxTokens: maxTokens, Temperature: 0.35}
	if t.Model == "qwen3.8-flash" {
		req.ChatTemplateKwargs = &chatTemplateKwargs{EnableThinking: false}
	}
	var out chatResponse
	if err := t.post(ctx, "/chat/completions", req, 20*time.Second, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", errors.New("Tooken returned an empty answer")
	}
	return out.Choices[0].Message.Content, nil
}

type responsesRequest struct {
	Model           string            `json:"model"`
	Instructions    string            `json:"instructions"`
	Input           any               `json:"input"`
	Tools           []map[string]any  `json:"tools"`
	ToolChoice      string            `json:"tool_choice"`
	MaxOutputTokens int               `json:"max_output_tokens"`
	Reasoning       map[string]string `json:"reasoning"`
	Store           bool              `json:"store"`
}

type responsesResponse struct {
	Output []responsesOutputItem `json:"output"`
}

type responsesOutputItem struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Action *struct {
		URL     string `json:"url"`
		Sources []struct {
			URL string `json:"url"`
		} `json:"sources"`
	} `json:"action"`
	Content []struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Annotations []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"annotations"`
	} `json:"content"`
}

type SearchResult struct {
	Text    string
	Sources []string
}

const searchInstructionSuffix = "\nИспользуй встроенный веб-поиск. В поисковые запросы не включай имена, контакты и частные сведения. Ссылайся только на найденные страницы; не выдумывай ссылки. Если ответ содержит JSON, ставь ссылки-цитаты отдельно от JSON, чтобы его можно было разобрать."

// Search — POST /responses со встроенным веб-поиском (порт callTooken googleSearch).
func (t *TookenClient) Search(ctx context.Context, system string, msgs []ChatMessage, maxTokens int, timeout time.Duration) (*SearchResult, error) {
	if timeout <= 0 {
		timeout = 35 * time.Second
	}
	var input any
	if len(msgs) == 1 && msgs[0].Role == "user" {
		input = msgs[0].Content
	} else {
		input = msgs
	}
	req := responsesRequest{
		Model:           t.SearchModel,
		Instructions:    system + searchInstructionSuffix,
		Input:           input,
		Tools:           []map[string]any{{"type": "web_search", "search_context_size": "low"}},
		ToolChoice:      "required",
		MaxOutputTokens: maxTokens + 600,
		Reasoning:       map[string]string{"effort": "low"},
		Store:           false,
	}
	var out responsesResponse
	if err := t.post(ctx, "/responses", req, timeout, &out); err != nil {
		return nil, err
	}
	searchCalls := 0
	var textParts []string
	seen := map[string]bool{}
	sources := []string{}
	addURL := func(raw string) {
		if u := publicSourceURL(raw); u != "" && !seen[u] {
			seen[u] = true
			sources = append(sources, u)
		}
	}
	for _, item := range out.Output {
		switch item.Type {
		case "web_search_call":
			if item.Status == "completed" {
				searchCalls++
				if item.Action != nil {
					addURL(item.Action.URL)
					for _, s := range item.Action.Sources {
						addURL(s.URL)
					}
				}
			}
		case "message":
			for _, c := range item.Content {
				if c.Type != "output_text" {
					continue
				}
				textParts = append(textParts, c.Text)
				for _, a := range c.Annotations {
					if a.Type == "url_citation" {
						addURL(a.URL)
					}
				}
			}
		}
	}
	if searchCalls == 0 {
		return nil, errors.New("No completed web search")
	}
	text := strings.Join(textParts, "\n")
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("Tooken search returned an empty answer")
	}
	return &SearchResult{Text: text, Sources: sources}, nil
}

// publicSourceURL — порт publicSourceUrl: только http/https, без userinfo,
// без якоря и меток utm_* / ysclid.
func publicSourceURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return ""
	}
	u.Fragment = ""
	u.RawFragment = ""
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(k, "utm_") || k == "ysclid" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

var jsonBlockRe = regexp.MustCompile("(?s)```json\\s*(.*?)```")

// extractJSONBlock — порт extractJsonBlock: последний блок ```json ... ```.
func extractJSONBlock(text string) map[string]any {
	matches := jsonBlockRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(matches[len(matches)-1][1]), &out); err != nil {
		return nil
	}
	return out
}
