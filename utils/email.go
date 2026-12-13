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

func buildEmailShell(title, innerHTML string) string {
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <meta name="x-apple-disable-message-reformatting">
  <title>%s</title>
  <style>
    body, table, td, p, a { -webkit-text-size-adjust: 100%%; -ms-text-size-adjust: 100%%; }
    table, td { mso-table-lspace: 0pt; mso-table-rspace: 0pt; }
    body { margin: 0 !important; padding: 0 !important; width: 100%% !important; background-color: #070d1d; }
    .email-card { padding: 20px 16px !important; }
    @media only screen and (min-width: 600px) {
      .email-outer { padding: 28px 16px !important; }
      .email-card { padding: 28px 26px !important; }
    }
  </style>
</head>
<body style="margin: 0; padding: 0; background-color: #070d1d; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Arial, sans-serif; color: #ffffff;">
  <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="background-color: #070d1d; width: 100%%;">
    <tr>
      <td align="center" class="email-outer" style="padding: 14px 10px;">
        <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="width: 100%%; max-width: 560px; background-color: #0d152a; border: 1px solid #1e3a8a; border-radius: 14px;">
          <tr>
            <td class="email-card" style="padding: 20px 16px; text-align: left; word-break: normal; overflow-wrap: break-word;">
              %s
            </td>
          </tr>
        </table>
      </td>
    </tr>
  </table>
</body>
</html>`, html.EscapeString(title), innerHTML)
}

func buildDetailField(label, valueHTML string, isLast bool) string {
	border := "border-bottom: 1px solid #172554; padding-bottom: 12px; margin-bottom: 12px;"
	if isLast {
		border = "padding-bottom: 0; margin-bottom: 0;"
	}
	return fmt.Sprintf(`<div style="%s">
  <div style="font-size: 11px; letter-spacing: 0.6px; text-transform: uppercase; color: #94a3b8; font-weight: 700; margin-bottom: 4px;">%s</div>
  <div style="font-size: 14px; line-height: 1.5; color: #f8fafc; font-weight: 600; word-break: normal; overflow-wrap: break-word;">%s</div>
</div>`, border, html.EscapeString(label), valueHTML)
}

func buildBadgePills(items []string, bg, border, color string) string {
	var b strings.Builder
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		b.WriteString(fmt.Sprintf(
			`<span style="display: inline-block; white-space: nowrap; background-color: %s; border: 1px solid %s; color: %s; font-size: 12px; font-weight: 700; padding: 4px 10px; border-radius: 999px; margin: 3px 6px 3px 0;">%s</span>`,
			bg, border, color, html.EscapeString(trimmed),
		))
	}
	return b.String()
}

func buildVerificationHTML(firstName, verifyLink string) string {
	if strings.TrimSpace(firstName) == "" {
		firstName = "Member"
	}
	safeName := html.EscapeString(firstName)
	safeLink := html.EscapeString(verifyLink)
	inner := fmt.Sprintf(`
<div style="text-align: center;">
  <p style="margin: 0; font-size: 11px; letter-spacing: 1.5px; text-transform: uppercase; color: #38bdf8; font-weight: 700;">ALAB FOOTBALL CLUB</p>
  <h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">Verify Your Account</h2>
  <p style="margin: 0 0 22px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>, please verify your email address to unlock your Google Authenticator QR Code and finish your registration.</p>
  <a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: 700; padding: 13px 26px; border-radius: 10px; font-size: 15px;">Verify Account</a>
  <p style="margin: 22px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.5;">If the button doesn't work, copy and open this link:</p>
  <p style="margin: 6px 0 0; font-size: 12px; line-height: 1.5; word-break: break-all; color: #60a5fa;">%s</p>
</div>`, safeName, safeLink, safeLink)

	return buildEmailShell("Verify Your ALAB FC Account", inner)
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
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 22px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: 700; padding: 12px 24px; border-radius: 10px; font-size: 14px;">View Statement &amp; Submit Payment</a></div>`, html.EscapeString(portal))
	}

	fieldsHTML := buildDetailField("SOA Number", html.EscapeString(soaNumber), false) +
		buildDetailField("Player", html.EscapeString(playerName), false) +
		buildDetailField("Billing Period", html.EscapeString(billingPeriod), false) +
		buildDetailField("Due Date", fmt.Sprintf(`<span style="color: #fca5a5;">%s</span>`, html.EscapeString(dueDate)), false) +
		buildDetailField("Balance Due", fmt.Sprintf(`<span style="color: #facc15; font-size: 18px; font-weight: 800;">PHP %.2f</span>`, balance), true)

	subject := fmt.Sprintf("ALAB FC Payment Reminder: Overdue SOA (%s) — %s", soaNumber, playerName)
	inner := fmt.Sprintf(`
<p style="margin: 0; font-size: 11px; letter-spacing: 1.4px; text-transform: uppercase; color: #38bdf8; font-weight: 700;">ALAB FOOTBALL CLUB &bull; BILLING NOTICE</p>
<h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">Overdue Payment Reminder</h2>
<p style="margin: 0 0 10px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
<p style="margin: 0 0 18px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">This is a friendly reminder that the Statement of Account for <strong>%s</strong> is now past its due date. Please settle the remaining balance at your earliest convenience.</p>
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 16px 0;">
  %s
</div>
<p style="margin: 14px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.6;">If you have already settled this payment, please submit your payment reference inside your ALAB FC portal or disregard this notice.</p>
%s`,
		html.EscapeString(parentName),
		html.EscapeString(playerName),
		fieldsHTML,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, buildEmailShell(subject, inner))
}

type SOAEmailLineItem struct {
	Description string
	Amount      float64
}

func buildSOAItemsBlock(items []SOAEmailLineItem) string {
	if len(items) == 0 {
		return ""
	}
	var rows strings.Builder
	for idx, it := range items {
		desc := strings.TrimSpace(it.Description)
		if desc == "" {
			continue
		}
		border := "border-bottom: 1px solid #172554; padding: 8px 0;"
		if idx == len(items)-1 {
			border = "padding: 8px 0 0;"
		}
		amtHTML := fmt.Sprintf(`<span style="color: #ffffff; font-weight: 700; white-space: nowrap;">PHP %.2f</span>`, it.Amount)
		if it.Amount <= 0 {
			amtHTML = `<span style="color: #fcd34d; font-weight: 700; white-space: nowrap;">PHP 0.00 (Waived)</span>`
		}
		rows.WriteString(fmt.Sprintf(`
  <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" style="%s">
    <tr>
      <td style="font-size: 13px; color: #e2e8f0; line-height: 1.45; padding-right: 12px; word-break: normal; overflow-wrap: break-word;">%s</td>
      <td align="right" style="font-size: 13px; vertical-align: top; white-space: nowrap;">%s</td>
    </tr>
  </table>`, border, html.EscapeString(desc), amtHTML))
	}
	if rows.Len() == 0 {
		return ""
	}
	return fmt.Sprintf(`
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 14px 0;">
  <div style="font-size: 11px; letter-spacing: 0.8px; text-transform: uppercase; color: #38bdf8; font-weight: 700; margin-bottom: 6px;">Itemized Breakdown</div>
  %s
</div>`, rows.String())
}

func SendNewSOACreatedEmail(toEmail, parentName, playerName, soaNumber, billingPeriod, dueDate string, items []SOAEmailLineItem, totalAmount float64, notes string) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 22px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: 700; padding: 12px 24px; border-radius: 10px; font-size: 14px;">View Statement &amp; Submit Payment</a></div>`, html.EscapeString(portal))
	}

	totalLabel := fmt.Sprintf(`<span style="color: #facc15; font-size: 18px; font-weight: 800; white-space: nowrap;">PHP %.2f</span>`, totalAmount)
	if totalAmount <= 0 {
		totalLabel = `<span style="color: #34d399; font-size: 16px; font-weight: 800; white-space: nowrap;">PHP 0.00 (Waived)</span>`
	}

	fieldsHTML := buildDetailField("SOA Number", fmt.Sprintf(`<span style="white-space: nowrap;">%s</span>`, html.EscapeString(soaNumber)), false) +
		buildDetailField("Player", html.EscapeString(playerName), false) +
		buildDetailField("Billing Period", html.EscapeString(billingPeriod), false) +
		buildDetailField("Due Date", fmt.Sprintf(`<span style="color: #7dd3fc; white-space: nowrap;">%s</span>`, html.EscapeString(dueDate)), false) +
		buildDetailField("Total Amount Due", totalLabel, true)

	itemsBlock := buildSOAItemsBlock(items)

	notesBlock := ""
	if cleanNotes := strings.TrimSpace(notes); cleanNotes != "" {
		notesBlock = fmt.Sprintf(`<p style="margin: 12px 0 0; color: #cbd5e1; font-size: 13px; line-height: 1.6;"><strong>Notes:</strong> %s</p>`, html.EscapeString(cleanNotes))
	}

	subject := fmt.Sprintf("ALAB FC Statement of Account (%s) — %s", soaNumber, playerName)
	inner := fmt.Sprintf(`
<p style="margin: 0; font-size: 11px; letter-spacing: 1.4px; text-transform: uppercase; color: #38bdf8; font-weight: 700;">ALAB FOOTBALL CLUB &bull; STATEMENT OF ACCOUNT</p>
<h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">New Statement of Account</h2>
<p style="margin: 0 0 10px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
<p style="margin: 0 0 18px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">A new Statement of Account has been issued for <strong>%s</strong>. Please review the billing details below and settle on or before the due date.</p>
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 16px 0;">
  %s
</div>
%s
%s
<p style="margin: 14px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.6;">Once paid, you may submit your payment reference inside your ALAB FC portal for admin verification.</p>
%s`,
		html.EscapeString(parentName),
		html.EscapeString(playerName),
		fieldsHTML,
		itemsBlock,
		notesBlock,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, buildEmailShell(subject, inner))
}

func SendRevisedSOAEmail(toEmail, parentName, playerName, soaNumber, billingPeriod, dueDate string, items []SOAEmailLineItem, totalAmount, amountPaid, balance float64, notes string) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 22px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #2563eb; color: #ffffff; text-decoration: none; font-weight: 700; padding: 12px 24px; border-radius: 10px; font-size: 14px;">View Updated Statement</a></div>`, html.EscapeString(portal))
	}

	balanceLabel := fmt.Sprintf(`<span style="color: #facc15; font-size: 18px; font-weight: 800; white-space: nowrap;">PHP %.2f</span>`, balance)
	if balance <= 0 {
		balanceLabel = `<span style="color: #34d399; font-size: 16px; font-weight: 800; white-space: nowrap;">PHP 0.00 (Settled)</span>`
	}

	fieldsHTML := buildDetailField("SOA Number", fmt.Sprintf(`<span style="white-space: nowrap;">%s</span>`, html.EscapeString(soaNumber)), false) +
		buildDetailField("Player", html.EscapeString(playerName), false) +
		buildDetailField("Billing Period", html.EscapeString(billingPeriod), false) +
		buildDetailField("Due Date", fmt.Sprintf(`<span style="color: #7dd3fc; white-space: nowrap;">%s</span>`, html.EscapeString(dueDate)), false) +
		buildDetailField("Updated Total Amount", fmt.Sprintf(`<span style="color: #ffffff; font-weight: 700; white-space: nowrap;">PHP %.2f</span>`, totalAmount), false) +
		buildDetailField("Amount Paid", fmt.Sprintf(`<span style="color: #34d399; font-weight: 700; white-space: nowrap;">PHP %.2f</span>`, amountPaid), false) +
		buildDetailField("Balance Due", balanceLabel, true)

	itemsBlock := buildSOAItemsBlock(items)

	notesBlock := ""
	if cleanNotes := strings.TrimSpace(notes); cleanNotes != "" {
		notesBlock = fmt.Sprintf(`<p style="margin: 12px 0 0; color: #cbd5e1; font-size: 13px; line-height: 1.6;"><strong>Notes:</strong> %s</p>`, html.EscapeString(cleanNotes))
	}

	subject := fmt.Sprintf("ALAB FC Revised Statement of Account (%s) — %s", soaNumber, playerName)
	inner := fmt.Sprintf(`
<p style="margin: 0; font-size: 11px; letter-spacing: 1.4px; text-transform: uppercase; color: #fbbf24; font-weight: 700;">ALAB FOOTBALL CLUB &bull; REVISED STATEMENT</p>
<h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">Revised Statement of Account</h2>
<div style="background-color: #1c1917; border: 1px solid #d97706; border-radius: 10px; padding: 12px 14px; margin: 0 0 16px; font-size: 13px; line-height: 1.5; color: #fde68a;">
  <strong>Important:</strong> This revised statement replaces our previous email for <strong>%s</strong>. Please refer to the updated figures below.
</div>
<p style="margin: 0 0 10px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
<p style="margin: 0 0 16px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">The Statement of Account for <strong>%s</strong> has been updated by the ALAB FC Admin.</p>
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 16px 0;">
  %s
</div>
%s
%s
<p style="margin: 14px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.6;">If you have any questions about this revision, please contact the ALAB FC Admin or view full details in your portal.</p>
%s`,
		html.EscapeString(soaNumber),
		html.EscapeString(parentName),
		html.EscapeString(playerName),
		fieldsHTML,
		itemsBlock,
		notesBlock,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, buildEmailShell(subject, inner))
}

func SendCancelledSOAEmail(toEmail, parentName, playerName, soaNumber, billingPeriod string, totalAmount float64) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 22px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #1d4ed8; color: #ffffff; text-decoration: none; font-weight: 700; padding: 12px 24px; border-radius: 10px; font-size: 14px;">Open ALAB FC Portal</a></div>`, html.EscapeString(portal))
	}

	fieldsHTML := buildDetailField("Cancelled SOA Number", fmt.Sprintf(`<span style="color: #fca5a5; white-space: nowrap;">%s</span>`, html.EscapeString(soaNumber)), false) +
		buildDetailField("Player", html.EscapeString(playerName), false) +
		buildDetailField("Billing Period", html.EscapeString(billingPeriod), false) +
		buildDetailField("Previous Amount", fmt.Sprintf(`<span style="color: #94a3b8; text-decoration: line-through; white-space: nowrap;">PHP %.2f</span>`, totalAmount), true)

	subject := fmt.Sprintf("ALAB FC Notice: SOA Cancelled (%s) — %s", soaNumber, playerName)
	inner := fmt.Sprintf(`
<p style="margin: 0; font-size: 11px; letter-spacing: 1.4px; text-transform: uppercase; color: #f87171; font-weight: 700;">ALAB FOOTBALL CLUB &bull; CANCELLATION NOTICE</p>
<h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">Statement of Account Cancelled</h2>
<div style="background-color: #2a0f18; border: 1px solid #dc2626; border-radius: 10px; padding: 12px 14px; margin: 0 0 16px; font-size: 13px; line-height: 1.5; color: #fecaca;">
  <strong>Please Disregard:</strong> Statement of Account <strong>%s</strong> for <strong>%s</strong> has been cancelled by the ALAB FC Admin. <strong>No payment is required</strong> for this cancelled statement.
</div>
<p style="margin: 0 0 10px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
<p style="margin: 0 0 16px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">We are letting you know that the billing statement below was removed/cancelled. If a corrected statement is needed, a new Statement of Account will be sent separately.</p>
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 16px 0;">
  %s
</div>
<p style="margin: 14px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.6;">If you have already made a payment toward this notice, please reach out to the ALAB FC Admin so we can properly credit your account.</p>
%s`,
		html.EscapeString(soaNumber),
		html.EscapeString(playerName),
		html.EscapeString(parentName),
		fieldsHTML,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, buildEmailShell(subject, inner))
}

type TournamentLineupChildAction struct {
	PlayerLabel string
	ConfirmURL  string
	DeclineURL  string
}

func SendNewTournamentEmail(toEmail, parentName string, lineupActions []TournamentLineupChildAction, title, venue, dateRange string, ageCategories []string, registrationFee float64, description string) error {
	if strings.TrimSpace(parentName) == "" {
		parentName = "Parent / Guardian"
	}
	cleanVenue := CleanVenueDisplay(venue)
	if cleanVenue == "" {
		cleanVenue = "TBA"
	}
	cats := ageCategories
	catText := "All Divisions"
	if len(cats) > 0 {
		catText = strings.Join(cats, ", ")
	} else {
		cats = []string{"All Divisions"}
	}

	childNames := make([]string, 0, len(lineupActions))
	for _, a := range lineupActions {
		if strings.TrimSpace(a.PlayerLabel) != "" {
			childNames = append(childNames, a.PlayerLabel)
		}
	}

	feeText := "Free"
	if registrationFee > 0 {
		feeText = fmt.Sprintf("PHP %.2f", registrationFee)
	}
	descBlock := ""
	if strings.TrimSpace(description) != "" {
		descBlock = fmt.Sprintf(`<p style="margin: 14px 0 0; color: #cbd5e1; font-size: 13px; line-height: 1.6;">%s</p>`, html.EscapeString(strings.TrimSpace(description)))
	}

	var actionCards strings.Builder
	if len(lineupActions) > 0 {
		actionCards.WriteString(`<div style="margin: 18px 0 4px;">
  <div style="font-size: 11px; letter-spacing: 0.8px; text-transform: uppercase; color: #38bdf8; font-weight: 700; margin-bottom: 10px;">Confirm Participation (1-Tap Response)</div>`)
		for _, act := range lineupActions {
			if act.ConfirmURL == "" && act.DeclineURL == "" {
				continue
			}
			actionCards.WriteString(fmt.Sprintf(`
  <div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 14px; margin-bottom: 10px;">
    <div style="font-size: 14px; font-weight: 700; color: #ffffff; margin-bottom: 10px; word-break: normal; overflow-wrap: break-word;">%s</div>
    <table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0">
      <tr>
        <td style="padding: 0 6px 0 0; width: 50%%;">
          <a href="%s" style="display: block; text-align: center; background-color: #16a34a; color: #ffffff; text-decoration: none; font-weight: 700; font-size: 13px; padding: 11px 10px; border-radius: 9px; white-space: nowrap;">&#10003; Confirm</a>
        </td>
        <td style="padding: 0 0 0 6px; width: 50%%;">
          <a href="%s" style="display: block; text-align: center; background-color: #dc2626; color: #ffffff; text-decoration: none; font-weight: 700; font-size: 13px; padding: 11px 10px; border-radius: 9px; white-space: nowrap;">&#10005; Decline</a>
        </td>
      </tr>
    </table>
  </div>`,
				html.EscapeString(act.PlayerLabel),
				html.EscapeString(act.ConfirmURL),
				html.EscapeString(act.DeclineURL),
			))
		}
		actionCards.WriteString(`</div>`)
	}

	portal := PortalURL()
	ctaBlock := ""
	if portal != "" {
		ctaBlock = fmt.Sprintf(`<div style="margin-top: 18px; text-align: center;"><a href="%s" style="display: inline-block; background-color: #1d4ed8; color: #ffffff; text-decoration: none; font-weight: 700; padding: 11px 22px; border-radius: 9px; font-size: 13px;">Open ALAB FC Portal</a></div>`, html.EscapeString(portal))
	}

	playersHTML := buildBadgePills(childNames, "#0c2d5c", "#38bdf8", "#7dd3fc")
	if playersHTML == "" {
		playersHTML = html.EscapeString(strings.Join(childNames, ", "))
	}
	catsHTML := buildBadgePills(cats, "#172554", "#3b82f6", "#e0f2fe")

	fieldsHTML := buildDetailField("Selected Lineup Player(s)", playersHTML, false) +
		buildDetailField("Age Group(s)", catsHTML, false) +
		buildDetailField("Date(s)", fmt.Sprintf(`<span style="white-space: nowrap;">%s</span>`, html.EscapeString(dateRange)), false) +
		buildDetailField("Venue", html.EscapeString(cleanVenue), false) +
		buildDetailField("Registration Fee", fmt.Sprintf(`<span style="color: #facc15; font-size: 15px; font-weight: 800;">%s</span>`, html.EscapeString(feeText)), true)

	subject := fmt.Sprintf("ALAB FC Tournament Lineup: %s (%s)", title, catText)
	inner := fmt.Sprintf(`
<p style="margin: 0; font-size: 11px; letter-spacing: 1.4px; text-transform: uppercase; color: #38bdf8; font-weight: 700;">ALAB FOOTBALL CLUB &bull; OFFICIAL TOURNAMENT LINEUP</p>
<h2 style="margin: 8px 0 12px; font-size: 20px; line-height: 1.3; color: #ffffff;">%s</h2>
<p style="margin: 0 0 10px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Hello <strong>%s</strong>,</p>
<p style="margin: 0 0 16px; color: #cbd5e1; font-size: 14px; line-height: 1.6;">Your child has been included in the official ALAB FC lineup for this tournament. Tap <strong>Confirm</strong> or <strong>Decline</strong> below to update their lineup consent immediately.</p>
<div style="background-color: #071026; border: 1px solid #1e3a8a; border-radius: 12px; padding: 16px; margin: 16px 0;">
  %s
</div>
%s
%s
<p style="margin: 14px 0 0; color: #94a3b8; font-size: 12px; line-height: 1.6;">Your response automatically updates inside the ALAB FC portal. You can also view match schedules or change your response anytime in the portal.</p>
%s`,
		html.EscapeString(title),
		html.EscapeString(parentName),
		fieldsHTML,
		actionCards.String(),
		descBlock,
		ctaBlock,
	)

	return SendEmail(toEmail, subject, buildEmailShell(subject, inner))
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
