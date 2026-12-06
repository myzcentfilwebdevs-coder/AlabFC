package utils

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/smtp"
	"os"
	"regexp"
	"strings"
	"time"
)

var geoSuffixRe = regexp.MustCompile(`(?i)\s*\[geo:\s*-?\d+(?:\.\d+)?\s*,\s*-?\d+(?:\.\d+)?\s*\]\s*$`)

func CleanVenueDisplay(raw string) string {
	return strings.TrimSpace(geoSuffixRe.ReplaceAllString(strings.TrimSpace(raw), ""))
}

func PortalURL() string {
	u := envClean("FRONTEND_URL")
	if u == "" {
		u = envClean("APP_URL")
	}
	return strings.TrimRight(u, "/")
}

func GenerateEmailToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func envClean(key string) string {
	return strings.Trim(strings.TrimSpace(os.Getenv(key)), "'\"")
}

func buildVerificationHTML(firstName, verifyLink string) string {
	if strings.TrimSpace(firstName) == "" {
		firstName = "Member"
	}
	return fmt.Sprintf(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"></head>
<body style="font-family: Arial, sans-serif; background-color: #070d1d; color: #ffffff; padding: 30px;">
  <div style="max-width: 520px; margin: 0 auto; background-color: #0d152a; border: 1px solid #1e293b; border-radius: 14px; padding: 32px; text-align: center;">
    <h2 style="margin: 0 0 10px; color: #ffffff;">ALAB FOOTBALL CLUB</h2>
    <p style="color: #94a3b8; font-size: 14px; margin-bottom: 24px;">Hello %s, please verify your email address to unlock your Google Authenticator QR Code and finish your registration.</p>
    <a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: bold; padding: 14px 28px; border-radius: 8px; font-size: 15px;">Verify Account</a>
    <p style="color: #64748b; font-size: 12px; margin-top: 24px;">If the button doesn't work, copy and open this link:<br/><span style="color: #60a5fa;">%s</span></p>
  </div>
</body>
</html>`, firstName, verifyLink, verifyLink)
}

func SendEmail(toEmail, subject, htmlBody string) error {
	toEmail = strings.TrimSpace(toEmail)
	if toEmail == "" {
		return errors.New("recipient email is empty")
	}

	scriptURL := envClean("GOOGLE_SCRIPT_EMAIL_URL")
	if scriptURL != "" {
		return sendViaGoogleScript(scriptURL, toEmail, subject, htmlBody)
	}

	brevoKey := envClean("BREVO_API_KEY")
	if brevoKey != "" {
		return sendViaBrevo(brevoKey, toEmail, subject, htmlBody)
	}

	resendKey := envClean("RESEND_API_KEY")
	if resendKey != "" {
		return sendViaResend(resendKey, toEmail, subject, htmlBody)
	}

	smtpEmail := envClean("SMTP_EMAIL")
	smtpPass := envClean("SMTP_PASSWORD")
	if smtpEmail != "" && smtpPass != "" {
		return sendViaGmailSMTP(smtpEmail, smtpPass, toEmail, subject, htmlBody)
	}

	return errors.New("email sender not configured: set GOOGLE_SCRIPT_EMAIL_URL in .env")
}

func SendVerificationEmail(toEmail, firstName, verifyLink string) error {
	subject := "Verify Your ALAB FC Account"
	htmlBody := buildVerificationHTML(firstName, verifyLink)
	return SendEmail(toEmail, subject, htmlBody)
}

func SendOverdueSOAReminderEmail(toEmail, parentName, playerName, soaNumber, billingPeriod, dueDate string, balance float64) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 24px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: bold; padding: 12px 24px; border-radius: 8px; font-size: 14px;">View Statement &amp; Submit Payment</a></div>`, html.EscapeString(portal))
	}

	subject := fmt.Sprintf("ALAB FC Payment Reminder: Overdue SOA (%s) — %s", soaNumber, playerName)
	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"></head>
<body style="font-family: Arial, sans-serif; background-color: #070d1d; color: #ffffff; padding: 28px;">
  <div style="max-width: 560px; margin: 0 auto; background-color: #0d152a; border: 1px solid #1e3a8a; border-radius: 14px; padding: 28px;">
    <p style="margin: 0; font-size: 11px; letter-spacing: 1.5px; text-transform: uppercase; color: #38bdf8; font-weight: bold;">ALAB FOOTBALL CLUB • BILLING NOTICE</p>
    <h2 style="margin: 8px 0 12px; color: #ffffff;">Overdue Payment Reminder</h2>
    <p style="color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
    <p style="color: #cbd5e1; font-size: 14px; line-height: 1.6;">This is a friendly reminder that the Statement of Account for <strong>%s</strong> is now past its due date. Please settle the remaining balance at your earliest convenience.</p>
    <div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 10px; padding: 16px; margin: 18px 0;">
      <table style="width: 100%%; border-collapse: collapse; font-size: 13px; color: #e2e8f0;">
        <tr><td style="padding: 6px 0; color: #94a3b8;">SOA Number</td><td style="padding: 6px 0; text-align: right; font-weight: bold;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Player</td><td style="padding: 6px 0; text-align: right; font-weight: bold;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Billing Period</td><td style="padding: 6px 0; text-align: right;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Due Date</td><td style="padding: 6px 0; text-align: right; color: #fca5a5; font-weight: bold;">%s</td></tr>
        <tr><td style="padding: 10px 0 4px; border-top: 1px solid #1e293b; color: #facc15; font-weight: bold;">Balance Due</td><td style="padding: 10px 0 4px; border-top: 1px solid #1e293b; text-align: right; color: #facc15; font-size: 16px; font-weight: bold;">PHP %.2f</td></tr>
      </table>
    </div>
    <p style="color: #94a3b8; font-size: 12px; line-height: 1.5;">If you have already settled this payment, please submit your payment reference inside your ALAB FC portal or disregard this notice.</p>
    %s
  </div>
</body>
</html>`,
		html.EscapeString(parentName),
		html.EscapeString(playerName),
		html.EscapeString(soaNumber),
		html.EscapeString(playerName),
		html.EscapeString(billingPeriod),
		html.EscapeString(dueDate),
		balance,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, htmlBody)
}

func SendNewTournamentEmail(toEmail, parentName string, childNames []string, title, venue, dateRange string, ageCategories []string, registrationFee float64, description string) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	cleanVenue := CleanVenueDisplay(venue)
	if cleanVenue == "" {
		cleanVenue = "TBA"
	}
	catText := "All Divisions"
	if len(ageCategories) > 0 {
		catText = strings.Join(ageCategories, ", ")
	}
	childrenText := strings.Join(childNames, ", ")
	feeText := "Free"
	if registrationFee > 0 {
		feeText = fmt.Sprintf("PHP %.2f", registrationFee)
	}
	descBlock := ""
	if strings.TrimSpace(description) != "" {
		descBlock = fmt.Sprintf(`<p style="color: #cbd5e1; font-size: 13px; line-height: 1.6; margin-top: 12px;">%s</p>`, html.EscapeString(strings.TrimSpace(description)))
	}
	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 24px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: bold; padding: 12px 24px; border-radius: 8px; font-size: 14px;">Open ALAB FC Portal</a></div>`, html.EscapeString(portal))
	}

	subject := fmt.Sprintf("ALAB FC Tournament Lineup: %s (%s)", title, catText)
	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"></head>
<body style="font-family: Arial, sans-serif; background-color: #070d1d; color: #ffffff; padding: 28px;">
  <div style="max-width: 560px; margin: 0 auto; background-color: #0d152a; border: 1px solid #1e3a8a; border-radius: 14px; padding: 28px;">
    <p style="margin: 0; font-size: 11px; letter-spacing: 1.5px; text-transform: uppercase; color: #38bdf8; font-weight: bold;">ALAB FOOTBALL CLUB • OFFICIAL TOURNAMENT LINEUP</p>
    <h2 style="margin: 8px 0 12px; color: #ffffff;">%s</h2>
    <p style="color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
    <p style="color: #cbd5e1; font-size: 14px; line-height: 1.6;">Your child has been included in the official ALAB FC lineup for this tournament (<strong>%s</strong>).</p>
    <div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 10px; padding: 16px; margin: 18px 0;">
      <table style="width: 100%%; border-collapse: collapse; font-size: 13px; color: #e2e8f0;">
        <tr><td style="padding: 6px 0; color: #94a3b8;">Selected Lineup Player(s)</td><td style="padding: 6px 0; text-align: right; font-weight: bold; color: #38bdf8;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Age Group(s)</td><td style="padding: 6px 0; text-align: right; font-weight: bold;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Date(s)</td><td style="padding: 6px 0; text-align: right;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Venue</td><td style="padding: 6px 0; text-align: right;">%s</td></tr>
        <tr><td style="padding: 6px 0; color: #94a3b8;">Registration Fee</td><td style="padding: 6px 0; text-align: right; color: #facc15; font-weight: bold;">%s</td></tr>
      </table>
    </div>
    %s
    <p style="color: #94a3b8; font-size: 12px; line-height: 1.5; margin-top: 16px;">Log in to your ALAB FC parent portal to view match schedules and approve Parent Consent for your child's lineup slot.</p>
    %s
  </div>
</body>
</html>`,
		html.EscapeString(title),
		html.EscapeString(parentName),
		html.EscapeString(catText),
		html.EscapeString(childrenText),
		html.EscapeString(catText),
		html.EscapeString(dateRange),
		html.EscapeString(cleanVenue),
		html.EscapeString(feeText),
		descBlock,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, htmlBody)
}

func sendViaGoogleScript(scriptURL, toEmail, subject, htmlBody string) error {
	payload := map[string]string{
		"to":      toEmail,
		"subject": subject,
		"html":    htmlBody,
	}

	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", scriptURL, bytes.NewBuffer(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("google script returned non-JSON response (check Execute as=Me & Who has access=Anyone)")
	}
	if okVal, _ := result["ok"].(bool); !okVal {
		return fmt.Errorf("google script failed to send email")
	}
	return nil
}

func sendViaBrevo(apiKey, toEmail, subject, htmlBody string) error {
	senderEmail := envClean("SENDER_EMAIL")
	if senderEmail == "" {
		senderEmail = envClean("SMTP_EMAIL")
	}
	if senderEmail == "" {
		return errors.New("SENDER_EMAIL or SMTP_EMAIL is required for Brevo")
	}

	payload := map[string]interface{}{
		"sender": map[string]string{
			"name":  "ALAB Football Club",
			"email": senderEmail,
		},
		"to": []map[string]string{
			{"email": toEmail},
		},
		"subject":     subject,
		"htmlContent": htmlBody,
	}

	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", "https://api.brevo.com/v3/smtp/email", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("api-key", apiKey)
	req.Header.Set("content-type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("brevo email failed with status %d", resp.StatusCode)
	}
	return nil
}

func sendViaResend(apiKey, toEmail, subject, htmlBody string) error {
	senderEmail := envClean("SENDER_EMAIL")
	if senderEmail == "" {
		senderEmail = "ALAB FC <onboarding@resend.dev>"
	}

	payload := map[string]interface{}{
		"from":    senderEmail,
		"to":      []string{toEmail},
		"subject": subject,
		"html":    htmlBody,
	}

	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", "https://api.resend.com/emails", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("resend email failed with status %d", resp.StatusCode)
	}
	return nil
}

func sendViaGmailSMTP(fromEmail, appPassword, toEmail, subject, htmlBody string) error {
	host := envClean("SMTP_HOST")
	if host == "" {
		host = "smtp.gmail.com"
	}
	port := envClean("SMTP_PORT")
	if port == "" {
		port = "587"
	}

	headers := fmt.Sprintf(
		"From: ALAB Football Club <%s>\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=\"UTF-8\"\r\n\r\n",
		fromEmail, toEmail, subject,
	)
	msg := []byte(headers + htmlBody)

	auth := smtp.PlainAuth("", fromEmail, appPassword, host)
	return smtp.SendMail(host+":"+port, auth, fromEmail, []string{toEmail}, msg)
}
