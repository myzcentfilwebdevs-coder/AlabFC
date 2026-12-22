package utils

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

type JWTClaims struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	RoleID   int    `json:"role_id"`
	Iat      int64  `json:"iat"`
	Exp      int64  `json:"exp"`
}

const defaultJWTTTLHours = 168 // 7 days

var (
	jwtSecretOnce       sync.Once
	ephemeralJWTSecret  []byte
	jwtWarnOnce         sync.Once
	revokedTokensMu     sync.RWMutex
	revokedTokensBefore = make(map[int]int64)
)

func ValidatePasswordStrength(password string) error {
	if len(password) < 8 {
		return errors.New("Password must be at least 8 characters long")
	}
	if len(password) > 128 {
		return errors.New("Password must be at most 128 characters long")
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if unicode.IsLetter(r) {
			hasLetter = true
		} else if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return errors.New("Password must include at least one letter and one number")
	}
	return nil
}

func RevokeUserTokensBefore(userID int) {
	if userID <= 0 {
		return
	}
	revokedTokensMu.Lock()
	revokedTokensBefore[userID] = time.Now().UTC().Unix()
	revokedTokensMu.Unlock()
}

func IsTokenRevoked(userID int, iat int64) bool {
	if userID <= 0 {
		return false
	}
	revokedTokensMu.RLock()
	cutoff, ok := revokedTokensBefore[userID]
	revokedTokensMu.RUnlock()
	return ok && iat < cutoff
}

func getJWTTTL() time.Duration {
	raw := strings.Trim(strings.TrimSpace(os.Getenv("JWT_TTL_HOURS")), "'\"")
	if raw != "" {
		if hrs, err := strconv.Atoi(raw); err == nil && hrs > 0 && hrs <= 24*90 {
			return time.Duration(hrs) * time.Hour
		}
	}
	return time.Duration(defaultJWTTTLHours) * time.Hour
}

func HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

func CheckPasswordHash(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func getJWTSecret() []byte {
	secret := strings.Trim(strings.TrimSpace(os.Getenv("JWT_SECRET")), "'\"")
	if secret != "" {
		return []byte(secret)
	}
	master := strings.Trim(strings.TrimSpace(os.Getenv("ALAB_MASTER_KEY")), "'\"")
	if master != "" {
		jwtWarnOnce.Do(func() {
			log.Printf("[SECURITY WARNING] JWT_SECRET is not set; falling back to ALAB_MASTER_KEY. Set a dedicated JWT_SECRET in your environment variables.")
		})
		return []byte(master)
	}
	jwtSecretOnce.Do(func() {
		buf := make([]byte, 32)
		_, _ = rand.Read(buf)
		ephemeralJWTSecret = []byte(hex.EncodeToString(buf))
		log.Printf("[SECURITY WARNING] Neither JWT_SECRET nor ALAB_MASTER_KEY is set! Using an ephemeral random JWT signing key (tokens will invalidate on restart).")
	})
	return ephemeralJWTSecret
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

	now := time.Now().UTC()
	claims := JWTClaims{
		UserID:   userID,
		Username: username,
		Email:    email,
		RoleID:   roleID,
		Iat:      now.Unix(),
		Exp:      now.Add(getJWTTTL()).Unix(),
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

	nowUnix := time.Now().UTC().Unix()
	if claims.Exp <= 0 || nowUnix > claims.Exp {
		return nil, errors.New("token has expired; please login again")
	}
	if IsTokenRevoked(claims.UserID, claims.Iat) {
		return nil, errors.New("token has been revoked; please login again")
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
