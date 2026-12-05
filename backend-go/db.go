package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// openDB открывает общий с Node файл SQLite. WAL и busy_timeout позволяют
// двум процессам (Node и Go) работать с базой одновременно на время миграции.
func openDB(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite плохо переносит параллельные писатели: одно соединение,
	// как DatabaseSync в Node.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(chatFilesSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize chat file storage: %w", err)
	}
	return db, nil
}

// User — колонки users, нужные mapUser и ИИ-логике. Аватар не читаем:
// достаточно факта его наличия (hasAvatar), как в requireAuth у Node.
type User struct {
	ID              string
	FullName        string
	Email           string
	Role            string
	PasswordHash    string
	Subject         string
	School          string
	Region          string
	YearsExperience int
	CurrentStage    int
	MentorID        sql.NullString
	MentorStatus    sql.NullString
	ApprovedByAdmin int
	ScoresJSON      string
	AvatarColor     string
	EmailVerified   int
	OrganizationID  sql.NullString
	HasAvatar       bool
	AvatarUpdatedAt sql.NullString
	Coins           int
	XP              int
	CreatedAt       sql.NullString
}

const userColumns = `id, full_name, email, role, password_hash, COALESCE(subject,''), COALESCE(school,''), COALESCE(region,''),
	COALESCE(years_experience,0), COALESCE(current_stage,1), mentor_id, mentor_status, COALESCE(approved_by_admin,0), scores,
	COALESCE(avatar_color,'purple'), COALESCE(email_verified,1), organization_id,
	CASE WHEN COALESCE(avatar_mime,'') <> '' AND avatar_bytes IS NOT NULL THEN 1 ELSE 0 END,
	avatar_updated_at, COALESCE(coins,0), COALESCE(xp,0), created_at`

type scanner interface{ Scan(dest ...any) error }

func scanUser(sc scanner) (*User, error) {
	u := &User{}
	err := sc.Scan(&u.ID, &u.FullName, &u.Email, &u.Role, &u.PasswordHash, &u.Subject, &u.School, &u.Region,
		&u.YearsExperience, &u.CurrentStage, &u.MentorID, &u.MentorStatus, &u.ApprovedByAdmin, &u.ScoresJSON,
		&u.AvatarColor, &u.EmailVerified, &u.OrganizationID, &u.HasAvatar,
		&u.AvatarUpdatedAt, &u.Coins, &u.XP, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func loadUserByID(db *sql.DB, id string) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userColumns+" FROM users WHERE id = ?", id))
}

func loadUserByEmail(db *sql.DB, email string) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userColumns+" FROM users WHERE lower(email) = lower(?)", email))
}

func (u *User) Scores() map[string]float64 {
	out := map[string]float64{}
	if u.ScoresJSON != "" {
		_ = json.Unmarshal([]byte(u.ScoresJSON), &out)
	}
	return out
}

func (u *User) HasScores() bool {
	for _, v := range u.Scores() {
		if v > 0 {
			return true
		}
	}
	return false
}

// Public — точный аналог mapUser из Node (db.js): те же ключи и типы,
// что возвращает SQLite-режим Node (даты — строками, scores — объект).
func (u *User) Public() map[string]any {
	return map[string]any{
		"id":              u.ID,
		"fullName":        u.FullName,
		"email":           u.Email,
		"role":            u.Role,
		"subject":         u.Subject,
		"school":          u.School,
		"region":          u.Region,
		"yearsExperience": u.YearsExperience,
		"currentStage":    u.CurrentStage,
		"mentorId":        nullOrString(u.MentorID),
		"mentorStatus":    nullOrString(u.MentorStatus),
		"approvedByAdmin": u.ApprovedByAdmin != 0,
		"scores":          u.Scores(),
		"avatarColor":     u.AvatarColor,
		"emailVerified":   u.EmailVerified != 0,
		"organizationId":  nullOrString(u.OrganizationID),
		"hasAvatar":       u.HasAvatar,
		"avatarUpdatedAt": nullOrString(u.AvatarUpdatedAt),
		"coins":           u.Coins,
		"xp":              u.XP,
		"createdAt":       nullOrString(u.CreatedAt),
	}
}

func nullOrString(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}

// parseSQLiteTime разбирает CURRENT_TIMESTAMP SQLite («2006-01-02 15:04:05», UTC)
// и RFC3339. Node разбирает эти же значения new Date(...) в TZ сервера (UTC на VPS).
func parseSQLiteTime(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05.999", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("unparsed timestamp " + v)
}

// unixMilliOr — эквивалент row.date.getTime() из mapRoadmap; при неудаче
// парсинга Node оставил бы NaN, мы — 0 (клиент показывает дату обновления).
func unixMilliOr(v sql.NullString) int64 {
	if !v.Valid {
		return 0
	}
	if t, err := parseSQLiteTime(v.String); err == nil {
		return t.UnixMilli()
	}
	return 0
}
