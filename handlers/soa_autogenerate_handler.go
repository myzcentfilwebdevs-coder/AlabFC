package handlers

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

type playerAttendanceMonthStats struct {
	Present  int
	Late     int
	Attended int
}

type autoSOAPlayerPreview struct {
	PlayerID            int     `json:"player_id"`
	PlayerName          string  `json:"player_name"`
	AgeCategory         string  `json:"age_category"`
	JerseyNumber        *int    `json:"jersey_number"`
	IsScholar           bool    `json:"is_scholar"`
	IsGuest             bool    `json:"is_guest"`
	PlayerType          string  `json:"player_type"`
	ParentUserID        *int    `json:"parent_user_id"`
	ParentName          string  `json:"parent_name"`
	ParentEmail         string  `json:"parent_email"`
	SavedTrainingFeeID  *int    `json:"saved_training_fee_id"`
	Mode                string  `json:"mode"`
	FeeID               *int    `json:"fee_id"`
	FeeName             string  `json:"fee_name"`
	BundleSessions      *int    `json:"bundle_sessions"`
	PresentCount        int     `json:"present_count"`
	LateCount           int     `json:"late_count"`
	AttendedSessions    int     `json:"attended_sessions"`
	Rate                float64 `json:"rate"`
	ComputedAmount      float64 `json:"computed_amount"`
	ComputedDescription string  `json:"computed_description"`
	AlreadyHasSOA       bool    `json:"already_has_soa"`
	ExistingSOANumber   string  `json:"existing_soa_number"`
}

func resolveMonthWindow(rawMonth string) (monthKey, billingPeriod, startISO, endISO, defaultDueISO string, err error) {
	now := time.Now().In(manilaTZ)
	m := strings.TrimSpace(rawMonth)
	if m == "" {
		m = now.Format("2006-01")
	}
	t, parseErr := time.ParseInLocation("2006-01", m, manilaTZ)
	if parseErr != nil {
		return "", "", "", "", "", fmt.Errorf("invalid month format (use YYYY-MM)")
	}
	firstDay := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, manilaTZ)
	lastDay := firstDay.AddDate(0, 1, -1)

	due := lastDay
	if now.After(lastDay) {
		due = now.AddDate(0, 0, 7)
	}

	return firstDay.Format("2006-01"),
		firstDay.Format("January 2006"),
		firstDay.Format("2006-01-02"),
		lastDay.Format("2006-01-02"),
		due.Format("2006-01-02"),
		nil
}

func loadMonthlyAttendanceCounts(startISO, endISO string) map[int]playerAttendanceMonthStats {
	db := database.Get()
	presentID := 32
	if seq := getRefSeqnumByName("Present"); seq != nil {
		presentID = *seq
	}
	lateID := 34
	if seq := getRefSeqnumByName("Late"); seq != nil {
		lateID = *seq
	}

	var rows []struct {
		PlayerID int
		StatusID int
	}
	db.Table("player_attendance").
		Select("player_attendance.player_id, player_attendance.status_id").
		Joins("JOIN training_sessions ON training_sessions.session_id = player_attendance.session_id").
		Where("training_sessions.session_date >= ? AND training_sessions.session_date <= ?", startISO, endISO).
		Where("player_attendance.status_id IN ?", []int{presentID, lateID}).
		Scan(&rows)

	stats := make(map[int]playerAttendanceMonthStats)
	for _, r := range rows {
		st := stats[r.PlayerID]
		if r.StatusID == presentID {
			st.Present++
		} else if r.StatusID == lateID {
			st.Late++
		}
		st.Attended = st.Present + st.Late
		stats[r.PlayerID] = st
	}
	return stats
}

func loadPrimaryParentsByPlayer() map[int]struct {
	UserID int
	Name   string
	Email  string
} {
	db := database.Get()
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

	out := make(map[int]struct {
		UserID int
		Name   string
		Email  string
	})
	for _, l := range links {
		if _, exists := out[l.PlayerID]; exists {
			continue
		}
		u, ok := userMap[l.ParentUserID]
		if !ok {
			continue
		}
		name := u.Username
		if u.Profile != nil {
			if n := strings.TrimSpace(u.Profile.FirstName + " " + u.Profile.LastName); n != "" {
				name = n
			}
		}
		out[l.PlayerID] = struct {
			UserID int
			Name   string
			Email  string
		}{
			UserID: u.UserID,
			Name:   name,
			Email:  strings.TrimSpace(u.Email),
		}
	}
	return out
}

func computeAutoSOAForPlayer(
	p models.Player,
	att playerAttendanceMonthStats,
	feeMap map[int]models.SOAFee,
	defaultPerSessionFee *models.SOAFee,
	fallbackPerSessionRate float64,
	overrideMode string,
	overrideFeeID *int,
) (mode string, feeID *int, feeName string, bundleSessions *int, rate float64, amount float64, description string) {
	reqMode := strings.ToLower(strings.TrimSpace(overrideMode))

	if reqMode == "" {
		if p.IsScholar {
			reqMode = "scholar"
		} else if p.TrainingFeeID != nil && *p.TrainingFeeID > 0 {
			if f, ok := feeMap[*p.TrainingFeeID]; ok && f.IsActive {
				bt := normalizeFeeBillingType(f.BillingType, f.Sessions)
				if bt == "bundle" || bt == "fixed" {
					reqMode = "bundle"
				} else {
					reqMode = "per_session"
				}
			} else {
				reqMode = "per_session"
			}
		} else {
			reqMode = "per_session"
		}
	}

	switch reqMode {
	case "scholar":
		return "scholar", nil, "Full Scholar", nil, 0, 0, "Monthly Training Fee (Full Scholar — Waived)"

	case "bundle":
		var chosen *models.SOAFee
		if overrideFeeID != nil && *overrideFeeID > 0 {
			if f, ok := feeMap[*overrideFeeID]; ok {
				copyF := f
				chosen = &copyF
			}
		}
		if chosen == nil && p.TrainingFeeID != nil && *p.TrainingFeeID > 0 {
			if f, ok := feeMap[*p.TrainingFeeID]; ok {
				copyF := f
				chosen = &copyF
			}
		}
		if chosen != nil {
			fid := chosen.FeeID
			amt := math.Round(chosen.Fee*100) / 100
			desc := fmt.Sprintf("%s (Fixed Bundle)", chosen.Name)
			if chosen.Sessions != nil && *chosen.Sessions > 0 {
				desc = fmt.Sprintf("%s (Fixed Bundle — %d sessions)", chosen.Name, *chosen.Sessions)
			}
			return "bundle", &fid, chosen.Name, chosen.Sessions, amt, amt, desc
		}
		// Fallback to per_session if bundle fee was deleted
		reqMode = "per_session"
	}

	// Per-session computation: attended_sessions * rate
	var psFee *models.SOAFee
	isExplicitPSFee := false
	if overrideFeeID != nil && *overrideFeeID > 0 {
		if f, ok := feeMap[*overrideFeeID]; ok && normalizeFeeBillingType(f.BillingType, f.Sessions) == "per_session" {
			copyF := f
			psFee = &copyF
			isExplicitPSFee = true
		}
	}
	if psFee == nil && p.TrainingFeeID != nil && *p.TrainingFeeID > 0 {
		if f, ok := feeMap[*p.TrainingFeeID]; ok && f.IsActive && normalizeFeeBillingType(f.BillingType, f.Sessions) == "per_session" {
			copyF := f
			psFee = &copyF
			isExplicitPSFee = true
		}
	}
	if psFee == nil && defaultPerSessionFee != nil {
		psFee = defaultPerSessionFee
	}

	psRate := fallbackPerSessionRate
	psName := "Per Session Training"
	var psID *int
	if psFee != nil {
		fid := psFee.FeeID
		psID = &fid
		psName = psFee.Name
		if isExplicitPSFee || psRate <= 0 {
			psRate = psFee.Fee
		}
	}
	psRate = math.Max(0, math.Round(psRate*100)/100)
	total := math.Round(float64(att.Attended)*psRate*100) / 100
	desc := fmt.Sprintf("%s (%d attended x PHP %.2f)", psName, att.Attended, psRate)

	return "per_session", psID, psName, nil, psRate, total, desc
}

func loadActiveFeeGroups(perSessionFeeIDParam int) (
	feeMap map[int]models.SOAFee,
	bundles []fiber.Map,
	perSessionList []fiber.Map,
	extraFees []fiber.Map,
	defaultPerSession *models.SOAFee,
) {
	feeMap = make(map[int]models.SOAFee)
	bundles = make([]fiber.Map, 0)
	perSessionList = make([]fiber.Map, 0)
	extraFees = make([]fiber.Map, 0)

	if !hasSOAFeesTable() {
		return feeMap, bundles, perSessionList, extraFees, nil
	}

	var fees []models.SOAFee
	database.Get().Where("is_active = ?", true).Order("fee_id ASC").Find(&fees)

	for _, f := range fees {
		bt := normalizeFeeBillingType(f.BillingType, f.Sessions)
		f.BillingType = bt
		feeMap[f.FeeID] = f

		switch bt {
		case "bundle":
			bundles = append(bundles, formatSOAFee(f))
		case "per_session":
			perSessionList = append(perSessionList, formatSOAFee(f))
			if perSessionFeeIDParam > 0 && f.FeeID == perSessionFeeIDParam {
				copyF := f
				defaultPerSession = &copyF
			} else if defaultPerSession == nil {
				copyF := f
				defaultPerSession = &copyF
			}
		default:
			extraFees = append(extraFees, formatSOAFee(f))
		}
	}

	return feeMap, bundles, perSessionList, extraFees, defaultPerSession
}

func PreviewAutoGenerateSOA(c *fiber.Ctx) error {
	monthKey, billingPeriod, startISO, endISO, defaultDueISO, err := resolveMonthWindow(c.Query("month"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if bp := strings.TrimSpace(c.Query("billing_period")); bp != "" {
		billingPeriod = bp
	}

	perSessionFeeID, _ := strconv.Atoi(strings.TrimSpace(c.Query("per_session_fee_id")))
	fallbackRate := 0.0
	if rawRate := strings.TrimSpace(c.Query("per_session_rate")); rawRate != "" {
		if f, err := strconv.ParseFloat(rawRate, 64); err == nil && f >= 0 {
			fallbackRate = f
		}
	}

	feeMap, bundles, perSessionList, extraFees, defaultPerSession := loadActiveFeeGroups(perSessionFeeID)

	db := database.Get()
	playerQ := db.Model(&models.Player{}).Where("status_id = ? OR status_id IS NULL", models.RefAccountActive)
	if ageCat := strings.TrimSpace(c.Query("age_category")); ageCat != "" && !strings.EqualFold(ageCat, "all") {
		if seq := getRefSeqnumByName(ageCat); seq != nil {
			playerQ = playerQ.Where("age_category_id = ?", *seq)
		}
	}
	if search := strings.TrimSpace(c.Query("search")); search != "" {
		like := "%" + search + "%"
		playerQ = playerQ.Where(
			"TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')) ILIKE ?",
			like,
		)
	}

	var players []models.Player
	playerQ.Order("last_name ASC, first_name ASC").Find(&players)

	var existingSOAs []models.StatementOfAccount
	db.Where("LOWER(billing_period) = LOWER(?)", billingPeriod).Find(&existingSOAs)
	existingByPlayer := make(map[int]string, len(existingSOAs))
	for _, s := range existingSOAs {
		existingByPlayer[s.PlayerID] = s.SOANumber
	}

	attMap := loadMonthlyAttendanceCounts(startISO, endISO)
	parentMap := loadPrimaryParentsByPlayer()
	refMap := getRefMap()

		rows := make([]autoSOAPlayerPreview, 0, len(players))
	readyCount := 0
	alreadyBilledCount := 0
	scholarCount := 0
	guestCount := 0
	bundleCount := 0
	perSessionCount := 0
	totalEstimated := 0.0

	for _, p := range players {
		ageCat := ""
		if p.AgeCategoryID != nil {
			ageCat = refMap[*p.AgeCategoryID]
		}
		att := attMap[p.PlayerID]
		mode, feeID, feeName, bundleSess, rate, amt, desc := computeAutoSOAForPlayer(
			p, att, feeMap, defaultPerSession, fallbackRate, "", nil,
		)

		existingNum, hasSOA := existingByPlayer[p.PlayerID]
		if hasSOA {
			alreadyBilledCount++
		} else {
			readyCount++
			totalEstimated += amt
		}
		switch mode {
		case "scholar":
			scholarCount++
		case "bundle":
			bundleCount++
		default:
			perSessionCount++
		}

		var parentUID *int
		parentName, parentEmail := "", ""
		if pr, ok := parentMap[p.PlayerID]; ok {
			uid := pr.UserID
			parentUID = &uid
			parentName = pr.Name
			parentEmail = pr.Email
		}

		isGuest := p.IsGuest && !p.IsScholar
		playerType := "Regular"
		if p.IsScholar {
			playerType = "Full Scholar"
		} else if isGuest {
			playerType = "Guest"
			guestCount++
		}

		rows = append(rows, autoSOAPlayerPreview{
			PlayerID:            p.PlayerID,
			PlayerName:          strings.TrimSpace(p.FirstName + " " + p.LastName),
			AgeCategory:         ageCat,
			JerseyNumber:        p.JerseyNumber,
			IsScholar:           p.IsScholar,
			IsGuest:             isGuest,
			PlayerType:          playerType,
			ParentUserID:        parentUID,
			ParentName:          parentName,
			ParentEmail:         parentEmail,
			SavedTrainingFeeID:  p.TrainingFeeID,
			Mode:                mode,
			FeeID:               feeID,
			FeeName:             feeName,
			BundleSessions:      bundleSess,
			PresentCount:        att.Present,
			LateCount:           att.Late,
			AttendedSessions:    att.Attended,
			Rate:                rate,
			ComputedAmount:      amt,
			ComputedDescription: desc,
			AlreadyHasSOA:       hasSOA,
			ExistingSOANumber:   existingNum,
		})
	}

	var defaultPSPayload interface{}
	effectiveRate := fallbackRate
	if defaultPerSession != nil {
		defaultPSPayload = formatSOAFee(*defaultPerSession)
		if effectiveRate <= 0 {
			effectiveRate = defaultPerSession.Fee
		}
	}

	return c.JSON(fiber.Map{
		"month":                      monthKey,
		"billing_period":             billingPeriod,
		"start_date":                 startISO,
		"end_date":                   endISO,
		"default_due_date":           defaultDueISO,
		"default_per_session_fee":    defaultPSPayload,
		"default_per_session_rate":   effectiveRate,
		"available_bundles":          bundles,
		"available_per_session_fees": perSessionList,
		"available_extra_fees":       extraFees,
		"summary": fiber.Map{
			"total_players":          len(rows),
			"ready_count":            readyCount,
			"already_billed_count":   alreadyBilledCount,
			"scholar_count":          scholarCount,
			"guest_count":            guestCount,
			"bundle_count":           bundleCount,
			"per_session_count":      perSessionCount,
			"total_estimated_amount": math.Round(totalEstimated*100) / 100,
		},
		"rows": rows,
	})
}

func AutoGenerateSOAs(c *fiber.Ctx) error {
	type playerOverride struct {
		PlayerID         int            `json:"player_id"`
		Mode             string         `json:"mode"`
		FeeID            *int           `json:"fee_id"`
		SavePlanToPlayer bool           `json:"save_plan_to_player"`
		ExtraItems       []soaItemInput `json:"extra_items"`
	}

	var req struct {
		Month              string           `json:"month"`
		BillingPeriod      string           `json:"billing_period"`
		DueDate            string           `json:"due_date"`
		Notes              string           `json:"notes"`
		PerSessionFeeID    int              `json:"per_session_fee_id"`
		PerSessionRate     float64          `json:"per_session_rate"`
		SkipExisting       *bool            `json:"skip_existing"`
		SkipZeroNonScholar *bool            `json:"skip_zero_non_scholar"`
		SendEmail          *bool            `json:"send_email"`
		Players            []playerOverride `json:"players"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	monthKey, defaultPeriod, startISO, endISO, defaultDueISO, err := resolveMonthWindow(req.Month)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	billingPeriod := strings.TrimSpace(req.BillingPeriod)
	if billingPeriod == "" {
		billingPeriod = defaultPeriod
	}
	dueDate := strings.TrimSpace(req.DueDate)
	if dueDate == "" {
		dueDate = defaultDueISO
	}

	skipExisting := true
	if req.SkipExisting != nil {
		skipExisting = *req.SkipExisting
	}
	skipZeroNonScholar := len(req.Players) == 0
	if req.SkipZeroNonScholar != nil {
		skipZeroNonScholar = *req.SkipZeroNonScholar
	}
	// Auto-generate defaults to NO immediate email — Admin sends manually when ready.
	shouldEmail := false
	if req.SendEmail != nil {
		shouldEmail = *req.SendEmail
	}

	feeMap, _, _, _, defaultPerSession := loadActiveFeeGroups(req.PerSessionFeeID)
	attMap := loadMonthlyAttendanceCounts(startISO, endISO)
	parentMap := loadPrimaryParentsByPlayer()
	db := database.Get()

	var targetPlayers []models.Player
	overrideByPlayer := make(map[int]playerOverride)

	if len(req.Players) > 0 {
		ids := make([]int, 0, len(req.Players))
		for _, po := range req.Players {
			if po.PlayerID > 0 {
				ids = append(ids, po.PlayerID)
				overrideByPlayer[po.PlayerID] = po
			}
		}
		if len(ids) == 0 {
			return c.Status(400).JSON(fiber.Map{"error": "No valid player_ids provided"})
		}
		db.Where("player_id IN ?", ids).Order("last_name ASC, first_name ASC").Find(&targetPlayers)
	} else {
		db.Where("status_id = ? OR status_id IS NULL", models.RefAccountActive).
			Order("last_name ASC, first_name ASC").
			Find(&targetPlayers)
	}

	existingByPlayer := make(map[int]bool)
	if skipExisting {
		var existing []models.StatementOfAccount
		db.Select("player_id").Where("LOWER(billing_period) = LOWER(?)", billingPeriod).Find(&existing)
		for _, s := range existing {
			existingByPlayer[s.PlayerID] = true
		}
	}

	catalogReady := hasSOAFeesTable()
	hasTrainingFeeCol := dbHasColumn("players", "training_fee_id")
	soaOmit := soaOmitMissingColumns()
	refMap := getRefMap()

	createdIDs := make([]int, 0)
	createdPayloads := make([]fiber.Map, 0)
	skippedExisting := 0
	skippedZero := 0
	emailsQueued := 0

	for _, p := range targetPlayers {
		if skipExisting && existingByPlayer[p.PlayerID] {
			skippedExisting++
			continue
		}

		ov, hasOv := overrideByPlayer[p.PlayerID]
		mode, feeID, _, _, _, amt, desc := computeAutoSOAForPlayer(
			p,
			attMap[p.PlayerID],
			feeMap,
			defaultPerSession,
			req.PerSessionRate,
			ov.Mode,
			ov.FeeID,
		)

		if hasOv && ov.SavePlanToPlayer && hasTrainingFeeCol && !p.IsScholar {
			var newPlanID *int
			if (mode == "bundle" || mode == "per_session") && ov.FeeID != nil && *ov.FeeID > 0 {
				v := *ov.FeeID
				newPlanID = &v
			} else if mode == "bundle" && feeID != nil && *feeID > 0 {
				v := *feeID
				newPlanID = &v
			} else {
				newPlanID = nil
			}
			db.Model(&models.Player{}).Where("player_id = ?", p.PlayerID).Update("training_fee_id", newPlanID)
		}

		items := make([]models.SOAItem, 0, 1+len(ov.ExtraItems))
		ftTraining := models.RefFeeMonthlyTraining
		items = append(items, models.SOAItem{
			FeeTypeID:   &ftTraining,
			Description: desc,
			Amount:      amt,
		})

		totalAmount := amt
		for _, ex := range ov.ExtraItems {
			exDesc, exAmt, exFT := resolveSOAItemInput(ex, catalogReady)
			if exDesc == "" {
				continue
			}
			totalAmount += exAmt
			items = append(items, models.SOAItem{
				FeeTypeID:    exFT,
				TournamentID: ex.TournamentID,
				Description:  exDesc,
				Amount:       exAmt,
			})
		}

		totalAmount = math.Round(totalAmount*100) / 100
		if skipZeroNonScholar && totalAmount <= 0 && mode != "scholar" {
			skippedZero++
			continue
		}

		var parentID *int
		if pr, ok := parentMap[p.PlayerID]; ok && pr.UserID > 0 {
			uid := pr.UserID
			parentID = &uid
		}

		statusID := models.RefSOAUnpaid
		if totalAmount <= 0 {
			statusID = models.RefSOAPaid
		}

		soa := models.StatementOfAccount{
			SOANumber:     buildSOANumber(p.PlayerID),
			PlayerID:      p.PlayerID,
			ParentUserID:  parentID,
			BillingPeriod: billingPeriod,
			DueDate:       dueDate,
			TotalAmount:   totalAmount,
			AmountPaid:    0,
			Balance:       totalAmount,
			StatusID:      &statusID,
			Notes:         strings.TrimSpace(req.Notes),
		}

		createQ := db
		if len(soaOmit) > 0 {
			createQ = createQ.Omit(soaOmit...)
		}
		if err := createQ.Create(&soa).Error; err != nil {
			continue
		}

		for _, it := range items {
			it.SOAID = soa.SOAID
			db.Create(&it)
		}
		recalculateSOA(soa.SOAID)

		db.Preload("Player").
			Preload("Parent.Profile").
			Preload("Status").
			Preload("Items.FeeType").
			Preload("Payments.PaymentMethod").
			First(&soa, soa.SOAID)

		if shouldEmail {
			emailsQueued += DispatchNewSOAEmail(soa)
		}

		createdIDs = append(createdIDs, soa.SOAID)
		createdPayloads = append(createdPayloads, formatSOAResponse(soa, refMap))
	}

	msg := fmt.Sprintf("Auto-generated %d SOA draft(s) for %s (not emailed yet — click Send SOA Emails when ready).", len(createdIDs), billingPeriod)
	if len(createdIDs) == 0 {
		msg = fmt.Sprintf("No new SOAs generated for %s (%d already billed, %d skipped with PHP 0).", billingPeriod, skippedExisting, skippedZero)
	} else if shouldEmail {
		msg = fmt.Sprintf("Auto-generated %d SOA(s) for %s and queued emails to %d parent(s).", len(createdIDs), billingPeriod, emailsQueued)
	}

	return c.Status(201).JSON(fiber.Map{
		"message":               msg,
		"month":                 monthKey,
		"billing_period":        billingPeriod,
		"created_count":         len(createdIDs),
		"skipped_existing":      skippedExisting,
		"skipped_zero":          skippedZero,
		"email_recipients_sent": emailsQueued,
		"created_soa_ids":       createdIDs,
		"soas":                  createdPayloads,
	})
}
