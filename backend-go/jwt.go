package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const tokenTTL = 30 * 24 * time.Hour

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// signToken выпускает HS256-токен, совместимый с jsonwebtoken (Node):
// заголовок {"alg":"HS256","typ":"JWT"}, полезная нагрузка {"uid":...,"iat":...,"exp":...}.
// Токен, выпущенный Go, принимается Node, и наоборот.
func signToken(uid, secret string) string {
	header, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	now := time.Now()
	payload, _ := json.Marshal(struct {
		UID string `json:"uid"`
		IAT int64  `json:"iat"`
		EXP int64  `json:"exp"`
	}{UID: uid, IAT: now.Unix(), EXP: now.Add(tokenTTL).Unix()})
	signing := b64url(header) + "." + b64url(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signing))
	return signing + "." + b64url(mac.Sum(nil))
}

func parseToken(token, secret string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return "", errors.New("bad signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("malformed payload")
	}
	var claims struct {
		UID string `json:"uid"`
		EXP int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.UID == "" {
		return "", errors.New("malformed claims")
	}
	if claims.EXP != 0 && claims.EXP < time.Now().Unix() {
		return "", errors.New("token expired")
	}
	return claims.UID, nil
}
