package handlers

import (
	"crypto/subtle"
	"log"
	"net/mail"
	"os"
	"strings"
	"sync"
	"time"

	"alabapi/database"
	"alabapi/models"
	"alabapi/utils"

	"github.com/gofiber/fiber/v2"
)

const pendingRegistrationTTL = 24 * time.Hour

type PendingRegistration struct {
	Username      string
	Email         string
	PasswordHash  string
	RoleID        int
	StatusID      int
	FirstName     string
	MiddleName    string
	LastName      string
	Birthdate     *string
	GenderID      *int
	PhoneNumber   string
	Address       string
	AvatarURL     string
	Secret        string
	EmailToken    string
	EmailVerified bool
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

var (
	pendingMu            sync.RWMutex
	pendingRegistrations = make(map[string]*PendingRegistration)
	pendingByToken       = make(map[string]*PendingRegistration)
)

func pendingFromRecord(rec models.PendingRegistrationRecord) *PendingRegistration {
	return &PendingRegistration{
		Username:      rec.Username,
		Email:         rec.Email,
		PasswordHash:  rec.PasswordHash,
		RoleID:        rec.RoleID,
		StatusID:      rec.StatusID,
		FirstName:     rec.FirstName,
		MiddleName:    rec.MiddleName,
		LastName:      rec.LastName,
		Birthdate:     rec.Birthdate,
		GenderID:      rec.GenderID,
		PhoneNumber:   rec.PhoneNumber,
		Address:       rec.Address,
		AvatarURL:     rec.AvatarURL,
		Secret:        rec.TotpSecret,
		EmailToken:    rec.EmailToken,
		EmailVerified: rec.EmailVerified,
		ExpiresAt:     rec.ExpiresAt,
		CreatedAt:     rec.CreatedAt,
	}
}

func savePendingRegistration(p *PendingRegistration) {
	now := time.Now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = now.Add(pendingRegistrationTTL)
	}

	if dbHasTable("pending_registrations") {
		db := database.Get()
		_ = db.Where("LOWER(username) = LOWER(?) OR LOWER(email) = LOWER(?) OR expires_at < ?", p.Username, p.Email, now).
			Delete(&models.PendingRegistrationRecord{}).Error

		rec := models.PendingRegistrationRecord{
			Username:      p.Username,
			Email:         p.Email,
			PasswordHash:  p.PasswordHash,
			RoleID:        p.RoleID,
			StatusID:      p.StatusID,
			FirstName:     p.FirstName,
			MiddleName:    p.MiddleName,
			LastName:      p.LastName,
			Birthdate:     p.Birthdate,
			GenderID:      p.GenderID,
			PhoneNumber:   p.PhoneNumber,
			Address:       p.Address,
			AvatarURL:     p.AvatarURL,
			TotpSecret:    p.Secret,
			EmailToken:    p.EmailToken,
			EmailVerified: p.EmailVerified,
			ExpiresAt:     p.ExpiresAt,
			CreatedAt:     p.CreatedAt,
		}
		if err := db.Create(&rec).Error; err == nil {
			return
		} else {
			log.Printf("[AUTH] pending_registrations DB save failed, falling back to memory: %v", err)
		}
	}

	pendingMu.Lock()
	pendingRegistrations[strings.ToLower(p.Username)] = p
	pendingRegistrations[strings.ToLower(p.Email)] = p
	pendingByToken[p.EmailToken] = p
	pendingMu.Unlock()
}

func findPendingRegistrationByKey(rawKey string) (*PendingRegistration, bool) {
	key := strings.ToLower(strings.TrimSpace(rawKey))
	if key == "" {
		return nil, false
	}
	now := time.Now()

	if dbHasTable("pending_registrations") {
		var rec models.PendingRegistrationRecord
		err := database.Get().
			Where("(LOWER(username) = ? OR LOWER(email) = ?) AND expires_at > ?", key, key, now).
			Order("pending_id DESC").
			First(&rec).Error
		if err == nil {
			return pendingFromRecord(rec), true
		}
	}

	pendingMu.RLock()
	p, ok := pendingRegistrations[key]
	pendingMu.RUnlock()
	if !ok || p == nil {
		return nil, false
	}
	if !p.ExpiresAt.IsZero() && now.After(p.ExpiresAt) {
		deletePendingRegistration(p)
		return nil, false
	}
	copyP := *p
	return &copyP, true
}

func markPendingEmailVerifiedByToken(token string) (*PendingRegistration, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, false
	}
	now := time.Now()

	if dbHasTable("pending_registrations") {
		db := database.Get()
		var rec models.PendingRegistrationRecord
		if err := db.Where("email_token = ? AND expires_at > ?", token, now).First(&rec).Error; err == nil {
			rec.EmailVerified = true
			_ = db.Model(&rec).Update("email_verified", true).Error
			return pendingFromRecord(rec), true
		}
	}

	pendingMu.Lock()
	defer pendingMu.Unlock()
	p, ok := pendingByToken[token]
	if !ok || p == nil {
		return nil, false
	}
	if !p.ExpiresAt.IsZero() && now.After(p.ExpiresAt) {
		delete(pendingRegistrations, strings.ToLower(p.Username))
		delete(pendingRegistrations, strings.ToLower(p.Email))
		delete(pendingByToken, p.EmailToken)
		return nil, false
	}
	p.EmailVerified = true
	copyP := *p
	return &copyP, true
}

func deletePendingRegistration(p *PendingRegistration) {
	if p == nil {
		return
	}
	if dbHasTable("pending_registrations") {
		_ = database.Get().
			Where("LOWER(username) = LOWER(?) OR LOWER(email) = LOWER(?) OR email_token = ?", p.Username, p.Email, p.EmailToken).
			Delete(&models.PendingRegistrationRecord{}).Error
	}

	pendingMu.Lock()
	delete(pendingRegistrations, strings.ToLower(p.Username))
	delete(pendingRegistrations, strings.ToLower(p.Email))
	if p.EmailToken != "" {
		delete(pendingByToken, p.EmailToken)
	}
	pendingMu.Unlock()
}

func getRefSeqnumByName(details string) *int {
	details = strings.TrimSpace(details)
	if details == "" {
		return nil
	}

	var ref models.GenericReference
	if err := database.Get().Where("LOWER(details) = LOWER(?)", details).First(&ref).Error; err != nil {
		return nil
	}
	return &ref.Seqnum
}

func getUserTOTPSecret(userID int) string {
	var otp models.OTPVerification
	err := database.Get().
		Where("user_id = ? AND otp_code = ?", userID, "TOTP").
		Order("otp_id DESC").
		First(&otp).Error
	if err != nil {
		return ""
	}
	return otp.Purpose
}

func resolveAppBaseURL(c *fiber.Ctx) string {
	base := strings.Trim(strings.TrimSpace(os.Getenv("APP_BASE_URL")), "'\"")
	if base != "" {
		return strings.TrimRight(base, "/")
	}
	return strings.TrimRight(c.BaseURL(), "/")
}

func Register(c *fiber.Ctx) error {
	return registerWithRole(c, "Parent", models.RefRoleParent)
}

func authorizeAdminRegistration(c *fiber.Ctx, bodySecret string) (bool, string) {
	db := database.Get()

	authHeader := strings.TrimSpace(c.Get("Authorization"))
	if authHeader != "" {
		tokenStr := authHeader
		if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
			tokenStr = strings.TrimSpace(authHeader[7:])
		}
		if claims, err := utils.ParseJWT(tokenStr); err == nil {
			var liveUser struct {
				RoleID     int  `gorm:"column:role_id"`
				StatusID   int  `gorm:"column:status_id"`
				IsVerified bool `gorm:"column:is_verified"`
			}
			if err := db.Table("users").
				Select("role_id, status_id, is_verified").
				Where("user_id = ?", claims.UserID).
				First(&liveUser).Error; err == nil &&
				liveUser.RoleID == models.RefRoleAdmin &&
				liveUser.StatusID == models.RefAccountActive &&
				liveUser.IsVerified {
				c.Locals("user_id", claims.UserID)
				c.Locals("role_id", liveUser.RoleID)
				return true, "admin_jwt"
			}
		}
	}

	expectedSecret := strings.Trim(strings.TrimSpace(os.Getenv("ADMIN_REGISTRATION_SECRET")), "'\"")
	if expectedSecret != "" {
		providedSecret := strings.TrimSpace(c.Get("X-Admin-Secret"))
		if providedSecret == "" {
			providedSecret = strings.TrimSpace(bodySecret)
		}
		if providedSecret != "" &&
			len(providedSecret) == len(expectedSecret) &&
			subtle.ConstantTimeCompare([]byte(providedSecret), []byte(expectedSecret)) == 1 {
			return true, "admin_secret"
		}
	}

	var adminCount int64
	db.Model(&models.User{}).Where("role_id = ?", models.RefRoleAdmin).Count(&adminCount)
	if adminCount == 0 {
		return true, "first_admin_bootstrap"
	}

	return false, ""
}

func RegisterAdmin(c *fiber.Ctx) error {
	var secretCheck struct {
		AdminSecret string `json:"admin_secret"`
		Username    string `json:"username"`
		Email       string `json:"email"`
	}
	_ = c.BodyParser(&secretCheck)

	ok, method := authorizeAdminRegistration(c, secretCheck.AdminSecret)
	if !ok {
		RecordAuditLog(c, "register_admin_denied", "user", nil, fiber.Map{
			"username": strings.TrimSpace(secretCheck.Username),
			"email":    strings.ToLower(strings.TrimSpace(secretCheck.Email)),
		})
		return c.Status(403).JSON(fiber.Map{
			"error": "Forbidden: Admin registration requires an active Admin session or a valid admin_secret.",
		})
	}

	RecordAuditLog(c, "register_admin_initiated", "user", nil, fiber.Map{
		"auth_method": method,
		"username":    strings.TrimSpace(secretCheck.Username),
		"email":       strings.ToLower(strings.TrimSpace(secretCheck.Email)),
	})
	return registerWithRole(c, "Admin", models.RefRoleAdmin)
}

func registerWithRole(c *fiber.Ctx, roleName string, defaultRoleID int) error {
	var req struct {
		Username    string  `json:"username"`
		Email       string  `json:"email"`
		Password    string  `json:"password"`
		FirstName   string  `json:"first_name"`
		MiddleName  string  `json:"middle_name"`
		LastName    string  `json:"last_name"`
		Birthdate   *string `json:"birthdate"`
		Gender      string  `json:"gender"`
		PhoneNumber string  `json:"phone_number"`
		Address     string  `json:"address"`
		AvatarURL   string  `json:"avatar_url"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if req.Username == "" || req.Email == "" || req.Password == "" {
		return c.Status(400).JSON(fiber.Map{"error": "username, email, and password are required"})
	}

	if err := utils.ValidatePasswordStrength(req.Password); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	if _, err := mail.ParseAddress(req.Email); err != nil || !strings.Contains(req.Email, ".") {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid email address format"})
	}

	db := database.Get()
	var existingCount int64
	db.Model(&models.User{}).
		Where("LOWER(username) = LOWER(?) OR LOWER(email) = LOWER(?)", req.Username, req.Email).
		Count(&existingCount)
	if existingCount > 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Username or email already exists"})
	}

	roleID := defaultRoleID
	if seq := getRefSeqnumByName(roleName); seq != nil {
		roleID = *seq
	}

	statusID := models.RefAccountActive
	if seq := getRefSeqnumByName("Active"); seq != nil {
		statusID = *seq
	}

	genderID := getRefSeqnumByName(req.Gender)
	if req.Gender != "" && genderID == nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid gender value in genericreference"})
	}

	hashedPassword, err := utils.HashPassword(req.Password)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to hash password"})
	}

	secret, err := utils.GenerateTOTPSecret()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to generate authenticator secret"})
	}

	emailToken, err := utils.GenerateEmailToken()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to generate verification token"})
	}

	verifyLink := resolveAppBaseURL(c) + "/api/auth/verify-email?token=" + emailToken
	if err := utils.SendVerificationEmail(req.Email, req.FirstName, verifyLink); err != nil {
		log.Printf("[AUTH] Email send FAILED to %s: %v", req.Email, err)
		return c.Status(500).JSON(fiber.Map{"error": "Failed to send verification email: " + err.Error()})
	}
	log.Printf("[AUTH] Verification email SENT to %s", req.Email)

	now := time.Now()
	pending := &PendingRegistration{
		Username:      req.Username,
		Email:         req.Email,
		PasswordHash:  hashedPassword,
		RoleID:        roleID,
		StatusID:      statusID,
		FirstName:     strings.TrimSpace(req.FirstName),
		MiddleName:    strings.TrimSpace(req.MiddleName),
		LastName:      strings.TrimSpace(req.LastName),
		Birthdate:     req.Birthdate,
		GenderID:      genderID,
		PhoneNumber:   strings.TrimSpace(req.PhoneNumber),
		Address:       strings.TrimSpace(req.Address),
		AvatarURL:     strings.TrimSpace(req.AvatarURL),
		Secret:        secret,
		EmailToken:    emailToken,
		EmailVerified: false,
		ExpiresAt:     now.Add(pendingRegistrationTTL),
		CreatedAt:     now,
	}

	savePendingRegistration(pending)

	return c.Status(200).JSON(fiber.Map{
		"message":        "Verification email sent. Please open your email and click Verify Account to unlock your QR code.",
		"username":       req.Username,
		"email":          req.Email,
		"email_verified": false,
	})
}

func VerifyEmailLink(c *fiber.Ctx) error {
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		return c.Status(400).Type("html").SendString("<h2>Invalid verification link</h2>")
	}

	pending, exists := markPendingEmailVerifiedByToken(token)
	if !exists {
		c.Set("Content-Type", "text/html; charset=utf-8")
		return c.Status(404).SendString(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"><title>ALAB FC</title></head>
<body style="font-family: Arial, sans-serif; background:#070d1d; color:#fff; display:flex; align-items:center; justify-content:center; height:100vh; margin:0;">
  <div style="background:#0d152a; border:1px solid #ef4444; border-radius:16px; padding:32px; text-align:center; max-width:420px;">
    <h2 style="color:#f87171; margin-top:0;">Link Expired or Invalid</h2>
    <p style="color:#94a3b8;">This verification link is invalid or already used. Please register again.</p>
  </div>
</body>
</html>`)
	}

	frontendRedirect := strings.Trim(strings.TrimSpace(os.Getenv("FRONTEND_VERIFY_URL")), "'\"")
	if frontendRedirect != "" {
		sep := "?"
		if strings.Contains(frontendRedirect, "?") {
			sep = "&"
		}
		return c.Redirect(frontendRedirect+sep+"email_verified=true&email="+pending.Email, fiber.StatusTemporaryRedirect)
	}

	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Status(200).SendString(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"><title>ALAB FC - Email Verified</title></head>
<body style="font-family: Arial, sans-serif; background:#070d1d; color:#fff; display:flex; align-items:center; justify-content:center; height:100vh; margin:0;">
  <div style="background:#0d152a; border:1px solid #22c55e; border-radius:16px; padding:36px; text-align:center; max-width:440px;">
    <h2 style="color:#4ade80; margin-top:0;">Email Verified!</h2>
    <p style="color:#cbd5e1; line-height:1.6;">Your email has been verified. You can now return to the ALAB FC registration page - your Google Authenticator QR Code is now ready to scan.</p>
  </div>
</body>
</html>`)
}

func GetRegistrationStatus(c *fiber.Ctx) error {
	key := strings.ToLower(strings.TrimSpace(c.Query("username_or_email")))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(c.Query("email")))
	}
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(c.Query("username")))
	}
	if key == "" {
		return c.Status(400).JSON(fiber.Map{"error": "username_or_email is required"})
	}

	pending, exists := findPendingRegistrationByKey(key)
	if !exists {
		return c.Status(404).JSON(fiber.Map{"error": "No pending registration found"})
	}

	if !pending.EmailVerified {
		return c.JSON(fiber.Map{
			"email_verified": false,
			"message":        "Waiting for email verification. Please click the Verify Account link in your email.",
		})
	}

	otpauthURL, qrCodeURL := utils.BuildTOTPQRCode(pending.Email, pending.Secret)
	return c.JSON(fiber.Map{
		"email_verified": true,
		"message":        "Email verified! Scan the QR code with Google Authenticator and enter the 6-digit OTP.",
		"secret":         pending.Secret,
		"otpauth_url":    otpauthURL,
		"qr_code_url":    qrCodeURL,
	})
}

func ResendVerificationEmail(c *fiber.Ctx) error {
	var req struct {
		UsernameOrEmail string `json:"username_or_email"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	pending, exists := findPendingRegistrationByKey(req.UsernameOrEmail)
	if !exists {
		return c.Status(404).JSON(fiber.Map{"error": "No pending registration found"})
	}

	verifyLink := resolveAppBaseURL(c) + "/api/auth/verify-email?token=" + pending.EmailToken
	if err := utils.SendVerificationEmail(pending.Email, pending.FirstName, verifyLink); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to resend verification email: " + err.Error()})
	}

	return c.JSON(fiber.Map{
		"message": "Verification email resent",
		"email":   pending.Email,
	})
}

func VerifyAuthenticator(c *fiber.Ctx) error {
	var req struct {
		UsernameOrEmail string `json:"username_or_email"`
		OTPCode         string `json:"otp_code"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	pending, exists := findPendingRegistrationByKey(req.UsernameOrEmail)
	if !exists {
		return c.Status(404).JSON(fiber.Map{"error": "No pending registration found for this username or email"})
	}

	if !pending.EmailVerified {
		return c.Status(403).JSON(fiber.Map{"error": "Please verify your email first by clicking the Verify Account link sent to your inbox"})
	}

	if !utils.VerifyTOTPCode(pending.Secret, req.OTPCode) {
		return c.Status(401).JSON(fiber.Map{"error": "Invalid authenticator OTP code"})
	}

	db := database.Get()

	user := models.User{
		Username:     pending.Username,
		Email:        pending.Email,
		PasswordHash: pending.PasswordHash,
		RoleID:       pending.RoleID,
		StatusID:     pending.StatusID,
		IsVerified:   true,
	}

	if err := db.Create(&user).Error; err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Username or email already exists"})
	}

	profile := models.UserProfile{
		UserID:      user.UserID,
		FirstName:   pending.FirstName,
		MiddleName:  pending.MiddleName,
		LastName:    pending.LastName,
		Birthdate:   pending.Birthdate,
		GenderID:    pending.GenderID,
		PhoneNumber: pending.PhoneNumber,
		Address:     pending.Address,
		AvatarURL:   pending.AvatarURL,
	}
	db.Create(&profile)

	totpRecord := models.OTPVerification{
		UserID:    user.UserID,
		OTPCode:   "TOTP",
		Purpose:   pending.Secret,
		ExpiresAt: time.Now().AddDate(10, 0, 0),
	}
	db.Create(&totpRecord)

	deletePendingRegistration(pending)

	uid := user.UserID
	if user.RoleID == models.RefRoleAdmin {
		RecordAuditLog(c, "register_admin_completed", "user", &uid, fiber.Map{
			"username": user.Username,
			"email":    user.Email,
		})
	}

	return c.Status(201).JSON(fiber.Map{
		"message": "Registration successful",
		"user_id": user.UserID,
	})
}

func Login(c *fiber.Ctx) error {
	var req struct {
		UsernameOrEmail string `json:"username_or_email"`
		Password        string `json:"password"`
		OTPCode         string `json:"otp_code"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	identifier := strings.TrimSpace(req.UsernameOrEmail)
	if identifier == "" || req.Password == "" {
		return c.Status(400).JSON(fiber.Map{"error": "username_or_email and password are required"})
	}

	db := database.Get()
	var user models.User
	err := db.Where("LOWER(username) = LOWER(?) OR LOWER(email) = LOWER(?)", identifier, identifier).First(&user).Error
	if err != nil || !utils.CheckPasswordHash(req.Password, user.PasswordHash) {
		RecordAuditLog(c, "login_failed", "user", nil, fiber.Map{
			"identifier": identifier,
		})
		return c.Status(401).JSON(fiber.Map{"error": "Invalid username/email or password"})
	}

	if user.StatusID != models.RefAccountActive {
		uid := user.UserID
		RecordAuditLog(c, "login_blocked_status", "user", &uid, fiber.Map{
			"status_id": user.StatusID,
		})
		return c.Status(403).JSON(fiber.Map{"error": "Your account is inactive or suspended. Please contact an ALAB FC Admin."})
	}

	if !user.IsVerified {
		return c.Status(403).JSON(fiber.Map{"error": "Your account is not verified yet. Please complete email and authenticator verification."})
	}

	otpCode := strings.TrimSpace(req.OTPCode)
	requireAdminOTP := strings.EqualFold(strings.Trim(strings.TrimSpace(os.Getenv("REQUIRE_ADMIN_LOGIN_OTP")), "'\""), "true")
	secret := getUserTOTPSecret(user.UserID)

	if user.RoleID == models.RefRoleAdmin && requireAdminOTP && secret != "" {
		if otpCode == "" {
			return c.Status(200).JSON(fiber.Map{
				"requires_otp": true,
				"message":      "Enter the 6-digit Google Authenticator OTP code to finish Admin login.",
			})
		}
		if !utils.VerifyTOTPCode(secret, otpCode) {
			uid := user.UserID
			RecordAuditLog(c, "admin_login_otp_failed", "user", &uid, fiber.Map{
				"username": user.Username,
			})
			return c.Status(401).JSON(fiber.Map{"error": "Invalid authenticator OTP code"})
		}
	} else if otpCode != "" {
		if secret == "" || !utils.VerifyTOTPCode(secret, otpCode) {
			return c.Status(401).JSON(fiber.Map{"error": "Invalid authenticator OTP code"})
		}
	}

	now := time.Now()
	db.Model(&user).UpdateColumn("last_login_at", now)

	token, err := utils.GenerateJWT(user.UserID, user.Username, user.Email, user.RoleID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to generate token"})
	}

	return c.JSON(fiber.Map{
		"message": "Login successful",
		"token":   token,
	})
}

func ForgotPassword(c *fiber.Ctx) error {
	var req struct {
		UsernameOrEmail string `json:"username_or_email"`
		OTPCode         string `json:"otp_code"`
		NewPassword     string `json:"new_password"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	identifier := strings.TrimSpace(req.UsernameOrEmail)
	if identifier == "" || strings.TrimSpace(req.OTPCode) == "" || req.NewPassword == "" {
		return c.Status(400).JSON(fiber.Map{"error": "username_or_email, otp_code, and new_password are required"})
	}

	if err := utils.ValidatePasswordStrength(req.NewPassword); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	db := database.Get()
	var user models.User
	if err := db.Where("LOWER(username) = LOWER(?) OR LOWER(email) = LOWER(?)", identifier, identifier).First(&user).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Account not found"})
	}

	if user.StatusID != models.RefAccountActive {
		return c.Status(403).JSON(fiber.Map{"error": "Your account is inactive or suspended. Please contact an ALAB FC Admin."})
	}

	secret := getUserTOTPSecret(user.UserID)
	if secret == "" || !utils.VerifyTOTPCode(secret, req.OTPCode) {
		uid := user.UserID
		RecordAuditLog(c, "password_reset_otp_failed", "user", &uid, fiber.Map{
			"username": user.Username,
		})
		return c.Status(401).JSON(fiber.Map{"error": "Invalid authenticator OTP code"})
	}

	hashedPassword, err := utils.HashPassword(req.NewPassword)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to hash password"})
	}

	db.Model(&user).Updates(map[string]interface{}{
		"password_hash": hashedPassword,
		"is_verified":   true,
		"updated_at":    time.Now(),
	})

	utils.RevokeUserTokensBefore(user.UserID)

	uid := user.UserID
	RecordAuditLog(c, "password_reset", "user", &uid, fiber.Map{
		"username": user.Username,
	})

	return c.JSON(fiber.Map{
		"message": "Password updated successfully. Please login with your new password.",
	})
}

func GetMe(c *fiber.Ctx) error {
	userID := c.Locals("user_id")
	var user models.User

	if err := database.Get().Preload("Profile").First(&user, userID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "User not found"})
	}

	moduleIDs, modules := getRoleModules(user.RoleID)

	return c.JSON(fiber.Map{
		"user":       user,
		"role_name":  getRoleName(user.RoleID),
		"module_ids": moduleIDs,
		"modules":    modules,
	})
}
