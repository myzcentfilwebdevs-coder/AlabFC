package utils

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type JWTClaims struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	RoleID   int    `json:"role_id"`
	Iat      int64  `json:"iat"`
}

func HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

func CheckPasswordHash(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func getJWTSecret() []byte {
	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("ALAB_MASTER_KEY"))
	}
	if secret == "" {
		secret = "alab-fc-default-jwt-secret-key"
	}
	return []byte(secret)
}

func GenerateJWT(userID int, username, email string, roleID int) (string, error) {
	header := map[string]string{
		"alg": "HS256",
		"typ": "JWT",
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}

	claims := JWTClaims{
		UserID:   userID,
		Username: username,
		Email:    email,
		RoleID:   roleID,
		Iat:      time.Now().UTC().Unix(),
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)
	unsigned := headerB64 + "." + claimsB64

	mac := hmac.New(sha256.New, getJWTSecret())
	mac.Write([]byte(unsigned))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return unsigned + "." + sigB64, nil
}

func ParseJWT(tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT token")
	}

	unsigned := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, getJWTSecret())
	mac.Write([]byte(unsigned))
	expectedSig := mac.Sum(nil)

	actualSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(actualSig, expectedSig) {
		return nil, errors.New("invalid token signature")
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("invalid token payload")
	}

	var claims JWTClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, errors.New("failed to parse token claims")
	}

	return &claims, nil
}


func GenerateRosterConsentToken(rosterID, parentUserID int, action string) string {
	act := strings.ToLower(strings.TrimSpace(action))
	if act != "approve" && act != "decline" {
		act = "approve"
	}
	exp := time.Now().Add(30 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%d:%d:%s:%d", rosterID, parentUserID, act, exp)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))

	mac := hmac.New(sha256.New, getJWTSecret())
	mac.Write([]byte("roster-consent:" + encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig
}

func ParseRosterConsentToken(token string) (int, int, string, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return 0, 0, "", errors.New("invalid consent token")
	}

	mac := hmac.New(sha256.New, getJWTSecret())
	mac.Write([]byte("roster-consent:" + parts[0]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return 0, 0, "", errors.New("invalid consent token signature")
	}

	rawBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, 0, "", errors.New("malformed consent token")
	}

	fields := strings.Split(string(rawBytes), ":")
	if len(fields) != 4 {
		return 0, 0, "", errors.New("invalid consent payload")
	}

	rosterID, err := strconv.Atoi(fields[0])
	if err != nil || rosterID <= 0 {
		return 0, 0, "", errors.New("invalid roster_id in token")
	}
	parentUserID, err := strconv.Atoi(fields[1])
	if err != nil || parentUserID <= 0 {
		return 0, 0, "", errors.New("invalid parent_user_id in token")
	}
	action := fields[2]
	if action != "approve" && action != "decline" {
		return 0, 0, "", errors.New("invalid action in token")
	}
	exp, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return 0, 0, "", errors.New("consent link has expired")
	}

	return rosterID, parentUserID, action, nil
}
