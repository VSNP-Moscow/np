package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Competency — строки справочника COMPETENCIES из db.js (Node).
type Competency struct {
	ID    string
	Icon  string
	Label string
}

var COMPETENCIES = []Competency{
	{ID: "subject", Icon: "📚", Label: "Предметные"},
	{ID: "pedagogy", Icon: "🧠", Label: "Психолого-педагогическое"},
	{ID: "method", Icon: "📋", Label: "Методическое"},
	{ID: "digital", Icon: "💻", Label: "Цифровое / ИКТ"},
	{ID: "communication", Icon: "🗣️", Label: "Коммуникативное"},
	{ID: "personal", Icon: "⭐", Label: "Личностное"},
}

func competencyByID(id string) *Competency {
	for i := range COMPETENCIES {
		if COMPETENCIES[i].ID == id {
			return &COMPETENCIES[i]
		}
	}
	return nil
}

// DIALOG_ITEMS — вопросы стартовой диагностики (нужны для /ai/chat GET:
// diagnosticProgress возвращает компетенцию текущего вопроса).
type dialogItem struct {
	ID  string
	Key string
}

var DIALOG_ITEMS = []dialogItem{
	{"subject", "subject_science"},
	{"subject", "subject_gaps"},
	{"subject", "subject_links"},
	{"pedagogy", "pedagogy_climate"},
	{"pedagogy", "pedagogy_motivation"},
	{"pedagogy", "pedagogy_age"},
	{"method", "method_program"},
	{"method", "method_lesson"},
	{"method", "method_reflection"},
	{"digital", "digital_resources"},
	{"digital", "digital_interactive"},
	{"digital", "digital_data"},
	{"communication", "communication_parent"},
	{"communication", "communication_conflict"},
	{"communication", "communication_team"},
	{"personal", "personal_reflection"},
	{"personal", "personal_community"},
	{"personal", "personal_portfolio"},
}

// SYS_PROMPT совпадает с патчённой версией Node: запрещает эхом повторять
// прежние canned-ответы и выводить разбор дефицитов без запроса.
const SYS_PROMPT = "Ты — цифровой ассистент пары «педагог + наставник» в системе «НавигаторПедагога». Отвечай прежде всего на последнее сообщение пользователя. Используй диагностику и дорожную карту как справку, когда они помогают ответить на вопрос; не подменяй вопрос анализом баллов. Предлагай конкретные шаги и не утверждай, что сам изменил рабочий план: ИИ создаёт предложение, наставник редактирует и публикует версию. Отвечай на русском, конкретно, без длинных вступлений. Не изобретай мероприятия и ссылки. Не повторяй дословно прежние ответы и не выводи разбор дефицитов, если пользователь прямо не попросил проанализировать его диагностику."

// CANNED_REPLY_PREFIXES — префиксы готовых ответов офлайн-справочника.
// В Node (патч routes/ai.js) они отфильтровываются из истории, которую видит
// модель, — иначе она повторяет их вместо ответа на новый вопрос.
var CANNED_REPLY_PREFIXES = []string{
	"🔍 Анализ дефицитов:",
	"Подсказка из встроенного справочника",
	"ИИ временно недоступен",
	"Чтобы найти актуальные мероприятия",
}

func isCannedReply(role, text string) bool {
	if role != "ai" {
		return false
	}
	for _, p := range CANNED_REPLY_PREFIXES {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

type QuickAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var QUICK_ACTIONS = []QuickAction{
	{ID: "map", Label: "🗺️ Обновить дорожную карту (поиск в интернете)"},
	{ID: "analyze", Label: "🔍 Анализ дефицитов"},
	{ID: "week", Label: "📅 План на неделю"},
	{ID: "attest", Label: "🎯 Подготовка к аттестации"},
	{ID: "class", Label: "💡 Как работать с классом?"},
}

func quickActionText(id string, u *User) string {
	region := u.Region
	if region == "" {
		region = "моём регионе"
	}
	subject := u.Subject
	if subject == "" {
		subject = "—"
	}
	switch id {
	case "map":
		return fmt.Sprintf("Найди реальные мероприятия для молодых педагогов в регионе %s и обнови мою дорожную карту.", region)
	case "analyze":
		return "Проведи углублённый анализ моих профессиональных дефицитов."
	case "week":
		return fmt.Sprintf("Составь план профессионального развития на эту неделю с учётом предмета (%s).", subject)
	case "attest":
		return "Как мне подготовиться к аттестации? Расскажи пошагово."
	case "class":
		return "Дай конкретные техники управления классом для молодого педагога."
	}
	return ""
}

func firstName(u *User) string {
	parts := strings.Fields(u.FullName)
	if len(parts) == 0 {
		return "коллега"
	}
	return parts[0]
}

type compScore struct {
	Comp  Competency
	Score float64
}

func weakestFirst(scores map[string]float64) []compScore {
	out := make([]compScore, 0, len(COMPETENCIES))
	for _, c := range COMPETENCIES {
		s := scores[c.ID]
		if s == 0 {
			s = 3
		}
		out = append(out, compScore{Comp: c, Score: s})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score < out[j].Score })
	return out
}

func weakestComp(scores map[string]float64) compScore {
	return weakestFirst(scores)[0]
}

func adviceFor(id string) string {
	switch id {
	case "subject":
		return "обновите знания на курсах ПК, ведите дневник сложных вопросов учеников."
	case "pedagogy":
		return "внедрите чёткие правила урока с первой минуты, используйте «выходной билет» в конце."
	case "method":
		return "начните с шаблона рабочей программы наставника, адаптируйте постепенно."
	case "digital":
		return "выделяйте 20 минут в неделю на один новый инструмент МЭШ/ЭОР."
	case "communication":
		return "готовьте краткий скрипт перед сложным разговором."
	case "personal":
		return "выберите один конкурс или сообщество на квартал."
	}
	return "поговорите с наставником о конкретных шагах."
}

var (
	reLocalMap     = regexp.MustCompile(`карт|маршрут|roadmap|мероприят`)
	reLocalDeficit = regexp.MustCompile(`дефицит|анализ|слаб`)
	reLocalWeek    = regexp.MustCompile(`недел|план на`)
	reLocalAttest  = regexp.MustCompile(`аттестац`)
	reLocalClass   = regexp.MustCompile(`класс|дисциплин`)
	reLocalParent  = regexp.MustCompile(`родител`)
	reLocalGreet   = regexp.MustCompile(`привет|здравств`)
	reWantsSearch  = regexp.MustCompile(`(?i)веб[ -]?поиск|в интернете|поищи|найди|ссылк[ауи]|официальн[а-яё]*\s+сайт|web search|search the web|find the official`)
	reNeedsProfile = regexp.MustCompile(`(?i)\broadmap\b|карт[ауые]|маршрут|диагностик|дефицит|компетенц|прогресс|балл|мои\s+результат`)
)

// localAnswer — порт офлайн-справочника Node (mentor.js).
func localAnswer(u *User, text string) string {
	t := strings.ToLower(text)
	has := u.HasScores()
	if reLocalMap.MatchString(t) {
		return "Чтобы найти актуальные мероприятия в вашем регионе и обновить карту, используйте кнопку «Обновить дорожную карту» — я поищу в интернете."
	}
	if reLocalDeficit.MatchString(t) {
		if !has {
			return "Диагностика ещё не пройдена — пройдите её, чтобы я мог точно определить дефициты."
		}
		var b strings.Builder
		b.WriteString("🔍 Анализ дефицитов:\n")
		scores := u.Scores()
		for _, c := range COMPETENCIES {
			s := scores[c.ID]
			if s > 0 && s <= 3 {
				fmt.Fprintf(&b, "%s %s (%.1f/5) → %s\n", c.Icon, c.Label, s, adviceFor(c.ID))
			}
		}
		return strings.TrimRight(b.String(), "\n")
	}
	if reLocalWeek.MatchString(t) {
		var w *compScore
		if has {
			cs := weakestComp(u.Scores())
			w = &cs
		}
		out := "📅 План на неделю:\nПн–Вт: практика по предмету.\nСр: наблюдение открытого урока.\nЧт: разговор с наставником.\nПт: рефлексия в «Заметках»."
		if w != nil {
			out += fmt.Sprintf("\nОсобое внимание — %s: %s", w.Comp.Label, adviceFor(w.Comp.ID))
		}
		return out
	}
	if reLocalAttest.MatchString(t) {
		return "🎯 Портфолио, самоанализ по 6 компетенциям, открытый урок, документы за 2 месяца, репетиция защиты с наставником."
	}
	if reLocalClass.MatchString(t) {
		return "💡 Правило первой минуты, проксимити-контроль, «выходной билет», невербальные сигналы, конкретная похвала сразу."
	}
	if reLocalParent.MatchString(t) {
		return "🗣️ Начинайте с позитива, формулируйте через поведение, предлагайте конкретный план, фиксируйте письменно."
	}
	if reLocalGreet.MatchString(t) {
		return fmt.Sprintf("Здравствуйте, %s! Чем могу помочь?", firstName(u))
	}
	if !has {
		return "Пока не вижу результатов диагностики — пройдите её, и я смогу давать советы точнее."
	}
	w := weakestComp(u.Scores())
	return fmt.Sprintf("Судя по карте, точка роста — %s %s (%.1f/5). Расскажите подробнее о ситуации, либо выберите быстрое действие ниже.", w.Comp.Icon, w.Comp.Label, w.Score)
}

// assistantReply — порт mentor.js: живой ответ Tooken с контекстом профиля,
// веб-поиск по явному запросу и офлайн-справочник как последний резерв.
func assistantReply(ctx context.Context, a *app, u *User, text string, history []ChatMessage) string {
	if a.tooken.available() {
		wantsSearch := reWantsSearch.MatchString(text)
		tryLive := func() (string, bool) {
			if wantsSearch {
				res, err := a.tooken.Search(ctx, "Ты — ИИ-наставник педагогов. Найди ответ по открытым источникам, ответь по-русски и укажи ссылки.",
					[]ChatMessage{{Role: "user", Content: text}}, 700, 0)
				if err != nil {
					return "", false
				}
				if len(res.Sources) > 0 {
					top := res.Sources
					if len(top) > 5 {
						top = top[:5]
					}
					return res.Text + "\n\nИсточники:\n" + strings.Join(top, "\n"), true
				}
				return res.Text, true
			}
			var ctxInfo strings.Builder
			if reNeedsProfile.MatchString(text) {
				ctxInfo.WriteString("\nСправка: предмет — " + u.Subject + "; регион — " + u.Region + "; диагностика — ")
				scores := u.Scores()
				positive := map[string]float64{}
				for k, v := range scores {
					if v > 0 {
						positive[k] = v
					}
				}
				if len(positive) > 0 {
					if b, err := json.Marshal(positive); err == nil {
						ctxInfo.Write(b)
					}
				} else {
					ctxInfo.WriteString("не пройдена")
				}
				ctxInfo.WriteString(".")
				var status, summary string
				var version int
				var prioritiesJSON sql.NullString
				err := a.db.QueryRow("SELECT status, version, summary, priorities FROM roadmaps WHERE user_id = ?", u.ID).
					Scan(&status, &version, &summary, &prioritiesJSON)
				if err == nil {
					ctxInfo.WriteString(fmt.Sprintf(" План: %s, версия %d. %s Приоритеты: ", status, version, summary))
					if prioritiesJSON.Valid && prioritiesJSON.String != "" {
						var parsed any
						if json.Unmarshal([]byte(prioritiesJSON.String), &parsed) == nil {
							if b, err := json.Marshal(parsed); err == nil {
								ctxInfo.WriteString(cutRunes(string(b), 1800))
							}
						}
					} else {
						ctxInfo.WriteString("[]")
					}
					ctxInfo.WriteString(".")
				}
			}
			msgs := history
			if len(msgs) > 8 {
				msgs = msgs[len(msgs)-8:]
			}
			all := make([]ChatMessage, 0, len(msgs)+1)
			for _, m := range msgs {
				role := "user"
				if m.Role == "assistant" {
					role = "assistant"
				}
				all = append(all, ChatMessage{Role: role, Content: m.Content})
			}
			all = append(all, ChatMessage{Role: "user", Content: text})
			reply, err := a.tooken.Chat(ctx, SYS_PROMPT+ctxInfo.String(), all, 900)
			if err != nil {
				return "", false
			}
			return reply, true
		}
		if reply, ok := tryLive(); ok {
			return reply
		}
		if wantsSearch {
			return "Сейчас не удалось выполнить веб-поиск. Попробуйте ещё раз немного позже."
		}
		return "ИИ временно недоступен. Пока — подсказка из встроенного справочника:\n\n" + localAnswer(u, text)
	}
	return "Подсказка из встроенного справочника:\n\n" + localAnswer(u, text)
}

// cutRunes — аналог String.prototype.slice(0, n) для текста JSON-справки.
func cutRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
