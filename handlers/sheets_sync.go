package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"alabapi/database"
	"alabapi/models"
	"alabapi/utils"

	"github.com/gofiber/fiber/v2"
)

const (
	SheetTabPlayers          = "Players"
	SheetTabPlayerAttendance = "Player Attendance"
	SheetTabCoachAttendance  = "Coach Attendance"
	SheetTabSOA              = "SOA"
	SheetTabPayments         = "Payments"
	SheetTabTournaments      = "Tournaments"
	SheetTabTournamentRoster = "Tournament Roster"
)

var allSheetTabs = []string{
	SheetTabPlayers,
	SheetTabPlayerAttendance,
	SheetTabCoachAttendance,
	SheetTabSOA,
	SheetTabPayments,
	SheetTabTournaments,
	SheetTabTournamentRoster,
}

type sheetTabPayload struct {
	Name    string          `json:"name"`
	Headers []string        `json:"headers"`
	Rows    [][]interface{} `json:"rows"`
}

var (
	sheetsMu         sync.Mutex
	sheetsFlushMu    sync.Mutex
	sheetsPending    = make(map[string]bool)
	sheetsTimer      *time.Timer
	sheetsLastSyncAt *time.Time
	sheetsLastError  string
)

const sheetsDebounceDelay = 3 * time.Second

func sheetsWebhookURL() string {
	return strings.Trim(strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_WEBHOOK_URL")), "'\"")
}

func sheetsWebhookSecret() string {
	return strings.Trim(strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_WEBHOOK_SECRET")), "'\"")
}

func sheetsSpreadsheetURL() string {
	return strings.Trim(strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_URL")), "'\"")
}

func IsGoogleSheetsConfigured() bool {
	return sheetsWebhookURL() != ""
}

func ScheduleSheetsSync(tabs ...string) {
	if !IsGoogleSheetsConfigured() || len(tabs) == 0 {
		return
	}

	sheetsMu.Lock()
	for _, t := range tabs {
		if strings.TrimSpace(t) != "" {
			sheetsPending[t] = true
		}
	}
	if sheetsTimer != nil {
		sheetsTimer.Stop()
	}
	sheetsTimer = time.AfterFunc(sheetsDebounceDelay, func() {
		go flushPendingSheetsSync()
	})
	sheetsMu.Unlock()
}

func flushPendingSheetsSync() {
	sheetsMu.Lock()
	if len(sheetsPending) == 0 {
		sheetsMu.Unlock()
		return
	}
	tabs := make([]string, 0, len(sheetsPending))
	for _, ordered := range allSheetTabs {
		if sheetsPending[ordered] {
			tabs = append(tabs, ordered)
		}
	}
	sheetsPending = make(map[string]bool)
	sheetsTimer = nil
	sheetsMu.Unlock()

	if len(tabs) == 0 {
		return
	}

	if _, err := syncTabsToGoogleSheets(tabs); err != nil {
		log.Printf("[SHEETS] Realtime sync failed for %v: %v", tabs, err)
	} else {
		log.Printf("[SHEETS] Realtime sync succeeded for %v", tabs)
	}
}

func buildSheetTabData(tabName string) sheetTabPayload {
	switch tabName {
	case SheetTabPlayers:
		return buildPlayersSheet()
	case SheetTabPlayerAttendance:
		return buildPlayerAttendanceSheet()
	case SheetTabCoachAttendance:
		return buildCoachAttendanceSheet()
	case SheetTabSOA:
		return buildSOASheet()
	case SheetTabPayments:
		return buildPaymentsSheet()
	case SheetTabTournaments:
		return buildTournamentsSheet()
	case SheetTabTournamentRoster:
		return buildTournamentRosterSheet()
	default:
		return sheetTabPayload{Name: tabName}
	}
}

func buildPlayersSheet() sheetTabPayload {
	db := database.Get()
	var players []models.Player
	db.Order("last_name ASC, first_name ASC").Find(&players)

	var links []models.ParentPlayer
	db.Order("id ASC").Find(&links)

	parentIDs := make([]int, 0, len(links))
	seenPID := make(map[int]bool)
	for _, l := range links {
		if l.ParentUserID > 0 && !seenPID[l.ParentUserID] {
			seenPID[l.ParentUserID] = true
			parentIDs = append(parentIDs, l.ParentUserID)
		}
	}

	userMap := make(map[int]models.User)
	if len(parentIDs) > 0 {
		var users []models.User
		db.Preload("Profile").Where("user_id IN ?", parentIDs).Find(&users)
		for _, u := range users {
			userMap[u.UserID] = u
		}
	}

	parentsByPlayer := make(map[int][]models.User)
	for _, l := range links {
		if u, ok := userMap[l.ParentUserID]; ok {
			parentsByPlayer[l.PlayerID] = append(parentsByPlayer[l.PlayerID], u)
		}
	}

	refMap := getRefMap()
	feeMap := getSOAFeeMap()

	rows := make([][]interface{}, 0, len(players))
	for _, p := range players {
		ageCat, pos, statusName := "", "", refMap[p.StatusID]
		if p.AgeCategoryID != nil {
			ageCat = refMap[*p.AgeCategoryID]
		}
		if p.PositionID != nil {
			pos = refMap[*p.PositionID]
		}
		var jersey interface{} = ""
		if p.JerseyNumber != nil {
			jersey = *p.JerseyNumber
		}
		scholarText := "Regular"
		planText := "Per Session"
		if p.IsScholar {
			scholarText = "Full Scholar"
			planText = "Full Scholar (Waived)"
		} else {
			if p.IsGuest {
				scholarText = "Guest"
				planText = "Guest (Per Session)"
			}
			if p.TrainingFeeID != nil && *p.TrainingFeeID > 0 {
				if f, ok := feeMap[*p.TrainingFeeID]; ok {
					if f.Sessions != nil && *f.Sessions > 0 {
						planText = fmt.Sprintf("%s (%d sessions - PHP %.0f)", f.Name, *f.Sessions, f.Fee)
					} else {
						planText = fmt.Sprintf("%s (PHP %.0f)", f.Name, f.Fee)
					}
				}
			}
		}

		pNames, pEmails, pPhones := make([]string, 0), make([]string, 0), make([]string, 0)
		for _, u := range parentsByPlayer[p.PlayerID] {
			name := u.Username
			phone := ""
			if u.Profile != nil {
				if n := strings.TrimSpace(u.Profile.FirstName + " " + u.Profile.LastName); n != "" {
					name = n
				}
				phone = strings.TrimSpace(u.Profile.PhoneNumber)
			}
			pNames = append(pNames, name)
			if strings.TrimSpace(u.Email) != "" {
				pEmails = append(pEmails, strings.TrimSpace(u.Email))
			}
			if phone != "" {
				pPhones = append(pPhones, phone)
			}
		}

		rows = append(rows, []interface{}{
			p.PlayerID,
			strings.TrimSpace(p.FirstName + " " + p.LastName),
			ageCat,
			pos,
			jersey,
			scholarText,
			planText,
			strings.Join(pNames, ", "),
			strings.Join(pEmails, ", "),
			strings.Join(pPhones, ", "),
			statusName,
		})
	}

	return sheetTabPayload{
		Name: SheetTabPlayers,
		Headers: []string{
			"Player ID",
			"Full Name",
			"Age Category",
			"Position",
			"Jersey #",
			"Player Type",
			"Billing Plan",
			"Parent Name",
			"Parent Email",
			"Parent Phone",
			"Status",
		},
		Rows: rows,
	}
}

func buildPlayerAttendanceSheet() sheetTabPayload {
	db := database.Get()
	var records []models.PlayerAttendance
	db.Preload("Session").
		Preload("Player").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = player_attendance.session_id").
		Order("training_sessions.session_date DESC, player_attendance.attendance_id DESC").
		Find(&records)

	refMap := getRefMap()
	rows := make([][]interface{}, 0, len(records))
	for _, r := range records {
		sessDate, sessTitle, venue := "", "", ""
		if r.Session != nil {
			sessDate = r.Session.SessionDate
			if len(sessDate) >= 10 {
				sessDate = sessDate[:10]
			}
			sessTitle = r.Session.Title
			venue = utils.CleanVenueDisplay(r.Session.Venue)
		}
		playerName, ageCat := fmt.Sprintf("Player #%d", r.PlayerID), ""
		if r.Player != nil {
			playerName = strings.TrimSpace(r.Player.FirstName + " " + r.Player.LastName)
			if r.Player.AgeCategoryID != nil {
				ageCat = refMap[*r.Player.AgeCategoryID]
			}
		}
		statusName := ""
		if r.Status != nil {
			statusName = r.Status.Details
		} else if r.StatusID != nil {
			statusName = refMap[*r.StatusID]
		}
		checkIn := ""
		if r.CheckInTime != nil {
			checkIn = r.CheckInTime.In(manilaTZ).Format("2006-01-02 15:04")
		}
		rows = append(rows, []interface{}{
			sessDate,
			sessTitle,
			venue,
			playerName,
			ageCat,
			statusName,
			checkIn,
			strings.TrimSpace(r.Remarks),
		})
	}

	return sheetTabPayload{
		Name: SheetTabPlayerAttendance,
		Headers: []string{
			"Date",
			"Session",
			"Venue",
			"Player",
			"Age Category",
			"Status",
			"Check-In (PHT)",
			"Remarks",
		},
		Rows: rows,
	}
}

func buildCoachAttendanceSheet() sheetTabPayload {
	db := database.Get()
	var records []models.CoachAttendance
	db.Preload("Session").
		Preload("Coach.Profile").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = coach_attendance.session_id").
		Order("training_sessions.session_date DESC, coach_attendance.coach_attendance_id DESC").
		Find(&records)

	refMap := getRefMap()
	rows := make([][]interface{}, 0, len(records))
	for _, r := range records {
		sessDate, sessTitle, venue := "", "", ""
		if r.Session != nil {
			sessDate = r.Session.SessionDate
			if len(sessDate) >= 10 {
				sessDate = sessDate[:10]
			}
			sessTitle = r.Session.Title
			venue = utils.CleanVenueDisplay(r.Session.Venue)
		}
		coachName := fmt.Sprintf("Coach #%d", r.CoachUserID)
		if r.Coach != nil {
			coachName = r.Coach.Username
			if r.Coach.Profile != nil {
				if n := strings.TrimSpace(r.Coach.Profile.FirstName + " " + r.Coach.Profile.LastName); n != "" {
					coachName = n
				}
			}
		}
		statusName := ""
		if r.Status != nil {
			statusName = r.Status.Details
		} else if r.StatusID != nil {
			statusName = refMap[*r.StatusID]
		}
		checkIn := ""
		if r.CheckInTime != nil {
			checkIn = r.CheckInTime.In(manilaTZ).Format("2006-01-02 15:04")
		}
		rows = append(rows, []interface{}{
			sessDate,
			sessTitle,
			venue,
			coachName,
			statusName,
			checkIn,
			strings.TrimSpace(r.Remarks),
		})
	}

	return sheetTabPayload{
		Name: SheetTabCoachAttendance,
		Headers: []string{
			"Date",
			"Session",
			"Venue",
			"Coach",
			"Status",
			"Check-In (PHT)",
			"Remarks",
		},
		Rows: rows,
	}
}

func buildSOASheet() sheetTabPayload {
	db := database.Get()
	var soas []models.StatementOfAccount
	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items").
		Order("due_date DESC, soa_id DESC").
		Find(&soas)

	refMap := getRefMap()
	todayISO := todayManilaISO()
	rows := make([][]interface{}, 0, len(soas))

	for _, s := range soas {
		playerName, ageCat, playerType := fmt.Sprintf("Player #%d", s.PlayerID), "", "Regular"
		if s.Player != nil {
			playerName = strings.TrimSpace(s.Player.FirstName + " " + s.Player.LastName)
			if s.Player.AgeCategoryID != nil {
				ageCat = refMap[*s.Player.AgeCategoryID]
			}
			if s.Player.IsScholar {
				playerType = "Full Scholar"
			} else if s.Player.IsGuest {
				playerType = "Guest"
			}
		}
		parentName := ""
		if s.Parent != nil {
			parentName = s.Parent.Username
			if s.Parent.Profile != nil {
				if n := strings.TrimSpace(s.Parent.Profile.FirstName + " " + s.Parent.Profile.LastName); n != "" {
					parentName = n
				}
			}
		}
		dueDate := s.DueDate
		if len(dueDate) >= 10 {
			dueDate = dueDate[:10]
		}
		statusName := ""
		if s.Status != nil {
			statusName = s.Status.Details
		} else if s.StatusID != nil {
			statusName = refMap[*s.StatusID]
		}
		if s.Balance > 0 && s.AmountPaid <= 0 && dueDate != "" && dueDate < todayISO && strings.EqualFold(statusName, "Unpaid") {
			statusName = "Overdue"
		}

		itemSummary := make([]string, 0, len(s.Items))
		for _, it := range s.Items {
			itemSummary = append(itemSummary, fmt.Sprintf("%s (%.2f)", it.Description, it.Amount))
		}

		emailStatus := "Not Emailed"
		if sentAt := resolveSOAEffectiveEmailSentAt(s); sentAt != nil {
			emailStatus = "Emailed (" + sentAt.In(manilaTZ).Format("2006-01-02 15:04") + ")"
		}

		rows = append(rows, []interface{}{
			s.SOANumber,
			s.BillingPeriod,
			dueDate,
			playerName,
			ageCat,
			playerType,
			parentName,
			strings.Join(itemSummary, "; "),
			s.TotalAmount,
			s.AmountPaid,
			s.Balance,
			statusName,
			emailStatus,
			strings.TrimSpace(s.Notes),
		})
	}

	return sheetTabPayload{
		Name: SheetTabSOA,
		Headers: []string{
			"SOA #",
			"Billing Period",
			"Due Date",
			"Player",
			"Age Category",
			"Player Type",
			"Parent",
			"Itemized Charges",
			"Total (PHP)",
			"Paid (PHP)",
			"Balance (PHP)",
			"Status",
			"Email Sent",
			"Notes",
		},
		Rows: rows,
	}
}

func buildPaymentsSheet() sheetTabPayload {
	db := database.Get()
	var payments []models.SOAPayment
	db.Preload("PaymentMethod").Order("paid_at DESC, payment_id DESC").Find(&payments)

	soaMap := make(map[int]models.StatementOfAccount)
	if len(payments) > 0 {
		var soas []models.StatementOfAccount
		db.Preload("Player").Preload("Parent.Profile").Find(&soas)
		for _, s := range soas {
			soaMap[s.SOAID] = s
		}
	}

	refMap := getRefMap()
	rows := make([][]interface{}, 0, len(payments))
	for _, pay := range payments {
		soaNum, playerName, parentName := fmt.Sprintf("SOA #%d", pay.SOAID), "", ""
		if soa, ok := soaMap[pay.SOAID]; ok {
			soaNum = soa.SOANumber
			if soa.Player != nil {
				playerName = strings.TrimSpace(soa.Player.FirstName + " " + soa.Player.LastName)
			}
			if soa.Parent != nil {
				parentName = soa.Parent.Username
				if soa.Parent.Profile != nil {
					if n := strings.TrimSpace(soa.Parent.Profile.FirstName + " " + soa.Parent.Profile.LastName); n != "" {
						parentName = n
					}
				}
			}
		}
		methodName := ""
		if pay.PaymentMethod != nil {
			methodName = pay.PaymentMethod.Details
		} else if pay.PaymentMethodID != nil {
			methodName = refMap[*pay.PaymentMethodID]
		}
		verified := "Pending"
		if pay.VerifiedBy != nil && *pay.VerifiedBy > 0 {
			verified = "Verified"
		}
		rows = append(rows, []interface{}{
			pay.PaymentID,
			soaNum,
			playerName,
			parentName,
			pay.AmountPaid,
			methodName,
			strings.TrimSpace(pay.ReferenceNumber),
			verified,
			pay.PaidAt.In(manilaTZ).Format("2006-01-02 15:04"),
		})
	}

	return sheetTabPayload{
		Name: SheetTabPayments,
		Headers: []string{
			"Payment ID",
			"SOA #",
			"Player",
			"Parent",
			"Amount Paid (PHP)",
			"Method",
			"Reference #",
			"Verification",
			"Paid At (PHT)",
		},
		Rows: rows,
	}
}

func buildTournamentsSheet() sheetTabPayload {
	db := database.Get()
	var tournaments []models.Tournament
	db.Preload("Status").Preload("Rosters").Order("start_date DESC, tournament_id DESC").Find(&tournaments)

	refMap := getRefMap()
	rows := make([][]interface{}, 0, len(tournaments))
	for _, t := range tournaments {
		statusName := ""
		if t.Status != nil {
			statusName = t.Status.Details
		} else if t.StatusID != nil {
			statusName = refMap[*t.StatusID]
		}
		catLabels := getTournamentCategoryLabels(t, refMap)
		confirmed, declined, pending := 0, 0, 0
		for _, r := range t.Rosters {
			if r.ParentConsent {
				confirmed++
			} else if strings.Contains(strings.ToLower(r.Remarks), "declin") {
				declined++
			} else {
				pending++
			}
		}
		rows = append(rows, []interface{}{
			t.TournamentID,
			t.Title,
			formatTournamentDateRange(t.StartDate, t.EndDate),
			utils.CleanVenueDisplay(t.Venue),
			strings.Join(catLabels, ", "),
			t.RegistrationFee,
			statusName,
			len(t.Rosters),
			confirmed,
			declined,
			pending,
		})
	}

	return sheetTabPayload{
		Name: SheetTabTournaments,
		Headers: []string{
			"Tournament ID",
			"Title",
			"Date(s)",
			"Venue",
			"Age Groups",
			"Reg Fee (PHP)",
			"Status",
			"Lineup Total",
			"Confirmed",
			"Declined",
			"Pending",
		},
		Rows: rows,
	}
}

func buildTournamentRosterSheet() sheetTabPayload {
	db := database.Get()
	var rosters []models.TournamentRoster
	db.Preload("Player").Order("tournament_id DESC, roster_id ASC").Find(&rosters)

	var tournaments []models.Tournament
	db.Find(&tournaments)
	tMap := make(map[int]models.Tournament, len(tournaments))
	for _, t := range tournaments {
		tMap[t.TournamentID] = t
	}

	parentMap := loadPrimaryParentsByPlayer()
	refMap := getRefMap()

	rows := make([][]interface{}, 0, len(rosters))
	for _, r := range rosters {
		tTitle, tStart := fmt.Sprintf("Tournament #%d", r.TournamentID), ""
		if t, ok := tMap[r.TournamentID]; ok {
			tTitle = t.Title
			tStart = t.StartDate
			if len(tStart) >= 10 {
				tStart = tStart[:10]
			}
		}
		playerName, ageCat := fmt.Sprintf("Player #%d", r.PlayerID), ""
		var jersey interface{} = ""
		if r.Player != nil {
			playerName = strings.TrimSpace(r.Player.FirstName + " " + r.Player.LastName)
			if r.Player.AgeCategoryID != nil {
				ageCat = refMap[*r.Player.AgeCategoryID]
			}
			if r.Player.JerseyNumber != nil {
				jersey = *r.Player.JerseyNumber
			}
		}
		parentName := ""
		if pr, ok := parentMap[r.PlayerID]; ok {
			parentName = pr.Name
		}
		consentStatus := "Pending"
		if r.ParentConsent {
			consentStatus = "Confirmed"
		} else if strings.Contains(strings.ToLower(r.Remarks), "declin") {
			consentStatus = "Declined"
		}
		rows = append(rows, []interface{}{
			tTitle,
			tStart,
			playerName,
			ageCat,
			jersey,
			parentName,
			consentStatus,
			strings.TrimSpace(r.Remarks),
		})
	}

	return sheetTabPayload{
		Name: SheetTabTournamentRoster,
		Headers: []string{
			"Tournament",
			"Start Date",
			"Player",
			"Age Category",
			"Jersey #",
			"Parent",
			"Consent Status",
			"Remarks",
		},
		Rows: rows,
	}
}

func syncTabsToGoogleSheets(tabs []string) (map[string]int, error) {
	webhookURL := sheetsWebhookURL()
	if webhookURL == "" {
		return nil, errors.New("GOOGLE_SHEETS_WEBHOOK_URL is not configured")
	}

	sheetsFlushMu.Lock()
	defer sheetsFlushMu.Unlock()

	payloads := make([]sheetTabPayload, 0, len(tabs))
	rowCounts := make(map[string]int, len(tabs))
	for _, name := range tabs {
		p := buildSheetTabData(name)
		payloads = append(payloads, p)
		rowCounts[name] = len(p.Rows)
	}

	body := map[string]interface{}{
		"secret":    sheetsWebhookSecret(),
		"synced_at": time.Now().In(manilaTZ).Format("2006-01-02 15:04:05 PHT"),
		"sheets":    payloads,
	}

	rawBytes, err := json.Marshal(body)
	if err != nil {
		return rowCounts, err
	}

	req, err := http.NewRequest("POST", webhookURL, bytes.NewBuffer(rawBytes))
	if err != nil {
		return rowCounts, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		sheetsMu.Lock()
		sheetsLastError = err.Error()
		sheetsMu.Unlock()
		return rowCounts, err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed map[string]interface{}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		errMsg := fmt.Sprintf("google sheets webhook returned non-JSON (HTTP %d) — check Execute as=Me & Who has access=Anyone", resp.StatusCode)
		sheetsMu.Lock()
		sheetsLastError = errMsg
		sheetsMu.Unlock()
		return rowCounts, errors.New(errMsg)
	}

	if okVal, _ := parsed["ok"].(bool); !okVal {
		msg, _ := parsed["error"].(string)
		if msg == "" {
			msg = "google sheets webhook rejected sync payload"
		}
		sheetsMu.Lock()
		sheetsLastError = msg
		sheetsMu.Unlock()
		return rowCounts, errors.New(msg)
	}

	now := time.Now().In(manilaTZ)
	sheetsMu.Lock()
	sheetsLastSyncAt = &now
	sheetsLastError = ""
	sheetsMu.Unlock()

	return rowCounts, nil
}

func SheetsRealtimeSyncMiddleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		err := c.Next()
		if !IsGoogleSheetsConfigured() {
			return err
		}

		method := c.Method()
		if method != fiber.MethodPost && method != fiber.MethodPut && method != fiber.MethodPatch && method != fiber.MethodDelete {
			return err
		}

		status := c.Response().StatusCode()
		if status < 200 || status >= 300 {
			return err
		}

		path := strings.ToLower(strings.TrimSpace(c.Path()))
		switch {
		case strings.HasPrefix(path, "/api/sheets"):
			return err
		case strings.HasPrefix(path, "/api/players"),
			strings.HasPrefix(path, "/api/parents"):
			ScheduleSheetsSync(SheetTabPlayers)
		case strings.HasPrefix(path, "/api/users"),
			strings.HasPrefix(path, "/api/auth/verify-otp"):
			ScheduleSheetsSync(SheetTabPlayers, SheetTabCoachAttendance)
		case strings.HasPrefix(path, "/api/sessions"):
			ScheduleSheetsSync(SheetTabPlayerAttendance, SheetTabCoachAttendance)
		case strings.HasPrefix(path, "/api/attendance/coaches"):
			ScheduleSheetsSync(SheetTabCoachAttendance)
		case strings.HasPrefix(path, "/api/attendance"):
			ScheduleSheetsSync(SheetTabPlayerAttendance)
		case strings.HasPrefix(path, "/api/soa/fees"):
			ScheduleSheetsSync(SheetTabPlayers)
		case strings.HasPrefix(path, "/api/soa"):
			ScheduleSheetsSync(SheetTabSOA, SheetTabPayments)
		case strings.HasPrefix(path, "/api/tournaments"):
			ScheduleSheetsSync(SheetTabTournaments, SheetTabTournamentRoster)
		}

		return err
	}
}

func GetSheetsSyncStatus(c *fiber.Ctx) error {
	sheetsMu.Lock()
	var lastSync interface{}
	if sheetsLastSyncAt != nil {
		lastSync = sheetsLastSyncAt.Format("2006-01-02 15:04:05 PHT")
	}
	lastErr := sheetsLastError
	sheetsMu.Unlock()

	return c.JSON(fiber.Map{
		"configured":      IsGoogleSheetsConfigured(),
		"spreadsheet_url": sheetsSpreadsheetURL(),
		"last_synced_at":  lastSync,
		"last_error":      lastErr,
		"tabs":            allSheetTabs,
	})
}

func SyncAllToGoogleSheets(c *fiber.Ctx) error {
	if !IsGoogleSheetsConfigured() {
		return c.Status(503).JSON(fiber.Map{
			"error": "GOOGLE_SHEETS_WEBHOOK_URL is not configured in server environment variables.",
		})
	}

	var req struct {
		Tabs []string `json:"tabs"`
	}
	_ = c.BodyParser(&req)

	targetTabs := allSheetTabs
	if len(req.Tabs) > 0 {
		filtered := make([]string, 0, len(req.Tabs))
		for _, raw := range req.Tabs {
			for _, canonical := range allSheetTabs {
				if strings.EqualFold(strings.TrimSpace(raw), canonical) {
					filtered = append(filtered, canonical)
					break
				}
			}
		}
		if len(filtered) > 0 {
			targetTabs = filtered
		}
	}

	rowCounts, err := syncTabsToGoogleSheets(targetTabs)
	if err != nil {
		return c.Status(502).JSON(fiber.Map{
			"error": "Failed to sync to Google Sheets: " + err.Error(),
		})
	}

	RecordAuditLog(c, "manual_sheets_sync", "sheets", nil, fiber.Map{
		"synced_tabs": targetTabs,
		"row_counts":  rowCounts,
	})

	return c.JSON(fiber.Map{
		"message":         fmt.Sprintf("Synced %d tab(s) to Google Sheets.", len(targetTabs)),
		"synced_tabs":     targetTabs,
		"row_counts":      rowCounts,
		"spreadsheet_url": sheetsSpreadsheetURL(),
	})
}
