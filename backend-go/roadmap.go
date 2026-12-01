package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const STALE_MS = 4 * 24 * 3600 * 1000 // карта устаревает через 4 дня

var roadmapStatuses = map[string]bool{"mentor_review": true, "approved": true, "changes_requested": true}

var errNoScores = errors.New("NO_SCORES")

// ROADMAP_SYSTEM — дословный порт промпта roadmap.js (Tooken-ветка).
const ROADMAP_SYSTEM = `Ты — ИИ-наставник образовательной платформы «НавигаторПедагога» для молодых педагогов России.

Используй доступный веб-поиск. Твоя задача — найти РЕАЛЬНЫЕ, актуальные мероприятия для молодых педагогов (вебинары, курсы повышения квалификации, конкурсы, форумы, школы молодого педагога) в указанном регионе России.

Приоритетные источники:
- Общероссийский профсоюз образования и его региональные отделения (сайт eseur.ru и региональные организации профсоюза, например «профсоюз образования <регион>»)
- Региональные министерства/департаменты образования
- Региональные институты развития образования / ИПК / ИРО
- Конкурс «Учитель года» и «Педагогический дебют», региональные этапы
- Школа молодого педагога / молодого специалиста в конкретном регионе

Тебе передан профиль педагога и его баллы по 6 компетенциям (1-5, где ≤2 — выраженный дефицит, приоритет для развития).
Сделай один компактный поисковый запрос по региону и двум самым слабым компетенциям. Подбери до трёх мероприятий, не более одного на компетенцию: будущие события либо действующие курсы с открытым набором. Если дата мероприятия не указана в источнике, оставь её пустой. Не используй прошедшие события и общие страницы без подходящей программы.

ВАЖНО: используй только то, что реально нашёл через поиск. Не придумывай названия, даты или ссылки. Если по какой-то компетенции в регионе ничего релевантного не нашлось — честно оставь для неё пустой список "events", не выдумывай.

Перед блоком JSON приведи краткий список с веб-цитатой на страницу организатора каждого рекомендованного мероприятия. В JSON укажи те же точные URL, не добавляя цитаты внутрь блока. В конце ответа выведи валидный JSON в блоке ` + "```json ... ```" + ` по схеме:
{
  "region": "название региона",
  "summary": "2-3 предложения на русском о том, что удалось найти",
  "priorities": [
    {
      "competency": "id компетенции (subject|pedagogy|method|digital|communication|personal)",
      "score": число,
      "events": [
        { "title": "...", "date": "если известна, иначе пусто", "url": "полная ссылка", "source": "название сайта/организации", "description": "1 предложение" }
      ]
    }
  ]
}
JSON-блок обязателен и должен идти последним.`

// rmEvent / rmPriority — нормализованные блоки карты (после normalizePriorities).
type rmEvent struct {
	Title       string `json:"title"`
	Date        string `json:"date"`
	URL         string `json:"url"`
	Source      string `json:"source"`
	Description string `json:"description"`
}

type rmPriority struct {
	Competency string    `json:"competency"`
	Score      float64   `json:"score"`
	Events     []rmEvent `json:"events"`
}

// roadmapDraft — то, что уходит в saveRoadmap (аналог parsed из Node).
type roadmapDraft struct {
	Region       string
	Summary      string
	Priorities   []rmPriority
	Mode         string
	RawText      string
	Sources      []string
	SearchStatus map[string]any
	ChangeReason string
}

// safeURL — порт safeUrl: только http/https.
func safeURL(value string) string {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.String()
}

func toStr(v any) string {
	s, _ := v.(string)
	return s
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case string:
		f, _ := strconv.ParseFloat(n, 64)
		return f
	}
	return 0
}

func trimCut(s string, n int) string {
	s = strings.TrimSpace(s)
	return cutRunes(s, n)
}

// normalizePriorities — порт normalizePriorities: валидные компетенции,
// максимум 5 мероприятий, обрезка полей, фильтр по непустому title.
func normalizePriorities(raw any, scores map[string]float64) []rmPriority {
	items, _ := raw.([]any)
	out := []rmPriority{}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		comp := toStr(m["competency"])
		if competencyByID(comp) == nil {
			continue
		}
		score := toFloat(m["score"])
		if score == 0 {
			score = scores[comp]
		}
		p := rmPriority{Competency: comp, Score: score, Events: []rmEvent{}}
		if evs, ok := m["events"].([]any); ok {
			for i, ev := range evs {
				if i >= 5 {
					break
				}
				em, _ := ev.(map[string]any)
				e := rmEvent{
					Title:       trimCut(toStr(em["title"]), 240),
					Date:        trimCut(toStr(em["date"]), 80),
					URL:         safeURL(toStr(em["url"])),
					Source:      trimCut(toStr(em["source"]), 160),
					Description: trimCut(toStr(em["description"]), 1000),
				}
				if e.Title != "" {
					p.Events = append(p.Events, e)
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func formatScore(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// offlineRoadmap — порт: мероприятия из общего каталога платформы.
func (a *app) offlineRoadmap(u *User, note string) roadmapDraft {
	ranked := weakestFirst(u.Scores())
	if len(ranked) > 6 {
		ranked = ranked[:6]
	}
	priorities := []rmPriority{}
	found := 0
	for _, r := range ranked {
		events := []rmEvent{}
		rows, err := a.db.Query(
			"SELECT title, event_date, url, source, description FROM events WHERE area = ? AND (region = 'Все регионы' OR region = ?) ORDER BY created_at DESC LIMIT 2",
			r.Comp.ID, u.Region)
		if err == nil {
			for rows.Next() {
				var title, date, evURL, source, description sql.NullString
				if scanErr := rows.Scan(&title, &date, &evURL, &source, &description); scanErr == nil {
					events = append(events, rmEvent{Title: title.String, Date: date.String, URL: evURL.String, Source: source.String, Description: description.String})
				}
			}
			rows.Close()
		}
		found += len(events)
		priorities = append(priorities, rmPriority{Competency: r.Comp.ID, Score: r.Score, Events: events})
	}
	region := u.Region
	if region == "" {
		region = "не указан"
	}
	summary := note
	if summary == "" {
		summary = "Офлайн-режим: показаны мероприятия из общего каталога платформы."
	}
	return roadmapDraft{
		Region:       region,
		Summary:      summary,
		Priorities:   priorities,
		Mode:         "offline",
		SearchStatus: map[string]any{"provider": "catalog", "checked": 0, "found": found, "searchedAt": time.Now().UnixMilli()},
	}
}

// progressRowJSON — JSON.stringify(progressRows) из Node: ключи в порядке колонок.
func (a *app) progressRowsJSON(userID string) (string, bool) {
	rows, err := a.db.Query(
		"SELECT competency_id, event_title, status, report_text, usefulness_rating, mentor_rating FROM roadmap_progress WHERE user_id = ? ORDER BY updated_at DESC LIMIT 20",
		userID)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var competencyID, eventTitle, status, reportText sql.NullString
		var usefulness, mentorRating sql.NullInt64
		if err := rows.Scan(&competencyID, &eventTitle, &status, &reportText, &usefulness, &mentorRating); err == nil {
			out = append(out, map[string]any{
				"competency_id":     nullOrString(competencyID),
				"event_title":       nullOrString(eventTitle),
				"status":            nullOrString(status),
				"report_text":       nullOrString(reportText),
				"usefulness_rating": nullOrInt(usefulness),
				"mentor_rating":     nullOrInt(mentorRating),
			})
		}
	}
	if len(out) == 0 {
		return "", false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", false
	}
	return cutRunes(string(b), 6000), true
}

func nullOrInt(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}

// generateRoadmap — порт tooken-ветки generateRoadmap: веб-поиск через /responses,
// фильтрация мероприятий по реальным источникам, офлайн-фолбэки.
func (a *app) generateRoadmap(ctx context.Context, u *User, searchTimeout time.Duration) (map[string]any, error) {
	scores := u.Scores()
	if !u.HasScores() {
		return nil, errNoScores
	}
	if !a.tooken.available() {
		return a.saveRoadmap(u.ID, a.offlineRoadmap(u, ""))
	}
	region := u.Region
	if region == "" {
		return a.saveRoadmap(u.ID, a.offlineRoadmap(u, "Регион не указан — укажите его в профиле, чтобы включить поиск реальных мероприятий."))
	}

	ranked := weakestFirst(scores)
	var scoreLine strings.Builder
	for i, r := range ranked {
		if i > 0 {
			scoreLine.WriteString(", ")
		}
		fmt.Fprintf(&scoreLine, "%s (%s) = %s", r.Comp.Label, r.Comp.ID, formatScore(r.Score))
	}
	searchProfile := fmt.Sprintf("Сегодня: %s. Предмет: %s. Стаж: %d лет. Регион: %s.\nБаллы по компетенциям (1-5): %s.\nНайди реальные мероприятия для региона %q под указанные дефициты и построй дорожную карту по инструкции.",
		time.Now().UTC().Format("2006-01-02"), u.Subject, u.YearsExperience, region, scoreLine.String(), region)

	var mentorComment sql.NullString
	_ = a.db.QueryRow("SELECT mentor_comment FROM roadmaps WHERE user_id = ?", u.ID).Scan(&mentorComment)
	profileLine := searchProfile
	if mentorComment.Valid && strings.TrimSpace(mentorComment.String) != "" {
		profileLine += "\nОбязательная корректировка наставника: " + mentorComment.String
	}
	if progressJSON, ok := a.progressRowsJSON(u.ID); ok {
		profileLine += "\nФактический прогресс и обратная связь: " + progressJSON
	}
	_ = profileLine

	res, err := a.tooken.Search(ctx, ROADMAP_SYSTEM, []ChatMessage{{Role: "user", Content: searchProfile}}, 900, searchTimeout)
	if err != nil {
		log.Printf("[generateRoadmap] search failed: %v", err)
		return a.saveRoadmap(u.ID, a.offlineRoadmap(u, "Веб-поиск временно недоступен. Показаны мероприятия из каталога платформы."))
	}

	parsed := extractJSONBlock(res.Text)
	rawPriorities, prioritiesIsArray := anyArray(parsed["priorities"])
	if parsed == nil || !prioritiesIsArray {
		draft := a.offlineRoadmap(u, "Не удалось получить структурированный ответ от ИИ — показаны мероприятия из общего каталога. Попробуйте обновить карту ещё раз.")
		draft.RawText = cutRunes(res.Text, 4000)
		return a.saveRoadmap(u.ID, draft)
	}

	// Tooken-фильтр: только мероприятия с URL из реальных результатов поиска.
	sourceSet := map[string]bool{}
	for _, s := range res.Sources {
		sourceSet[s] = true
	}
	filtered := []rmPriority{}
	for _, p := range normalizePriorities(rawPriorities, scores) {
		score := scores[p.Competency]
		if score == 0 {
			score = 3
		}
		events := []rmEvent{}
		for _, e := range p.Events {
			e.URL = publicSourceURL(e.URL)
			if e.URL != "" && sourceSet[e.URL] {
				events = append(events, e)
				if len(events) >= 1 {
					break
				}
			}
		}
		filtered = append(filtered, rmPriority{Competency: p.Competency, Score: score, Events: events})
	}
	seen := map[string]bool{}
	sources := []string{}
	found := 0
	for _, p := range filtered {
		for _, e := range p.Events {
			found++
			if !seen[e.URL] {
				seen[e.URL] = true
				sources = append(sources, e.URL)
			}
		}
	}
	if len(sources) == 0 {
		return a.saveRoadmap(u.ID, a.offlineRoadmap(u, "В веб-поиске не нашлось подходящих мероприятий со ссылками на источники. Показаны мероприятия из каталога платформы."))
	}
	return a.saveRoadmap(u.ID, roadmapDraft{
		Region:       region,
		Summary:      "Рекомендации подобраны по результатам веб-поиска. Уточняйте даты и условия участия на сайтах организаторов.",
		Priorities:   filtered,
		Mode:         "live",
		RawText:      cutRunes(res.Text, 4000),
		Sources:      sources,
		SearchStatus: map[string]any{"provider": "ai-search", "checked": len(res.Sources), "found": found, "searchedAt": time.Now().UnixMilli()},
	})
}

func anyArray(v any) ([]any, bool) {
	arr, ok := v.([]any)
	return arr, ok
}

const roadmapColumns = `region, summary, priorities, mode, raw_text, sources, search_status, generated_at, status, version, source, mentor_comment, change_reason, approved_by, approved_at`

type roadmapRecord struct {
	Region, Summary, Mode, Status, Source string
	Priorities, RawText                   sql.NullString
	Sources, SearchStatus                 sql.NullString
	GeneratedAt                           sql.NullString
	Version                               int
	MentorComment, ChangeReason           sql.NullString
	ApprovedBy, ApprovedAt                sql.NullString
}

func scanRoadmapRecord(sc scanner) (*roadmapRecord, error) {
	rec := &roadmapRecord{}
	err := sc.Scan(&rec.Region, &rec.Summary, &rec.Priorities, &rec.Mode, &rec.RawText, &rec.Sources, &rec.SearchStatus,
		&rec.GeneratedAt, &rec.Status, &rec.Version, &rec.Source, &rec.MentorComment, &rec.ChangeReason, &rec.ApprovedBy, &rec.ApprovedAt)
	if err != nil {
		return nil, err
	}
	return rec, nil
}

var groqNoteRe = regexp.MustCompile(`(?i)\s*Чтобы включить поиск реальных мероприятий по региону, укажите GROQ_API_KEY на сервере\.`)

// mapRoadmapRecord — порт mapRoadmap: те же ключи, что уходят в API.
func mapRoadmapRecord(rec *roadmapRecord, forcedStatus string, generatedFrom sql.NullString, dropRawText bool) map[string]any {
	status := rec.Status
	if roadmapStatuses[status] != true {
		status = "mentor_review"
	}
	if forcedStatus != "" {
		status = forcedStatus
	}
	summary := rec.Summary
	if rec.Mode == "offline" {
		summary = groqNoteRe.ReplaceAllString(summary, "")
	}
	priorities := any([]any{})
	if rec.Priorities.Valid && rec.Priorities.String != "" {
		var parsed any
		if json.Unmarshal([]byte(rec.Priorities.String), &parsed) == nil {
			if arr, ok := parsed.([]any); ok {
				priorities = arr
			}
		}
	}
	sources := []string{}
	if rec.Sources.Valid && rec.Sources.String != "" {
		var parsed []string
		if json.Unmarshal([]byte(rec.Sources.String), &parsed) == nil && parsed != nil {
			sources = parsed
		}
	}
	searchStatus := map[string]any{}
	if rec.SearchStatus.Valid && rec.SearchStatus.String != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(rec.SearchStatus.String), &parsed) == nil && parsed != nil {
			searchStatus = parsed
		}
	}
	generatedAt := rec.GeneratedAt
	if generatedFrom.Valid {
		generatedAt = generatedFrom
	}
	ms := unixMilliOr(generatedAt)
	rawText := any(nil)
	if !dropRawText && rec.RawText.Valid {
		rawText = rec.RawText.String
	}
	source := rec.Source
	if source == "" {
		source = "ai"
	}
	return map[string]any{
		"region":        rec.Region,
		"summary":       summary,
		"priorities":    priorities,
		"mode":          rec.Mode,
		"rawText":       rawText,
		"sources":       sources,
		"searchStatus":  searchStatus,
		"generatedAt":   ms,
		"stale":         ms > 0 && time.Now().UnixMilli()-ms > STALE_MS,
		"status":        status,
		"version":       rec.Version,
		"source":        source,
		"mentorComment": nullOrString(rec.MentorComment),
		"changeReason":  nullOrString(rec.ChangeReason),
		"approvedBy":    nullOrString(rec.ApprovedBy),
		"approvedAt":    nullOrString(rec.ApprovedAt),
	}
}

// saveRoadmap — порт saveRoadmap: упсерт roadmaps в mentor_review,
// архивирование прежней approved-версии.
func (a *app) saveRoadmap(userID string, d roadmapDraft) (map[string]any, error) {
	priorities := normalizePrioritiesAll(d.Priorities)
	prioritiesJSON, _ := json.Marshal(priorities)
	sourcesJSON, _ := json.Marshal(nonNil(d.Sources))
	searchStatus := d.SearchStatus
	if searchStatus == nil {
		searchStatus = map[string]any{}
	}
	searchStatusJSON, _ := json.Marshal(searchStatus)
	changeReason := d.ChangeReason
	if changeReason == "" {
		changeReason = "ИИ обновил предложение по диагностике и прогрессу"
	}

	var currentStatus string
	var currentVersion int
	var curRegion, curSummary, curMode, curSource sql.NullString
	var curPriorities, curSources, curSearchStatus, curMentorComment, curApprovedBy, curApprovedAt sql.NullString
	var discard1, discard2, discard3 sql.NullString
	err := a.db.QueryRow("SELECT "+roadmapColumns+" FROM roadmaps WHERE user_id = ?", userID).
		Scan(&curRegion, &curSummary, &curPriorities, &curMode, &discard1, &curSources, &curSearchStatus, &discard2,
			&currentStatus, &currentVersion, &curSource, &curMentorComment, &discard3, &curApprovedBy, &curApprovedAt)
	if err == nil && currentStatus == "approved" {
		_ = a.archiveApproved(userID, roadmapRecord{
			Region: curRegion.String, Summary: curSummary.String, Priorities: curPriorities, Mode: curMode.String,
			Sources: curSources, SearchStatus: curSearchStatus, Version: currentVersion, Source: curSource.String,
			MentorComment: curMentorComment, ApprovedBy: curApprovedBy, ApprovedAt: curApprovedAt,
		})
	}

	var rawText any
	if d.RawText != "" {
		rawText = d.RawText
	}
	_, err = a.db.Exec(
		`INSERT INTO roadmaps (user_id, region, summary, priorities, mode, raw_text, sources, search_status, generated_at, status, source, change_reason, updated_at)
		 VALUES (?,?,?,?,?,?,?,?,CURRENT_TIMESTAMP,'mentor_review','ai',?,CURRENT_TIMESTAMP)
		 ON CONFLICT (user_id) DO UPDATE SET region=excluded.region, summary=excluded.summary, priorities=excluded.priorities,
		   mode=excluded.mode, raw_text=excluded.raw_text, sources=excluded.sources, search_status=excluded.search_status,
		   generated_at=CURRENT_TIMESTAMP, status='mentor_review', source='ai', change_reason=excluded.change_reason,
		   mentor_comment=NULL, updated_by=NULL, approved_by=NULL, approved_at=NULL, updated_at=CURRENT_TIMESTAMP`,
		userID, d.Region, d.Summary, string(prioritiesJSON), d.Mode, rawText, string(sourcesJSON), string(searchStatusJSON), changeReason)
	if err != nil {
		return nil, err
	}
	return a.getStoredRoadmap(userID)
}

// normalizePrioritiesAll — повторная нормализация уже нормализованных данных
// (идентичность, как двойной normalizePriorities в Node).
func normalizePrioritiesAll(prios []rmPriority) []rmPriority {
	out := make([]rmPriority, 0, len(prios))
	for _, p := range prios {
		events := make([]rmEvent, 0, len(p.Events))
		for i, e := range p.Events {
			if i >= 5 {
				break
			}
			e.Title = trimCut(e.Title, 240)
			e.Date = trimCut(e.Date, 80)
			e.URL = safeURL(e.URL)
			e.Source = trimCut(e.Source, 160)
			e.Description = trimCut(e.Description, 1000)
			if e.Title != "" {
				events = append(events, e)
			}
		}
		if p.Competency == "" || competencyByID(p.Competency) == nil {
			continue
		}
		out = append(out, rmPriority{Competency: p.Competency, Score: p.Score, Events: events})
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (a *app) archiveApproved(userID string, rec roadmapRecord) error {
	version := rec.Version
	if version < 1 {
		version = 1
	}
	var approvedAt any
	if rec.ApprovedAt.Valid {
		approvedAt = rec.ApprovedAt.String
	}
	_, err := a.db.Exec(
		`INSERT INTO roadmap_versions (user_id,version,region,summary,priorities,mode,sources,search_status,source,mentor_comment,approved_by,approved_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,COALESCE(?,CURRENT_TIMESTAMP))
		 ON CONFLICT (user_id,version) DO NOTHING`,
		userID, version, rec.Region, rec.Summary, emptyJSONIfNull(rec.Priorities, "[]"), rec.Mode,
		emptyJSONIfNull(rec.Sources, "[]"), emptyJSONIfNull(rec.SearchStatus, "{}"), orDefault(rec.Source, "mentor"),
		nullOrString(rec.MentorComment), nullOrString(rec.ApprovedBy), approvedAt)
	return err
}

func emptyJSONIfNull(v sql.NullString, empty string) any {
	if v.Valid && v.String != "" {
		return v.String
	}
	return empty
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// getStoredRoadmap — порт: если текущая версия не approved, отдаём последнюю
// approved из roadmap_versions + proposal (текущая) + proposalStatus.
func (a *app) getStoredRoadmap(userID string) (map[string]any, error) {
	rec, err := scanRoadmapRecord(a.db.QueryRow("SELECT "+roadmapColumns+" FROM roadmaps WHERE user_id = ?", userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	current := mapRoadmapRecord(rec, "", sql.NullString{}, false)
	if current["status"] == "approved" {
		return current, nil
	}
	var vRegion, vSummary, vMode, vSource sql.NullString
	var vPriorities, vSources, vSearchStatus, vMentorComment, vApprovedBy, vApprovedAt, vCreatedAt sql.NullString
	var vVersion int
	err = a.db.QueryRow(
		`SELECT region, summary, priorities, mode, sources, search_status, source, mentor_comment, approved_by, approved_at, version, created_at
		 FROM roadmap_versions WHERE user_id = ? ORDER BY version DESC LIMIT 1`, userID).
		Scan(&vRegion, &vSummary, &vPriorities, &vMode, &vSources, &vSearchStatus, &vSource, &vMentorComment, &vApprovedBy, &vApprovedAt, &vVersion, &vCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return current, nil
	}
	if err != nil {
		return nil, err
	}
	vRec := roadmapRecord{
		Region: vRegion.String, Summary: vSummary.String, Priorities: vPriorities, Mode: vMode.String,
		Sources: vSources, SearchStatus: vSearchStatus, Version: vVersion, Source: vSource.String,
		MentorComment: vMentorComment, ApprovedBy: vApprovedBy, ApprovedAt: vApprovedAt,
	}
	approved := mapRoadmapRecord(&vRec, "approved", vCreatedAt, true)
	out := map[string]any{}
	for k, v := range approved {
		out[k] = v
	}
	out["proposal"] = current
	out["proposalStatus"] = current["status"]
	return out, nil
}

// eventHash — sha256(название|регион|дата), дедупликация каталога мероприятий.
func eventHash(title, region, date string) string {
	norm := strings.ToLower(strings.TrimSpace(title) + "|" + strings.TrimSpace(region) + "|" + strings.TrimSpace(date))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}
