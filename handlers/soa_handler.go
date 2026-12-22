package handlers

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

func hasSOAFeesTable() bool {
	var cnt int64
	err := database.Get().Raw(`
		SELECT COUNT(*)
		FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name = 'soa_fees'
	`).Scan(&cnt).Error
	return err == nil && cnt > 0
}

func dbHasColumn(table, column string) bool {
	var cnt int64
	err := database.Get().Raw(`
		SELECT COUNT(*)
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name = ?
		  AND column_name = ?
	`, table, column).Scan(&cnt).Error
	return err == nil && cnt > 0
}

func soaFeeOmitMissingColumns() []string {
	var omit []string
	if !dbHasColumn("soa_fees", "billing_type") {
		omit = append(omit, "billing_type")
	}
	if !dbHasColumn("soa_fees", "sessions") {
		omit = append(omit, "sessions")
	}
	return omit
}

func soaOmitMissingColumns() []string {
	var omit []string
	if !dbHasColumn("statements_of_account", "email_sent_at") {
		omit = append(omit, "email_sent_at")
	}
	if !dbHasColumn("statements_of_account", "last_overdue_email_at") {
		omit = append(omit, "last_overdue_email_at")
	}
	return omit
}

func playerOmitMissingColumns() []string {
	var omit []string
	if !dbHasColumn("players", "training_fee_id") {
		omit = append(omit, "training_fee_id")
	}
	if !dbHasColumn("players", "is_guest") {
		omit = append(omit, "is_guest")
	}
	return omit
}

func normalizeFeeBillingType(raw string, sessions *int) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "bundle", "package", "fixed_bundle", "monthly_bundle":
		return "bundle"
	case "per_session", "per-session", "persession", "session", "drop_in", "drop-in":
		return "per_session"
	case "fixed", "one_time", "standard", "other":
		return "fixed"
	default:
		if sessions != nil && *sessions > 1 {
			return "bundle"
		}
		if sessions != nil && *sessions == 1 {
			return "per_session"
		}
		return "fixed"
	}
}

func getSOAFeeMap() map[int]models.SOAFee {
	m := make(map[int]models.SOAFee)
	if !hasSOAFeesTable() {
		return m
	}
	var fees []models.SOAFee
	database.Get().Find(&fees)
	for _, f := range fees {
		if strings.TrimSpace(f.BillingType) == "" {
			f.BillingType = normalizeFeeBillingType("", f.Sessions)
		}
		m[f.FeeID] = f
	}
	return m
}

func parseFlexibleFloat(raw interface{}) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(v, ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

type parsedFeeBody struct {
	Name           string
	Fee            float64
	HasFee         bool
	BillingType    string
	HasBillingType bool
	Sessions       *int
	HasSessions    bool
	IsActive       *bool
	FeeID          int
}

func parseAddFeeBody(c *fiber.Ctx) (parsedFeeBody, error) {
	var out parsedFeeBody
	var raw map[string]interface{}
	if err := json.Unmarshal(c.Body(), &raw); err != nil {
		return out, err
	}

	lower := make(map[string]interface{}, len(raw))
	for k, v := range raw {
		lower[strings.ToLower(strings.TrimSpace(k))] = v
	}

	for _, key := range []string{"add", "name", "description", "title", "label"} {
		if val, ok := lower[key]; ok {
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				out.Name = strings.TrimSpace(s)
				break
			}
		}
	}

	for _, key := range []string{"fee", "amount", "price", "rate"} {
		if val, ok := lower[key]; ok {
			if f, ok := parseFlexibleFloat(val); ok {
				out.Fee = math.Round(f*100) / 100
				out.HasFee = true
				break
			}
		}
	}

	for _, key := range []string{"billing_type", "fee_mode", "type", "mode"} {
		if val, ok := lower[key]; ok {
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				out.BillingType = strings.TrimSpace(s)
				out.HasBillingType = true
				break
			}
		}
	}

	for _, key := range []string{"sessions", "session_count", "included_sessions"} {
		if val, ok := lower[key]; ok {
			out.HasSessions = true
			if val == nil {
				out.Sessions = nil
				break
			}
			if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
				out.Sessions = nil
				break
			}
			if f, ok := parseFlexibleFloat(val); ok {
				n := int(math.Round(f))
				if n > 0 {
					out.Sessions = &n
				} else {
					out.Sessions = nil
				}
			}
			break
		}
	}

	if val, ok := lower["is_active"]; ok {
		if b, ok := val.(bool); ok {
			out.IsActive = &b
		}
	}

	if val, ok := lower["fee_id"]; ok {
		if f, ok := parseFlexibleFloat(val); ok && f > 0 {
			out.FeeID = int(f)
		}
	}

	return out, nil
}

func formatSOAFee(f models.SOAFee) fiber.Map {
	bt := normalizeFeeBillingType(f.BillingType, f.Sessions)
	return fiber.Map{
		"fee_id":       f.FeeID,
		"add":          f.Name,
		"name":         f.Name,
		"fee":          f.Fee,
		"billing_type": bt,
		"sessions":     f.Sessions,
		"is_active":    f.IsActive,
		"created_by":   f.CreatedBy,
		"created_at":   f.CreatedAt,
		"updated_at":   f.UpdatedAt,
	}
}

func GetSOAFees(c *fiber.Ctx) error {
	if !hasSOAFeesTable() {
		return c.JSON(fiber.Map{
			"count":       0,
			"table_ready": false,
			"fees":        []fiber.Map{},
		})
	}

	db := database.Get()
	query := db.Model(&models.SOAFee{})
	if !strings.EqualFold(strings.TrimSpace(c.Query("include_inactive")), "true") {
		query = query.Where("is_active = ?", true)
	}

	var fees []models.SOAFee
	query.Order("fee_id ASC").Find(&fees)

	result := make([]fiber.Map, 0, len(fees))
	for _, f := range fees {
		result = append(result, formatSOAFee(f))
	}

	return c.JSON(fiber.Map{
		"count":       len(result),
		"table_ready": true,
		"fees":        result,
	})
}

func CreateSOAFee(c *fiber.Ctx) error {
	if !hasSOAFeesTable() {
		return c.Status(503).JSON(fiber.Map{
			"error": "soa_fees table is not created yet in the database. Please run the soa_fees SQL in AlabDB first.",
		})
	}

	parsed, err := parseAddFeeBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if parsed.Name == "" {
		return c.Status(400).JSON(fiber.Map{"error": "add (fee name) is required"})
	}
	if !parsed.HasFee || parsed.Fee < 0 {
		return c.Status(400).JSON(fiber.Map{"error": "fee must be a valid non-negative number"})
	}

	var createdBy *int
	if uID, ok := c.Locals("user_id").(int); ok && uID > 0 {
		createdBy = &uID
	}

	bt := normalizeFeeBillingType(parsed.BillingType, parsed.Sessions)
	sessionsVal := parsed.Sessions
	if bt == "fixed" {
		sessionsVal = nil
	}

	item := models.SOAFee{
		Name:        parsed.Name,
		Fee:         parsed.Fee,
		BillingType: bt,
		Sessions:    sessionsVal,
		IsActive:    true,
		CreatedBy:   createdBy,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}

	q := database.Get()
	if omit := soaFeeOmitMissingColumns(); len(omit) > 0 {
		q = q.Omit(omit...)
	}
	if err := q.Create(&item).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.Status(201).JSON(fiber.Map{
		"message": "SOA fee added",
		"data":    formatSOAFee(item),
	})
}

func UpdateSOAFee(c *fiber.Ctx) error {
	if !hasSOAFeesTable() {
		return c.Status(503).JSON(fiber.Map{
			"error": "soa_fees table is not created yet in the database.",
		})
	}

	db := database.Get()
	var item models.SOAFee
	if err := db.First(&item, c.Params("fee_id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA fee not found"})
	}

	parsed, err := parseAddFeeBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if parsed.Name != "" {
		item.Name = parsed.Name
	}
	if parsed.HasFee {
		if parsed.Fee < 0 {
			return c.Status(400).JSON(fiber.Map{"error": "fee cannot be negative"})
		}
		item.Fee = parsed.Fee
	}
	if parsed.HasSessions {
		item.Sessions = parsed.Sessions
	}
	if parsed.HasBillingType {
		item.BillingType = normalizeFeeBillingType(parsed.BillingType, item.Sessions)
	} else if parsed.HasSessions && strings.TrimSpace(item.BillingType) == "" {
		item.BillingType = normalizeFeeBillingType("", item.Sessions)
	}
	if item.BillingType == "fixed" {
		item.Sessions = nil
	}
	if parsed.IsActive != nil {
		item.IsActive = *parsed.IsActive
	}
	item.UpdatedAt = time.Now()

	q := db
	if omit := soaFeeOmitMissingColumns(); len(omit) > 0 {
		q = q.Omit(omit...)
	}
	if err := q.Save(&item).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{
		"message": "SOA fee updated",
		"data":    formatSOAFee(item),
	})
}

func DeleteSOAFee(c *fiber.Ctx) error {
	if !hasSOAFeesTable() {
		return c.Status(503).JSON(fiber.Map{
			"error": "soa_fees table is not created yet in the database.",
		})
	}

	feeID, err := strconv.Atoi(c.Params("fee_id"))
	if err != nil || feeID <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid fee_id"})
	}

	res := database.Get().Where("fee_id = ?", feeID).Delete(&models.SOAFee{})
	if res.Error != nil {
		return c.Status(500).JSON(fiber.Map{"error": res.Error.Error()})
	}
	if res.RowsAffected == 0 {
		return c.Status(404).JSON(fiber.Map{"error": "SOA fee not found"})
	}

	return c.JSON(fiber.Map{
		"message": "SOA fee deleted",
		"fee_id":  feeID,
	})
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
	db.Model(&models.SOAPayment{}).
		Where("soa_id = ? AND verified_by IS NOT NULL", soaID).
		Select("COALESCE(SUM(amount_paid), 0)").
		Scan(&totalPaid)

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
	isGuest := false
	var jersey *int
	if soa.Player != nil {
		playerName = strings.TrimSpace(soa.Player.FirstName + " " + soa.Player.LastName)
		jersey = soa.Player.JerseyNumber
		isScholar = soa.Player.IsScholar
		isGuest = soa.Player.IsGuest && !soa.Player.IsScholar
		if soa.Player.AgeCategoryID != nil {
			ageCategory = refMap[*soa.Player.AgeCategoryID]
		}
	}
	playerType := "Regular"
	if isScholar {
		playerType = "Full Scholar"
	} else if isGuest {
		playerType = "Guest"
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
			"add":           it.Description,
			"description":   it.Description,
			"fee":           it.Amount,
			"amount":        it.Amount,
			"created_at":    it.CreatedAt,
		})
	}

	formattedPayments := make([]fiber.Map, 0, len(soa.Payments))
	pendingPaymentAmount := 0.0
	for _, pay := range soa.Payments {
		methodName := ""
		if pay.PaymentMethod != nil {
			methodName = pay.PaymentMethod.Details
		} else if pay.PaymentMethodID != nil {
			methodName = refMap[*pay.PaymentMethodID]
		}
		isVerified := pay.VerifiedBy != nil && *pay.VerifiedBy > 0
		if !isVerified {
			pendingPaymentAmount += pay.AmountPaid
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
			"is_verified":       isVerified,
			"paid_at":           pay.PaidAt,
		})
	}

	emailSentAt := resolveSOAEffectiveEmailSentAt(soa)

	return fiber.Map{
		"soa_id":                 soa.SOAID,
		"soa_number":             soa.SOANumber,
		"player_id":              soa.PlayerID,
		"player_user_id":         soa.PlayerID,
		"player_name":            playerName,
		"is_scholar":             isScholar,
		"is_guest":               isGuest,
		"player_type":            playerType,
		"jersey_number":          jersey,
		"age_category":           ageCategory,
		"parent_user_id":         soa.ParentUserID,
		"parent_name":            parentName,
		"billing_period":         soa.BillingPeriod,
		"due_date":               dueDate,
		"total_amount":           soa.TotalAmount,
		"amount_paid":            soa.AmountPaid,
		"pending_payment_amount": math.Round(pendingPaymentAmount*100) / 100,
		"balance":                soa.Balance,
		"status_id":              soa.StatusID,
		"status":                 statusName,
		"notes":                  soa.Notes,
		"last_overdue_email_at":  soa.LastOverdueEmailAt,
		"email_sent_at":          emailSentAt,
		"is_emailed":             emailSentAt != nil,
		"items":                  formattedItems,
		"payments":               formattedPayments,
		"created_at":             soa.CreatedAt,
	}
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

type soaItemInput struct {
	FeeID        int      `json:"fee_id"`
	FeeTypeID    *int     `json:"fee_type_id"`
	FeeType      string   `json:"fee_type"`
	TournamentID *int     `json:"tournament_id"`
	Add          string   `json:"add"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Fee          *float64 `json:"fee"`
	Amount       *float64 `json:"amount"`
}

func resolveSOAItemInput(it soaItemInput, catalogReady bool) (desc string, amount float64, feeTypeID *int) {
	desc = strings.TrimSpace(it.Description)
	if desc == "" {
		desc = strings.TrimSpace(it.Add)
	}
	if desc == "" {
		desc = strings.TrimSpace(it.Name)
	}

	hasAmt := false
	if it.Amount != nil {
		amount = *it.Amount
		hasAmt = true
	} else if it.Fee != nil {
		amount = *it.Fee
		hasAmt = true
	}

	if it.FeeID > 0 && catalogReady {
		var cat models.SOAFee
		if err := database.Get().First(&cat, it.FeeID).Error; err == nil {
			if desc == "" {
				desc = cat.Name
			}
			if !hasAmt {
				amount = cat.Fee
			}
		}
	}

	feeTypeID = it.FeeTypeID
	if feeTypeID == nil && strings.TrimSpace(it.FeeType) != "" {
		feeTypeID = getRefSeqnumByName(it.FeeType)
	}
	if feeTypeID == nil && desc != "" {
		feeTypeID = getRefSeqnumByName(desc)
	}
	return desc, math.Max(0, math.Round(amount*100)/100), feeTypeID
}

func CreateSOA(c *fiber.Ctx) error {
	var req struct {
		SOANumber     string         `json:"soa_number"`
		PlayerID      int            `json:"player_id"`
		PlayerUserID  int            `json:"player_user_id"`
		ParentUserID  *int           `json:"parent_user_id"`
		BillingPeriod string         `json:"billing_period"`
		DueDate       string         `json:"due_date"`
		Notes         string         `json:"notes"`
		SendEmail     *bool          `json:"send_email"`
		Items         []soaItemInput `json:"items"`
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

	catalogReady := hasSOAFeesTable()
	resolvedItems := make([]models.SOAItem, 0, len(req.Items))
	totalAmount := 0.0
	for _, it := range req.Items {
		desc, amt, ftID := resolveSOAItemInput(it, catalogReady)
		if desc == "" {
			continue
		}
		totalAmount += amt
		resolvedItems = append(resolvedItems, models.SOAItem{
			FeeTypeID:    ftID,
			TournamentID: it.TournamentID,
			Description:  desc,
			Amount:       amt,
		})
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

	createQ := db
	if omit := soaOmitMissingColumns(); len(omit) > 0 {
		createQ = createQ.Omit(omit...)
	}
	if err := createQ.Create(&soa).Error; err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	for _, item := range resolvedItems {
		item.SOAID = soa.SOAID
		db.Create(&item)
	}

	recalculateSOA(soa.SOAID)

	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soa.SOAID)

	shouldEmail := true
	if req.SendEmail != nil {
		shouldEmail = *req.SendEmail
	}
	emailsQueued := 0
	if shouldEmail {
		emailsQueued = DispatchNewSOAEmail(soa)
	}

	msg := "SOA created"
	if emailsQueued > 0 {
		msg = fmt.Sprintf("SOA created and email sent to %d parent(s).", emailsQueued)
	} else if shouldEmail {
		msg = "SOA created (no linked parent email found)."
	}

	return c.Status(201).JSON(fiber.Map{
		"message":               msg,
		"email_recipients_sent": emailsQueued,
		"data":                  formatSOAResponse(soa, getRefMap()),
	})
}

func parseOptionalSendEmail(c *fiber.Ctx) bool {
	if q := strings.ToLower(strings.TrimSpace(c.Query("send_email"))); q != "" {
		if q == "false" || q == "0" || q == "no" {
			return false
		}
		if q == "true" || q == "1" || q == "yes" {
			return true
		}
	}
	if len(c.Body()) > 0 {
		var raw map[string]interface{}
		if err := json.Unmarshal(c.Body(), &raw); err == nil {
			for k, v := range raw {
				if strings.EqualFold(strings.TrimSpace(k), "send_email") {
					if b, ok := v.(bool); ok {
						return b
					}
				}
			}
		}
	}
	return true
}

func AddSOAItem(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.First(&soa, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	parsed, err := parseAddFeeBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	name, fee, hasFee, catalogFeeID := parsed.Name, parsed.Fee, parsed.HasFee, parsed.FeeID

	if catalogFeeID > 0 && hasSOAFeesTable() {
		var catalog models.SOAFee
		if err := db.First(&catalog, catalogFeeID).Error; err == nil {
			if name == "" {
				name = catalog.Name
			}
			if !hasFee {
				fee = catalog.Fee
				hasFee = true
			}
		}
	}

	if name == "" {
		return c.Status(400).JSON(fiber.Map{"error": "add (fee name) is required"})
	}
	if !hasFee || fee < 0 {
		return c.Status(400).JSON(fiber.Map{"error": "fee must be a valid non-negative number"})
	}

	feeTypeID := getRefSeqnumByName(name)
	item := models.SOAItem{
		SOAID:       soa.SOAID,
		FeeTypeID:   feeTypeID,
		Description: name,
		Amount:      fee,
	}
	if err := db.Create(&item).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	recalculateSOA(soa.SOAID)

	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soa.SOAID)

	shouldEmail := parseOptionalSendEmail(c)
	emailsQueued := 0
	if shouldEmail {
		emailsQueued = DispatchRevisedSOAEmail(soa)
	}

	msg := "Fee added to SOA"
	if emailsQueued > 0 {
		msg = fmt.Sprintf("Fee added to SOA and revised statement emailed to %d parent(s).", emailsQueued)
	}

	return c.Status(201).JSON(fiber.Map{
		"message":               msg,
		"email_recipients_sent": emailsQueued,
		"item":                  item,
		"soa":                   formatSOAResponse(soa, getRefMap()),
	})
}

func UpdateSOA(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.First(&soa, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	var req struct {
		BillingPeriod string         `json:"billing_period"`
		DueDate       string         `json:"due_date"`
		Status        string         `json:"status"`
		StatusID      *int           `json:"status_id"`
		Notes         string         `json:"notes"`
		SendEmail     *bool          `json:"send_email"`
		Items         []soaItemInput `json:"items"`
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
	saveQ := db
	if omit := soaOmitMissingColumns(); len(omit) > 0 {
		saveQ = saveQ.Omit(omit...)
	}
	saveQ.Save(&soa)

	if len(req.Items) > 0 {
		catalogReady := hasSOAFeesTable()
		db.Where("soa_id = ?", soa.SOAID).Delete(&models.SOAItem{})
		for _, it := range req.Items {
			desc, amt, ftID := resolveSOAItemInput(it, catalogReady)
			if desc == "" {
				continue
			}
			db.Create(&models.SOAItem{
				SOAID:        soa.SOAID,
				FeeTypeID:    ftID,
				TournamentID: it.TournamentID,
				Description:  desc,
				Amount:       amt,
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

	shouldEmail := true
	if req.SendEmail != nil {
		shouldEmail = *req.SendEmail
	}
	emailsQueued := 0
	if shouldEmail {
		emailsQueued = DispatchRevisedSOAEmail(soa)
	}

	msg := "SOA updated"
	if emailsQueued > 0 {
		msg = fmt.Sprintf("SOA updated and revised statement emailed to %d parent(s).", emailsQueued)
	}

	return c.JSON(fiber.Map{
		"message":               msg,
		"email_recipients_sent": emailsQueued,
		"data":                  formatSOAResponse(soa, getRefMap()),
	})
}

func DeleteSOA(c *fiber.Ctx) error {
	soaID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid soa_id"})
	}

	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.Preload("Player").First(&soa, soaID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	shouldEmail := parseOptionalSendEmail(c)

	res := db.Where("soa_id = ?", soaID).Delete(&models.StatementOfAccount{})
	if res.Error != nil {
		return c.Status(500).JSON(fiber.Map{"error": res.Error.Error()})
	}
	if res.RowsAffected == 0 {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	emailsQueued := 0
	if shouldEmail {
		emailsQueued = DispatchCancelledSOAEmail(soa)
	}

	sid := soaID
	RecordAuditLog(c, "delete_soa", "soa", &sid, fiber.Map{
		"soa_number":     soa.SOANumber,
		"player_id":      soa.PlayerID,
		"billing_period": soa.BillingPeriod,
		"total_amount":   soa.TotalAmount,
	})

	msg := "SOA deleted"
	if emailsQueued > 0 {
		msg = fmt.Sprintf("SOA deleted and cancellation notice emailed to %d parent(s).", emailsQueued)
	}

	return c.JSON(fiber.Map{
		"message":               msg,
		"email_recipients_sent": emailsQueued,
	})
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

	if math.IsNaN(req.AmountPaid) || math.IsInf(req.AmountPaid, 0) || req.AmountPaid <= 0 || req.AmountPaid > 1000000 {
		return c.Status(400).JSON(fiber.Map{"error": "amount_paid must be greater than 0 and within valid bounds"})
	}

	methodID := req.PaymentMethodID
	if methodID == nil && strings.TrimSpace(req.PaymentMethod) != "" {
		methodID = getRefSeqnumByName(req.PaymentMethod)
	}

	var verifiedBy *int
	isAdmin := false
	if rID, ok := c.Locals("role_id").(int); ok && rID == models.RefRoleAdmin {
		isAdmin = true
		if uID, ok := c.Locals("user_id").(int); ok {
			verifiedBy = &uID
		}
	}

	payment := models.SOAPayment{
		SOAID:           soa.SOAID,
		AmountPaid:      math.Round(req.AmountPaid*100) / 100,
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

	pid := payment.PaymentID
	RecordAuditLog(c, "submit_soa_payment", "soa_payment", &pid, fiber.Map{
		"soa_id":        soa.SOAID,
		"soa_number":    soa.SOANumber,
		"amount_paid":   payment.AmountPaid,
		"auto_verified": isAdmin,
		"reference":     payment.ReferenceNumber,
	})

	msg := "Payment reference submitted and awaiting Admin verification."
	if isAdmin {
		msg = "Payment recorded and verified."
	}

	return c.Status(201).JSON(fiber.Map{
		"message": msg,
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

	pid := payment.PaymentID
	RecordAuditLog(c, "verify_soa_payment", "soa_payment", &pid, fiber.Map{
		"soa_id":      payment.SOAID,
		"soa_number":  soa.SOANumber,
		"amount_paid": payment.AmountPaid,
		"reference":   payment.ReferenceNumber,
	})

	return c.JSON(fiber.Map{
		"message": "Payment verified",
		"payment": payment,
		"soa":     formatSOAResponse(soa, getRefMap()),
	})
}

func RejectSOAPayment(c *fiber.Ctx) error {
	paymentID, err := strconv.Atoi(c.Params("payment_id"))
	if err != nil || paymentID <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid payment_id"})
	}

	db := database.Get()
	var payment models.SOAPayment
	if err := db.First(&payment, paymentID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Payment not found"})
	}

	soaID := payment.SOAID
	amount := payment.AmountPaid
	ref := payment.ReferenceNumber

	if err := db.Delete(&payment).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to remove payment"})
	}

	recalculateSOA(soaID)

	var soa models.StatementOfAccount
	db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Status").
		Preload("Items.FeeType").
		Preload("Payments.PaymentMethod").
		First(&soa, soaID)

	pid := paymentID
	RecordAuditLog(c, "reject_soa_payment", "soa_payment", &pid, fiber.Map{
		"soa_id":      soaID,
		"soa_number":  soa.SOANumber,
		"amount_paid": amount,
		"reference":   ref,
	})

	return c.JSON(fiber.Map{
		"message": "Payment rejected and removed",
		"soa":     formatSOAResponse(soa, getRefMap()),
	})
}
