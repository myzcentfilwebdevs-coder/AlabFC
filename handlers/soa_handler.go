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

func getOrCreateSOASettings() models.SOASetting {
	db := database.Get()
	var s models.SOASetting
	if err := db.First(&s, 1).Error; err != nil {
		s = models.SOASetting{
			SettingID:                            1,
			TrainingBillingMode:                  "fixed_monthly",
			MonthlyTrainingFee:                   1500.00,
			PerSessionFee:                        250.00,
			DefaultRegistrationFee:               500.00,
			DefaultJerseyFee:                     800.00,
			DefaultDueDay:                        15,
			ScholarExemptTraining:                true,
			AutoPullTournaments:                  true,
			RequireParentConsentForTournamentFee: false,
			UpdatedAt:                            time.Now(),
		}
		db.Create(&s)
	}
	if s.TrainingBillingMode != "fixed_monthly" && s.TrainingBillingMode != "per_session" {
		s.TrainingBillingMode = "fixed_monthly"
	}
	if s.DefaultDueDay < 1 || s.DefaultDueDay > 31 {
		s.DefaultDueDay = 15
	}
	return s
}

func resolveBillingMonth(raw string, dueDay int) (monthISO string, periodLabel string, defaultDueDate string) {
	cleaned := strings.TrimSpace(raw)
	if len(cleaned) >= 7 {
		cleaned = cleaned[:7]
	}
	parsed, err := time.Parse("2006-01", cleaned)
	if err != nil {
		nowManila := time.Now().In(manilaTZ)
		parsed = time.Date(nowManila.Year(), nowManila.Month(), 1, 0, 0, 0, 0, manilaTZ)
	}
	monthISO = parsed.Format("2006-01")
	periodLabel = parsed.Format("January 2006")

	if dueDay < 1 {
		dueDay = 15
	}
	lastDay := time.Date(parsed.Year(), parsed.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if dueDay > lastDay {
		dueDay = lastDay
	}
	defaultDueDate = fmt.Sprintf("%04d-%02d-%02d", parsed.Year(), int(parsed.Month()), dueDay)
	return
}

func buildSOANumber(playerID int) string {
	now := time.Now().In(manilaTZ)
	return fmt.Sprintf("SOA-%s-P%d-%04d", now.Format("20060102"), playerID, now.UnixNano()%10000)
}

func recalculateSOA(soaID int) {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.First(&soa, soaID).Error; err != nil {
		return
	}

	var totalItems float64
	db.Model(&models.SOAItem{}).Where("soa_id = ?", soaID).Select("COALESCE(SUM(amount), 0)").Scan(&totalItems)

	var totalPaid float64
	db.Model(&models.SOAPayment{}).Where("soa_id = ?", soaID).Select("COALESCE(SUM(amount_paid), 0)").Scan(&totalPaid)

	balance := math.Max(0, math.Round((totalItems-totalPaid)*100)/100)

	dueISO := soa.DueDate
	if len(dueISO) >= 10 {
		dueISO = dueISO[:10]
	}
	todayISO := todayManilaISO()

	statusID := models.RefSOAUnpaid
	if balance <= 0 {
		statusID = models.RefSOAPaid
	} else if totalPaid > 0 && balance > 0 {
		statusID = models.RefSOAPartial
	} else if dueISO != "" && dueISO < todayISO {
		statusID = models.RefSOAOverdue
	}

	db.Model(&soa).Updates(map[string]interface{}{
		"total_amount": totalItems,
		"amount_paid":  totalPaid,
		"balance":      balance,
		"status_id":    statusID,
		"updated_at":   time.Now(),
	})
}

func formatSOAResponse(soa models.StatementOfAccount, refMap map[int]string) fiber.Map {
	playerName := ""
	ageCategory := ""
	isScholar := false
	var jersey *int
	if soa.Player != nil {
		playerName = strings.TrimSpace(soa.Player.FirstName + " " + soa.Player.LastName)
		jersey = soa.Player.JerseyNumber
		isScholar = soa.Player.IsScholar
		if soa.Player.AgeCategoryID != nil {
			ageCategory = refMap[*soa.Player.AgeCategoryID]
		}
	}
	playerType := "Regular"
	if isScholar {
		playerType = "Full Scholar"
	}

	parentName := ""
	if soa.Parent != nil {
		if soa.Parent.Profile != nil {
			parentName = strings.TrimSpace(soa.Parent.Profile.FirstName + " " + soa.Parent.Profile.LastName)
		}
		if parentName == "" {
			parentName = soa.Parent.Username
		}
	}

	statusName := ""
	if soa.Status != nil {
		statusName = soa.Status.Details
	} else if soa.StatusID != nil {
		statusName = refMap[*soa.StatusID]
	}

	dueDate := soa.DueDate
	if len(dueDate) >= 10 {
		dueDate = dueDate[:10]
	}

	if soa.Balance > 0 && soa.AmountPaid <= 0 && dueDate != "" && dueDate < todayManilaISO() && strings.EqualFold(statusName, "Unpaid") {
		statusName = "Overdue"
	}

	formattedItems := make([]fiber.Map, 0, len(soa.Items))
	for _, it := range soa.Items {
		feeTypeName := ""
		if it.FeeType != nil {
			feeTypeName = it.FeeType.Details
		} else if it.FeeTypeID != nil {
			feeTypeName = refMap[*it.FeeTypeID]
		}
		formattedItems = append(formattedItems, fiber.Map{
			"item_id":       it.ItemID,
			"soa_id":        it.SOAID,
			"fee_type_id":   it.FeeTypeID,
			"fee_type":      feeTypeName,
			"tournament_id": it.TournamentID,
			"description":   it.Description,
			"amount":        it.Amount,
			"created_at":    it.CreatedAt,
		})
	}

	formattedPayments := make([]fiber.Map, 0, len(soa.Payments))
	for _, pay := range soa.Payments {
		methodName := ""
		if pay.PaymentMethod != nil {
			methodName = pay.PaymentMethod.Details
		} else if pay.PaymentMethodID != nil {
			methodName = refMap[*pay.PaymentMethodID]
		}
		formattedPayments = append(formattedPayments, fiber.Map{
			"payment_id":        pay.PaymentID,
			"soa_id":            pay.SOAID,
			"amount_paid":       pay.AmountPaid,
			"payment_method_id": pay.PaymentMethodID,
			"payment_method":    methodName,
			"reference_number":  pay.ReferenceNumber,
			"receipt_url":       pay.ReceiptURL,
			"verified_by":       pay.VerifiedBy,
			"is_verified":       pay.VerifiedBy != nil && *pay.VerifiedBy > 0,
			"paid_at":           pay.PaidAt,
		})
	}

	return fiber.Map{
		"soa_id":         soa.SOAID,
		"soa_number":     soa.SOANumber,
		"player_id":      soa.PlayerID,
		"player_user_id": soa.PlayerID,
		"player_name":    playerName,
		"is_scholar":     isScholar,
		"player_type":    playerType,
		"jersey_number":  jersey,
		"age_category":   ageCategory,
		"parent_user_id": soa.ParentUserID,
		"parent_name":    parentName,
		"billing_period": soa.BillingPeriod,
		"due_date":       dueDate,
		"total_amount":   soa.TotalAmount,
		"amount_paid":    soa.AmountPaid,
		"balance":        soa.Balance,
		"status_id":      soa.StatusID,
		"status":         statusName,
		"notes":          soa.Notes,
		"items":          formattedItems,
		"payments":       formattedPayments,
		"created_at":     soa.CreatedAt,
	}
}

type computedSOAItem struct {
	FeeTypeID    int     `json:"fee_type_id"`
	FeeType      string  `json:"fee_type"`
	TournamentID *int    `json:"tournament_id,omitempty"`
	Description  string  `json:"description"`
	Amount       float64 `json:"amount"`
	IsWaived     bool    `json:"is_waived"`
	WaivedAmount float64 `json:"waived_amount"`
}

type computedTournamentFee struct {
	TournamentID    int     `json:"tournament_id"`
	Title           string  `json:"title"`
	StartDate       string  `json:"start_date"`
	RegistrationFee float64 `json:"registration_fee"`
	ParentConsent   bool    `json:"parent_consent"`
	AlreadyBilled   bool    `json:"already_billed"`
	Included        bool    `json:"included"`
}

type playerSOAPreview struct {
	PlayerID            int                     `json:"player_id"`
	PlayerName          string                  `json:"player_name"`
	AgeCategory         string                  `json:"age_category"`
	JerseyNumber        *int                    `json:"jersey_number"`
	IsScholar           bool                    `json:"is_scholar"`
	PlayerType          string                  `json:"player_type"`
	ParentUserID        *int                    `json:"parent_user_id"`
	ParentName          string                  `json:"parent_name"`
	Month               string                  `json:"month"`
	BillingPeriod       string                  `json:"billing_period"`
	DueDate             string                  `json:"due_date"`
	BillingMode         string                  `json:"billing_mode"`
	PresentSessions     int                     `json:"present_sessions"`
	TrainingFee         float64                 `json:"training_fee"`
	TrainingWaived      bool                    `json:"training_waived"`
	TrainingWaivedValue float64                 `json:"training_waived_value"`
	TournamentFeesTotal float64                 `json:"tournament_fees_total"`
	TotalAmount         float64                 `json:"total_amount"`
	ExistingSOAID       *int                    `json:"existing_soa_id"`
	ExistingSOANumber   string                  `json:"existing_soa_number"`
	Tournaments         []computedTournamentFee `json:"tournaments"`
	Items               []computedSOAItem       `json:"items"`
}

func computePlayerMonthlySOA(player models.Player, monthISO, periodLabel, defaultDueDate string, settings models.SOASetting, refMap map[int]string) playerSOAPreview {
	db := database.Get()

	var presentCount int64
	db.Table("player_attendance").
		Joins("JOIN training_sessions ON training_sessions.session_id = player_attendance.session_id").
		Where("player_attendance.player_id = ?", player.PlayerID).
		Where("TO_CHAR(training_sessions.session_date, 'YYYY-MM') = ?", monthISO).
		Where("player_attendance.status_id IN ?", []int{32, 34}).
		Count(&presentCount)

	baseTrainingFee := settings.MonthlyTrainingFee
	if settings.TrainingBillingMode == "per_session" {
		baseTrainingFee = math.Round(float64(presentCount)*settings.PerSessionFee*100) / 100
	}

	items := make([]computedSOAItem, 0)
	trainingFee := baseTrainingFee
	trainingWaived := false
	trainingWaivedValue := 0.0

	if player.IsScholar && settings.ScholarExemptTraining {
		trainingFee = 0
		trainingWaived = true
		trainingWaivedValue = baseTrainingFee
		items = append(items, computedSOAItem{
			FeeTypeID:    models.RefFeeMonthlyTraining,
			FeeType:      "Monthly Training Fee",
			Description:  fmt.Sprintf("Monthly Training Fee — %s (Full Scholar — Waived)", periodLabel),
			Amount:       0,
			IsWaived:     true,
			WaivedAmount: baseTrainingFee,
		})
	} else {
		desc := fmt.Sprintf("Monthly Training Fee — %s", periodLabel)
		if settings.TrainingBillingMode == "per_session" {
			desc = fmt.Sprintf("Training Fee — %s (%d session(s) × ₱%.2f)", periodLabel, presentCount, settings.PerSessionFee)
		}
		items = append(items, computedSOAItem{
			FeeTypeID:   models.RefFeeMonthlyTraining,
			FeeType:     "Monthly Training Fee",
			Description: desc,
			Amount:      trainingFee,
		})
	}

	var billedTIDs []int
	db.Table("soa_items").
		Joins("JOIN statements_of_account ON statements_of_account.soa_id = soa_items.soa_id").
		Where("statements_of_account.player_id = ? AND soa_items.tournament_id IS NOT NULL", player.PlayerID).
		Pluck("soa_items.tournament_id", &billedTIDs)
	billedSet := make(map[int]bool, len(billedTIDs))
	for _, tid := range billedTIDs {
		billedSet[tid] = true
	}

	type rosterRow struct {
		TournamentID    int
		Title           string
		StartDate       string
		RegistrationFee float64
		ParentConsent   bool
	}
	var rostered []rosterRow
	db.Table("tournament_rosters").
		Select("tournaments.tournament_id, tournaments.title, TO_CHAR(tournaments.start_date, 'YYYY-MM-DD') AS start_date, tournaments.registration_fee, tournament_rosters.parent_consent").
		Joins("JOIN tournaments ON tournaments.tournament_id = tournament_rosters.tournament_id").
		Where("tournament_rosters.player_id = ?", player.PlayerID).
		Where("NOT (tournament_rosters.parent_consent = FALSE AND LOWER(COALESCE(tournament_rosters.remarks, '')) LIKE '%declined%')").
		Where("tournaments.registration_fee > 0").
		Where("COALESCE(tournaments.status_id, 0) != ?", models.RefTournamentCancelled).
		Where("TO_CHAR(tournaments.start_date, 'YYYY-MM') = ?", monthISO).
		Order("tournaments.start_date ASC").
		Scan(&rostered)

	tournaments := make([]computedTournamentFee, 0, len(rostered))
	tournamentTotal := 0.0
	for _, r := range rostered {
		alreadyBilled := billedSet[r.TournamentID]
		consentOK := !settings.RequireParentConsentForTournamentFee || r.ParentConsent
		included := settings.AutoPullTournaments && !alreadyBilled && consentOK

		tournaments = append(tournaments, computedTournamentFee{
			TournamentID:    r.TournamentID,
			Title:           r.Title,
			StartDate:       r.StartDate,
			RegistrationFee: r.RegistrationFee,
			ParentConsent:   r.ParentConsent,
			AlreadyBilled:   alreadyBilled,
			Included:        included,
		})

		if included {
			tidCopy := r.TournamentID
			items = append(items, computedSOAItem{
				FeeTypeID:    models.RefFeeTournament,
				FeeType:      "Tournament Fee",
				TournamentID: &tidCopy,
				Description:  fmt.Sprintf("Tournament Fee — %s", r.Title),
				Amount:       r.RegistrationFee,
			})
			tournamentTotal += r.RegistrationFee
		}
	}

	var parentUserID *int
	parentName := ""
	var link models.ParentPlayer
	if err := db.Where("player_id = ?", player.PlayerID).First(&link).Error; err == nil {
		pidCopy := link.ParentUserID
		parentUserID = &pidCopy
		var parent models.User
		if err := db.Preload("Profile").First(&parent, link.ParentUserID).Error; err == nil {
			if parent.Profile != nil {
				parentName = strings.TrimSpace(parent.Profile.FirstName + " " + parent.Profile.LastName)
			}
			if parentName == "" {
				parentName = parent.Username
			}
		}
	}

	var existingSOA models.StatementOfAccount
	var existingSOAID *int
	existingSOANumber := ""
	if err := db.Where("player_id = ? AND LOWER(TRIM(billing_period)) = LOWER(?)", player.PlayerID, periodLabel).First(&existingSOA).Error; err == nil {
		idCopy := existingSOA.SOAID
		existingSOAID = &idCopy
		existingSOANumber = existingSOA.SOANumber
	}

	ageCategory := ""
	if player.AgeCategoryID != nil {
		ageCategory = refMap[*player.AgeCategoryID]
	}
	playerType := "Regular"
	if player.IsScholar {
		playerType = "Full Scholar"
	}

	totalAmount := math.Round((trainingFee+tournamentTotal)*100) / 100

	return playerSOAPreview{
		PlayerID:            player.PlayerID,
		PlayerName:          strings.TrimSpace(player.FirstName + " " + player.LastName),
		AgeCategory:         ageCategory,
		JerseyNumber:        player.JerseyNumber,
		IsScholar:           player.IsScholar,
		PlayerType:          playerType,
		ParentUserID:        parentUserID,
		ParentName:          parentName,
		Month:               monthISO,
		BillingPeriod:       periodLabel,
		DueDate:             defaultDueDate,
		BillingMode:         settings.TrainingBillingMode,
		PresentSessions:     int(presentCount),
		TrainingFee:         trainingFee,
		TrainingWaived:      trainingWaived,
		TrainingWaivedValue: trainingWaivedValue,
		TournamentFeesTotal: math.Round(tournamentTotal*100) / 100,
		TotalAmount:         totalAmount,
		ExistingSOAID:       existingSOAID,
		ExistingSOANumber:   existingSOANumber,
		Tournaments:         tournaments,
		Items:               items,
	}
}

func GetSOASettings(c *fiber.Ctx) error {
	settings := getOrCreateSOASettings()
	return c.JSON(fiber.Map{
		"settings": settings,
	})
}

func UpdateSOASettings(c *fiber.Ctx) error {
	var req struct {
		TrainingBillingMode                  *string  `json:"training_billing_mode"`
		MonthlyTrainingFee                   *float64 `json:"monthly_training_fee"`
		PerSessionFee                        *float64 `json:"per_session_fee"`
		DefaultRegistrationFee               *float64 `json:"default_registration_fee"`
		DefaultJerseyFee                     *float64 `json:"default_jersey_fee"`
		DefaultDueDay                        *int     `json:"default_due_day"`
		ScholarExemptTraining                *bool    `json:"scholar_exempt_training"`
		AutoPullTournaments                  *bool    `json:"auto_pull_tournaments"`
		RequireParentConsentForTournamentFee *bool    `json:"require_parent_consent_for_tournament_fee"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	s := getOrCreateSOASettings()

	if req.TrainingBillingMode != nil {
		mode := strings.TrimSpace(*req.TrainingBillingMode)
		if mode != "fixed_monthly" && mode != "per_session" {
			return c.Status(400).JSON(fiber.Map{"error": "training_billing_mode must be 'fixed_monthly' or 'per_session'"})
		}
		s.TrainingBillingMode = mode
	}
	if req.MonthlyTrainingFee != nil {
		if *req.MonthlyTrainingFee < 0 {
			return c.Status(400).JSON(fiber.Map{"error": "monthly_training_fee cannot be negative"})
		}
		s.MonthlyTrainingFee = math.Round(*req.MonthlyTrainingFee*100) / 100
	}
	if req.PerSessionFee != nil {
		if *req.PerSessionFee < 0 {
			return c.Status(400).JSON(fiber.Map{"error": "per_session_fee cannot be negative"})
		}
		s.PerSessionFee = math.Round(*req.PerSessionFee*100) / 100
	}
	if req.DefaultRegistrationFee != nil {
		if *req.DefaultRegistrationFee < 0 {
			return c.Status(400).JSON(fiber.Map{"error": "default_registration_fee cannot be negative"})
		}
		s.DefaultRegistrationFee = math.Round(*req.DefaultRegistrationFee*100) / 100
	}
	if req.DefaultJerseyFee != nil {
		if *req.DefaultJerseyFee < 0 {
			return c.Status(400).JSON(fiber.Map{"error": "default_jersey_fee cannot be negative"})
		}
		s.DefaultJerseyFee = math.Round(*req.DefaultJerseyFee*100) / 100
	}
	if req.DefaultDueDay != nil {
		if *req.DefaultDueDay < 1 || *req.DefaultDueDay > 31 {
			return c.Status(400).JSON(fiber.Map{"error": "default_due_day must be between 1 and 31"})
		}
		s.DefaultDueDay = *req.DefaultDueDay
	}
	if req.ScholarExemptTraining != nil {
		s.ScholarExemptTraining = *req.ScholarExemptTraining
	}
	if req.AutoPullTournaments != nil {
		s.AutoPullTournaments = *req.AutoPullTournaments
	}
	if req.RequireParentConsentForTournamentFee != nil {
		s.RequireParentConsentForTournamentFee = *req.RequireParentConsentForTournamentFee
	}

	if uID, ok := c.Locals("user_id").(int); ok && uID > 0 {
		s.UpdatedBy = &uID
	}
	s.UpdatedAt = time.Now()

	if err := database.Get().Save(&s).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{
		"message":  "SOA fee settings updated",
		"settings": s,
	})
}

func ComputeSOAPreview(c *fiber.Ctx) error {
	settings := getOrCreateSOASettings()
	monthISO, periodLabel, defaultDueDate := resolveBillingMonth(c.Query("month"), settings.DefaultDueDay)
	refMap := getRefMap()
	db := database.Get()

	playerParam := strings.TrimSpace(c.Query("player_id"))
	if playerParam == "" {
		playerParam = strings.TrimSpace(c.Query("player_user_id"))
	}

	if playerParam != "" {
		pid, err := strconv.Atoi(playerParam)
		if err != nil || pid <= 0 {
			return c.Status(400).JSON(fiber.Map{"error": "Invalid player_id"})
		}
		var player models.Player
		if err := db.First(&player, pid).Error; err != nil {
			return c.Status(404).JSON(fiber.Map{"error": "Player not found"})
		}
		preview := computePlayerMonthlySOA(player, monthISO, periodLabel, defaultDueDate, settings, refMap)
		return c.JSON(fiber.Map{
			"month":          monthISO,
			"billing_period": periodLabel,
			"due_date":       defaultDueDate,
			"settings":       settings,
			"preview":        preview,
			"previews":       []playerSOAPreview{preview},
		})
	}

	var players []models.Player
	db.Order("last_name ASC, first_name ASC").Find(&players)

	previews := make([]playerSOAPreview, 0, len(players))
	totalExpected := 0.0
	alreadyBilledCount := 0
	scholarCount := 0
	for _, p := range players {
		prev := computePlayerMonthlySOA(p, monthISO, periodLabel, defaultDueDate, settings, refMap)
		previews = append(previews, prev)
		if prev.IsScholar {
			scholarCount++
		}
		if prev.ExistingSOAID != nil {
			alreadyBilledCount++
		} else {
			totalExpected += prev.TotalAmount
		}
	}

	return c.JSON(fiber.Map{
		"month":                monthISO,
		"billing_period":       periodLabel,
		"due_date":             defaultDueDate,
		"settings":             settings,
		"total_players":        len(previews),
		"scholar_count":        scholarCount,
		"already_billed_count": alreadyBilledCount,
		"estimated_total":      math.Round(totalExpected*100) / 100,
		"previews":             previews,
	})
}

func GenerateMonthlySOAs(c *fiber.Ctx) error {
	var req struct {
		Month         string `json:"month"`
		DueDate       string `json:"due_date"`
		PlayerIDs     []int  `json:"player_ids"`
		SkipZeroTotal bool   `json:"skip_zero_total"`
		Notes         string `json:"notes"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	settings := getOrCreateSOASettings()
	monthISO, periodLabel, defaultDueDate := resolveBillingMonth(req.Month, settings.DefaultDueDay)
	dueDate := normalizeISODate(req.DueDate)
	if dueDate == "" {
		dueDate = defaultDueDate
	}

	db := database.Get()
	var players []models.Player
	query := db.Order("last_name ASC, first_name ASC")
	if len(req.PlayerIDs) > 0 {
		query = query.Where("player_id IN ?", req.PlayerIDs)
	}
	query.Find(&players)

	refMap := getRefMap()
	createdSOAs := make([]fiber.Map, 0)
	skippedExisting := 0
	skippedZero := 0

	for _, p := range players {
		prev := computePlayerMonthlySOA(p, monthISO, periodLabel, dueDate, settings, refMap)
		if prev.ExistingSOAID != nil {
			skippedExisting++
			continue
		}
		if req.SkipZeroTotal && prev.TotalAmount <= 0 {
			skippedZero++
			continue
		}

		statusID := models.RefSOAUnpaid
		if prev.TotalAmount <= 0 {
			statusID = models.RefSOAPaid
		}
		notes := strings.TrimSpace(req.Notes)
		if notes == "" && prev.TrainingWaived {
			notes = "Full Scholar — Training fee waived."
		}

		soa := models.StatementOfAccount{
			SOANumber:     buildSOANumber(p.PlayerID),
			PlayerID:      p.PlayerID,
			ParentUserID:  prev.ParentUserID,
			BillingPeriod: periodLabel,
			DueDate:       dueDate,
			TotalAmount:   prev.TotalAmount,
			AmountPaid:    0,
			Balance:       prev.TotalAmount,
			StatusID:      &statusID,
			Notes:         notes,
		}
		if err := db.Create(&soa).Error; err != nil {
			continue
		}

		for _, it := range prev.Items {
			ftID := it.FeeTypeID
			db.Create(&models.SOAItem{
				SOAID:        soa.SOAID,
				FeeTypeID:    &ftID,
				TournamentID: it.TournamentID,
				Description:  it.Description,
				Amount:       it.Amount,
			})
		}

		recalculateSOA(soa.SOAID)
		db.Preload("Player").
			Preload("Parent.Profile").
			Preload("Status").
			Preload("Items.FeeType").
			Preload("Payments.PaymentMethod").
			First(&soa, soa.SOAID)

		createdSOAs = append(createdSOAs, formatSOAResponse(soa, refMap))
	}

	return c.Status(201).JSON(fiber.Map{
		"message":          fmt.Sprintf("Generated %d monthly SOA(s) for %s", len(createdSOAs), periodLabel),
		"month":            monthISO,
		"billing_period":   periodLabel,
		"created_count":    len(createdSOAs),
		"skipped_existing": skippedExisting,
		"skipped_zero":     skippedZero,
		"soas":             createdSOAs,
	})
}

func GetSOAs(c *fiber.Ctx) error {
	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	db := database.Get()

	query := db.Model(&models.StatementOfAccount{}).
		Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod")

	if roleID == models.RefRoleParent {
		childIDs := getParentChildIDs(userID)
		if len(childIDs) > 0 {
			query = query.Where("parent_user_id = ? OR player_id IN ?", userID, childIDs)
		} else {
			query = query.Where("parent_user_id = ?", userID)
		}
	} else if roleID != models.RefRoleAdmin {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden"})
	}

	if status := strings.TrimSpace(c.Query("status")); status != "" {
		if seq := getRefSeqnumByName(status); seq != nil {
			query = query.Where("status_id = ?", *seq)
		}
	}

	playerParam := strings.TrimSpace(c.Query("player_id"))
	if playerParam == "" {
		playerParam = strings.TrimSpace(c.Query("player_user_id"))
	}
	if playerParam != "" {
		pid, err := strconv.Atoi(playerParam)
		if err == nil {
			if !canAccessPlayer(c, pid) {
				return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you cannot view another child's SOA"})
			}
			query = query.Where("player_id = ?", pid)
		}
	}

	if roleID == models.RefRoleAdmin {
		TriggerOverdueSOARemindersAsync()
	}

	var soas []models.StatementOfAccount
	query.Order("due_date DESC, soa_id DESC").Find(&soas)

	refMap := getRefMap()
	result := make([]fiber.Map, 0, len(soas))
	totalBilled, totalPaid, totalBalance := 0.0, 0.0, 0.0

	for _, soa := range soas {
		result = append(result, formatSOAResponse(soa, refMap))
		totalBilled += soa.TotalAmount
		totalPaid += soa.AmountPaid
		totalBalance += soa.Balance
	}

	return c.JSON(fiber.Map{
		"count": len(result),
		"summary": fiber.Map{
			"total_billed":  math.Round(totalBilled*100) / 100,
			"total_paid":    math.Round(totalPaid*100) / 100,
			"total_balance": math.Round(totalBalance*100) / 100,
		},
		"soas": result,
	})
}

func GetSOAByID(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	err := db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, c.Params("id")).Error

	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	if !canAccessSOA(c, soa) {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you are not allowed to view this SOA"})
	}

	return c.JSON(formatSOAResponse(soa, getRefMap()))
}

func GetPlayerSOAs(c *fiber.Ctx) error {
	playerID, err := strconv.Atoi(c.Params("player_id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid player_id"})
	}

	if !canAccessPlayer(c, playerID) {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you are not allowed to view this child's SOA"})
	}

	var soas []models.StatementOfAccount
	database.Get().
		Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		Where("player_id = ?", playerID).
		Order("due_date DESC, soa_id DESC").
		Find(&soas)

	refMap := getRefMap()
	result := make([]fiber.Map, 0, len(soas))
	totalBilled, totalPaid, totalBalance := 0.0, 0.0, 0.0

	for _, soa := range soas {
		result = append(result, formatSOAResponse(soa, refMap))
		totalBilled += soa.TotalAmount
		totalPaid += soa.AmountPaid
		totalBalance += soa.Balance
	}

	return c.JSON(fiber.Map{
		"player_id": playerID,
		"count":     len(result),
		"summary": fiber.Map{
			"total_billed":  math.Round(totalBilled*100) / 100,
			"total_paid":    math.Round(totalPaid*100) / 100,
			"total_balance": math.Round(totalBalance*100) / 100,
		},
		"soas": result,
	})
}

func CreateSOA(c *fiber.Ctx) error {
	var req struct {
		SOANumber     string `json:"soa_number"`
		PlayerID      int    `json:"player_id"`
		PlayerUserID  int    `json:"player_user_id"`
		ParentUserID  *int   `json:"parent_user_id"`
		BillingPeriod string `json:"billing_period"`
		DueDate       string `json:"due_date"`
		Notes         string `json:"notes"`
		Items         []struct {
			FeeTypeID    *int    `json:"fee_type_id"`
			FeeType      string  `json:"fee_type"`
			TournamentID *int    `json:"tournament_id"`
			Description  string  `json:"description"`
			Amount       float64 `json:"amount"`
		} `json:"items"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	pid := req.PlayerID
	if pid == 0 {
		pid = req.PlayerUserID
	}

	if pid == 0 || strings.TrimSpace(req.BillingPeriod) == "" || strings.TrimSpace(req.DueDate) == "" {
		return c.Status(400).JSON(fiber.Map{"error": "player_id, billing_period, and due_date are required"})
	}

	db := database.Get()

	parentID := req.ParentUserID
	if parentID == nil {
		var link models.ParentPlayer
		if err := db.Where("player_id = ?", pid).First(&link).Error; err == nil {
			parentCopy := link.ParentUserID
			parentID = &parentCopy
		}
	}

	soaNumber := strings.TrimSpace(req.SOANumber)
	if soaNumber == "" {
		soaNumber = buildSOANumber(pid)
	}

	totalAmount := 0.0
	for _, it := range req.Items {
		totalAmount += it.Amount
	}

	statusID := models.RefSOAUnpaid
	if totalAmount <= 0 {
		statusID = models.RefSOAPaid
	}
	soa := models.StatementOfAccount{
		SOANumber:     soaNumber,
		PlayerID:      pid,
		ParentUserID:  parentID,
		BillingPeriod: strings.TrimSpace(req.BillingPeriod),
		DueDate:       strings.TrimSpace(req.DueDate),
		TotalAmount:   totalAmount,
		AmountPaid:    0,
		Balance:       totalAmount,
		StatusID:      &statusID,
		Notes:         strings.TrimSpace(req.Notes),
	}

	if err := db.Create(&soa).Error; err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	for _, it := range req.Items {
		feeTypeID := it.FeeTypeID
		if feeTypeID == nil && strings.TrimSpace(it.FeeType) != "" {
			feeTypeID = getRefSeqnumByName(it.FeeType)
		}
		item := models.SOAItem{
			SOAID:        soa.SOAID,
			FeeTypeID:    feeTypeID,
			TournamentID: it.TournamentID,
			Description:  strings.TrimSpace(it.Description),
			Amount:       it.Amount,
		}
		db.Create(&item)
	}

	recalculateSOA(soa.SOAID)

	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soa.SOAID)

	return c.Status(201).JSON(fiber.Map{
		"message": "SOA created",
		"data":    formatSOAResponse(soa, getRefMap()),
	})
}

func UpdateSOA(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.First(&soa, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	var req struct {
		BillingPeriod string `json:"billing_period"`
		DueDate       string `json:"due_date"`
		Status        string `json:"status"`
		StatusID      *int   `json:"status_id"`
		Notes         string `json:"notes"`
		Items         []struct {
			FeeTypeID    *int    `json:"fee_type_id"`
			FeeType      string  `json:"fee_type"`
			TournamentID *int    `json:"tournament_id"`
			Description  string  `json:"description"`
			Amount       float64 `json:"amount"`
		} `json:"items"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if strings.TrimSpace(req.BillingPeriod) != "" {
		soa.BillingPeriod = strings.TrimSpace(req.BillingPeriod)
	}
	if strings.TrimSpace(req.DueDate) != "" {
		soa.DueDate = strings.TrimSpace(req.DueDate)
	}
	if req.Notes != "" {
		soa.Notes = strings.TrimSpace(req.Notes)
	}
	if req.StatusID != nil {
		soa.StatusID = req.StatusID
	} else if strings.TrimSpace(req.Status) != "" {
		soa.StatusID = getRefSeqnumByName(req.Status)
	}
	soa.UpdatedAt = time.Now()
	db.Save(&soa)

	if len(req.Items) > 0 {
		db.Where("soa_id = ?", soa.SOAID).Delete(&models.SOAItem{})
		for _, it := range req.Items {
			feeTypeID := it.FeeTypeID
			if feeTypeID == nil && strings.TrimSpace(it.FeeType) != "" {
				feeTypeID = getRefSeqnumByName(it.FeeType)
			}
			db.Create(&models.SOAItem{
				SOAID:        soa.SOAID,
				FeeTypeID:    feeTypeID,
				TournamentID: it.TournamentID,
				Description:  strings.TrimSpace(it.Description),
				Amount:       it.Amount,
			})
		}
		recalculateSOA(soa.SOAID)
	}

	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soa.SOAID)

	return c.JSON(fiber.Map{
		"message": "SOA updated",
		"data":    formatSOAResponse(soa, getRefMap()),
	})
}

func DeleteSOA(c *fiber.Ctx) error {
	soaID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid soa_id"})
	}
	res := database.Get().Where("soa_id = ?", soaID).Delete(&models.StatementOfAccount{})
	if res.Error != nil {
		return c.Status(500).JSON(fiber.Map{"error": res.Error.Error()})
	}
	if res.RowsAffected == 0 {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}
	return c.JSON(fiber.Map{"message": "SOA deleted"})
}

func SubmitSOAPayment(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.First(&soa, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	if !canAccessSOA(c, soa) {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you can only pay your own child's SOA"})
	}

	var req struct {
		AmountPaid      float64 `json:"amount_paid"`
		PaymentMethodID *int    `json:"payment_method_id"`
		PaymentMethod   string  `json:"payment_method"`
		ReferenceNumber string  `json:"reference_number"`
		ReceiptURL      string  `json:"receipt_url"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if req.AmountPaid <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "amount_paid must be greater than 0"})
	}

	methodID := req.PaymentMethodID
	if methodID == nil && strings.TrimSpace(req.PaymentMethod) != "" {
		methodID = getRefSeqnumByName(req.PaymentMethod)
	}

	var verifiedBy *int
	if rID, ok := c.Locals("role_id").(int); ok && rID == models.RefRoleAdmin {
		if uID, ok := c.Locals("user_id").(int); ok {
			verifiedBy = &uID
		}
	}

	payment := models.SOAPayment{
		SOAID:           soa.SOAID,
		AmountPaid:      req.AmountPaid,
		PaymentMethodID: methodID,
		ReferenceNumber: strings.TrimSpace(req.ReferenceNumber),
		ReceiptURL:      strings.TrimSpace(req.ReceiptURL),
		VerifiedBy:      verifiedBy,
		PaidAt:          time.Now(),
	}

	if err := db.Create(&payment).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	recalculateSOA(soa.SOAID)

	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soa.SOAID)

	return c.Status(201).JSON(fiber.Map{
		"message": "Payment submitted",
		"payment": payment,
		"soa":     formatSOAResponse(soa, getRefMap()),
	})
}

func VerifySOAPayment(c *fiber.Ctx) error {
	db := database.Get()
	var payment models.SOAPayment
	if err := db.First(&payment, c.Params("payment_id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Payment not found"})
	}

	userID, _ := c.Locals("user_id").(int)
	payment.VerifiedBy = &userID
	db.Save(&payment)

	recalculateSOA(payment.SOAID)

	var soa models.StatementOfAccount
	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, payment.SOAID)

	return c.JSON(fiber.Map{
		"message": "Payment verified",
		"payment": payment,
		"soa":     formatSOAResponse(soa, getRefMap()),
	})
}
