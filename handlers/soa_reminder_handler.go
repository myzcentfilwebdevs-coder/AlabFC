package handlers

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"alabapi/database"
	"alabapi/models"
	"alabapi/utils"

	"github.com/gofiber/fiber/v2"
)

const defaultOverdueReminderCooldownDays = 3

var (
	overdueMu            sync.Mutex
	overdueSentMemory    = make(map[int]time.Time)
	soaEmailSentMemory   = make(map[int]time.Time)
	lastAutoCheckStarted time.Time
)

func getSOAEmailSentAtMemory(soaID int) *time.Time {
	overdueMu.Lock()
	defer overdueMu.Unlock()
	if t, ok := soaEmailSentMemory[soaID]; ok {
		copyT := t
		return &copyT
	}
	if t, ok := overdueSentMemory[soaID]; ok {
		copyT := t
		return &copyT
	}
	return nil
}

func resolveSOAEffectiveEmailSentAt(soa models.StatementOfAccount) *time.Time {
	var best *time.Time
	pick := func(t *time.Time) {
		if t == nil {
			return
		}
		if best == nil || t.After(*best) {
			copyT := *t
			best = &copyT
		}
	}
	pick(soa.EmailSentAt)
	pick(soa.LastOverdueEmailAt)
	pick(getSOAEmailSentAtMemory(soa.SOAID))
	return best
}

func markSOAEmailSentAt(soaID int, sentAt time.Time) {
	if dbHasColumn("statements_of_account", "email_sent_at") {
		_ = database.Get().Exec(
			`UPDATE statements_of_account SET email_sent_at = ? WHERE soa_id = ?`,
			sentAt, soaID,
		).Error
	}
	overdueMu.Lock()
	soaEmailSentMemory[soaID] = sentAt
	overdueMu.Unlock()
	ScheduleSheetsSync(SheetTabSOA)
}

func hasLastOverdueEmailColumn() bool {
	var cnt int64
	err := database.Get().Raw(`
		SELECT COUNT(*)
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name = 'statements_of_account'
		  AND column_name = 'last_overdue_email_at'
	`).Scan(&cnt).Error
	return err == nil && cnt > 0
}

func getSOALastOverdueEmailAt(soaID int, hasCol bool) *time.Time {
	if hasCol {
		var ts *time.Time
		if err := database.Get().Raw(
			`SELECT last_overdue_email_at FROM statements_of_account WHERE soa_id = ?`,
			soaID,
		).Scan(&ts).Error; err == nil && ts != nil {
			return ts
		}
	}
	overdueMu.Lock()
	defer overdueMu.Unlock()
	if t, ok := overdueSentMemory[soaID]; ok {
		copyT := t
		return &copyT
	}
	return nil
}

func markSOALastOverdueEmailAt(soaID int, sentAt time.Time, hasCol bool) {
	if hasCol {
		_ = database.Get().Exec(
			`UPDATE statements_of_account SET last_overdue_email_at = ? WHERE soa_id = ?`,
			sentAt, soaID,
		).Error
	}
	if dbHasColumn("statements_of_account", "email_sent_at") {
		_ = database.Get().Exec(
			`UPDATE statements_of_account SET email_sent_at = COALESCE(email_sent_at, ?) WHERE soa_id = ?`,
			sentAt, soaID,
		).Error
	}
	overdueMu.Lock()
	overdueSentMemory[soaID] = sentAt
	if _, exists := soaEmailSentMemory[soaID]; !exists {
		soaEmailSentMemory[soaID] = sentAt
	}
	overdueMu.Unlock()
	ScheduleSheetsSync(SheetTabSOA)
}

type OverdueReminderResult struct {
	CheckedOverdue  int      `json:"checked_overdue"`
	SentSOACount    int      `json:"sent_soa_count"`
	SentEmailCount  int      `json:"sent_email_count"`
	SkippedCooldown int      `json:"skipped_cooldown"`
	SkippedNoEmail  int      `json:"skipped_no_email"`
	FailedCount     int      `json:"failed_count"`
	SentSOANumbers  []string `json:"sent_soa_numbers"`
}

func collectSOARecipientParents(soa models.StatementOfAccount) []struct {
	Email string
	Name  string
} {
	db := database.Get()
	parentIDSet := make(map[int]bool)
	parentIDs := make([]int, 0)

	addPID := func(id int) {
		if id > 0 && !parentIDSet[id] {
			parentIDSet[id] = true
			parentIDs = append(parentIDs, id)
		}
	}
	if soa.ParentUserID != nil {
		addPID(*soa.ParentUserID)
	}

	var links []models.ParentPlayer
	db.Where("player_id = ?", soa.PlayerID).Find(&links)
	for _, l := range links {
		addPID(l.ParentUserID)
	}
	if len(parentIDs) == 0 {
		return nil
	}

	var users []models.User
	db.Preload("Profile").Where("user_id IN ?", parentIDs).Find(&users)

	seenEmail := make(map[string]bool)
	out := make([]struct {
		Email string
		Name  string
	}, 0, len(users))

	for _, u := range users {
		email := strings.TrimSpace(u.Email)
		if email == "" {
			continue
		}
		key := strings.ToLower(email)
		if seenEmail[key] {
			continue
		}
		seenEmail[key] = true

		name := u.Username
		if u.Profile != nil {
			if n := strings.TrimSpace(u.Profile.FirstName + " " + u.Profile.LastName); n != "" {
				name = n
			}
		}
		out = append(out, struct {
			Email string
			Name  string
		}{Email: email, Name: name})
	}
	return out
}

func DispatchNewSOAEmail(soa models.StatementOfAccount) int {
	recipients := collectSOARecipientParents(soa)
	if len(recipients) == 0 {
		return 0
	}

	playerName, dueDate, emailItems := extractSOAEmailPayload(soa)
	soaID := soa.SOAID
	soaNum := soa.SOANumber
	period := soa.BillingPeriod
	totalAmt := soa.TotalAmount
	notes := soa.Notes

	go func() {
		sent, failed := 0, 0
		for _, rec := range recipients {
			if err := utils.SendNewSOACreatedEmail(
				rec.Email,
				rec.Name,
				playerName,
				soaNum,
				period,
				dueDate,
				emailItems,
				totalAmt,
				notes,
			); err != nil {
				failed++
				log.Printf("[EMAIL] New SOA %s email failed for %s: %v", soaNum, rec.Email, err)
			} else {
				sent++
			}
			time.Sleep(150 * time.Millisecond)
		}
		if sent > 0 {
			markSOAEmailSentAt(soaID, time.Now())
		}
		log.Printf("[EMAIL] New SOA %s notifications finished: sent=%d failed=%d", soaNum, sent, failed)
	}()

	return len(recipients)
}

func extractSOAEmailPayload(soa models.StatementOfAccount) (playerName, dueDate string, emailItems []utils.SOAEmailLineItem) {
	playerName = fmt.Sprintf("Player #%d", soa.PlayerID)
	if soa.Player != nil {
		if n := strings.TrimSpace(soa.Player.FirstName + " " + soa.Player.LastName); n != "" {
			playerName = n
		}
	}

	dueDate = soa.DueDate
	if len(dueDate) >= 10 {
		dueDate = dueDate[:10]
	}

	emailItems = make([]utils.SOAEmailLineItem, 0, len(soa.Items))
	for _, it := range soa.Items {
		emailItems = append(emailItems, utils.SOAEmailLineItem{
			Description: it.Description,
			Amount:      it.Amount,
		})
	}
	return playerName, dueDate, emailItems
}

func DispatchRevisedSOAEmail(soa models.StatementOfAccount) int {
	recipients := collectSOARecipientParents(soa)
	if len(recipients) == 0 {
		return 0
	}

	playerName, dueDate, emailItems := extractSOAEmailPayload(soa)
	soaID := soa.SOAID
	soaNum := soa.SOANumber
	period := soa.BillingPeriod
	totalAmt := soa.TotalAmount
	amtPaid := soa.AmountPaid
	bal := soa.Balance
	notes := soa.Notes

	go func() {
		sent, failed := 0, 0
		for _, rec := range recipients {
			if err := utils.SendRevisedSOAEmail(
				rec.Email,
				rec.Name,
				playerName,
				soaNum,
				period,
				dueDate,
				emailItems,
				totalAmt,
				amtPaid,
				bal,
				notes,
			); err != nil {
				failed++
				log.Printf("[EMAIL] Revised SOA %s email failed for %s: %v", soaNum, rec.Email, err)
			} else {
				sent++
			}
			time.Sleep(150 * time.Millisecond)
		}
		if sent > 0 {
			markSOAEmailSentAt(soaID, time.Now())
		}
		log.Printf("[EMAIL] Revised SOA %s notifications finished: sent=%d failed=%d", soaNum, sent, failed)
	}()

	return len(recipients)
}

func DispatchCancelledSOAEmail(soa models.StatementOfAccount) int {
	recipients := collectSOARecipientParents(soa)
	if len(recipients) == 0 {
		return 0
	}

	playerName, _, _ := extractSOAEmailPayload(soa)
	soaNum := soa.SOANumber
	period := soa.BillingPeriod
	totalAmt := soa.TotalAmount

	go func() {
		sent, failed := 0, 0
		for _, rec := range recipients {
			if err := utils.SendCancelledSOAEmail(
				rec.Email,
				rec.Name,
				playerName,
				soaNum,
				period,
				totalAmt,
			); err != nil {
				failed++
				log.Printf("[EMAIL] Cancelled SOA %s email failed for %s: %v", soaNum, rec.Email, err)
			} else {
				sent++
			}
			time.Sleep(150 * time.Millisecond)
		}
		log.Printf("[EMAIL] Cancelled SOA %s notifications finished: sent=%d failed=%d", soaNum, sent, failed)
	}()

	return len(recipients)
}

func SendSOAEmail(c *fiber.Ctx) error {
	db := database.Get()
	var soa models.StatementOfAccount
	if err := db.Preload("Player").
		Preload("Parent.Profile").
		Preload("Items").
		First(&soa, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "SOA not found"})
	}

	var req struct {
		Revised bool `json:"revised"`
	}
	_ = c.BodyParser(&req)

	recipients := collectSOARecipientParents(soa)
	if len(recipients) == 0 {
		return c.Status(400).JSON(fiber.Map{
			"error": "No linked parent email found for this player.",
		})
	}

	playerName, dueDate, emailItems := extractSOAEmailPayload(soa)
	sent, failed := 0, 0
	for _, rec := range recipients {
		var err error
		if req.Revised {
			err = utils.SendRevisedSOAEmail(
				rec.Email,
				rec.Name,
				playerName,
				soa.SOANumber,
				soa.BillingPeriod,
				dueDate,
				emailItems,
				soa.TotalAmount,
				soa.AmountPaid,
				soa.Balance,
				soa.Notes,
			)
		} else {
			err = utils.SendNewSOACreatedEmail(
				rec.Email,
				rec.Name,
				playerName,
				soa.SOANumber,
				soa.BillingPeriod,
				dueDate,
				emailItems,
				soa.TotalAmount,
				soa.Notes,
			)
		}
		if err != nil {
			failed++
			log.Printf("[EMAIL] Manual SOA %s email failed for %s: %v", soa.SOANumber, rec.Email, err)
		} else {
			sent++
		}
		time.Sleep(150 * time.Millisecond)
	}

	if sent == 0 && failed > 0 {
		return c.Status(500).JSON(fiber.Map{
			"error":  "Failed to send SOA email. Please check email server configuration.",
			"sent":   sent,
			"failed": failed,
		})
	}

	if sent > 0 {
		markSOAEmailSentAt(soa.SOAID, time.Now())
	}

	label := "Statement of Account"
	if req.Revised {
		label = "Revised Statement of Account"
	}
	return c.JSON(fiber.Map{
		"message": fmt.Sprintf("%s email sent to %d parent(s).", label, sent),
		"sent":    sent,
		"failed":  failed,
	})
}

func SendBulkSOAEmails(c *fiber.Ctx) error {
	var req struct {
		SOAIDs        []int  `json:"soa_ids"`
		BillingPeriod string `json:"billing_period"`
		OnlyUnsent    *bool  `json:"only_unsent"`
		Revised       bool   `json:"revised"`
	}
	_ = c.BodyParser(&req)

	onlyUnsent := true
	if req.OnlyUnsent != nil {
		onlyUnsent = *req.OnlyUnsent
	}

	db := database.Get()
	query := db.Model(&models.StatementOfAccount{}).
		Preload("Player").
		Preload("Parent.Profile").
		Preload("Items")

	if len(req.SOAIDs) > 0 {
		query = query.Where("soa_id IN ?", req.SOAIDs)
	}
	if bp := strings.TrimSpace(req.BillingPeriod); bp != "" {
		query = query.Where("LOWER(billing_period) = LOWER(?)", bp)
	}

	var soas []models.StatementOfAccount
	query.Order("soa_id ASC").Find(&soas)

	sentSOAs := 0
	sentEmails := 0
	skippedAlreadySent := 0
	skippedNoEmail := 0
	failedCount := 0
	sentNumbers := make([]string, 0)

	for _, soa := range soas {
		alreadySent := resolveSOAEffectiveEmailSentAt(soa) != nil
		if onlyUnsent && alreadySent {
			skippedAlreadySent++
			continue
		}

		recipients := collectSOARecipientParents(soa)
		if len(recipients) == 0 {
			skippedNoEmail++
			continue
		}

		playerName, dueDate, emailItems := extractSOAEmailPayload(soa)
		soaSentAny := false
		for _, rec := range recipients {
			var err error
			if req.Revised {
				err = utils.SendRevisedSOAEmail(
					rec.Email,
					rec.Name,
					playerName,
					soa.SOANumber,
					soa.BillingPeriod,
					dueDate,
					emailItems,
					soa.TotalAmount,
					soa.AmountPaid,
					soa.Balance,
					soa.Notes,
				)
			} else {
				err = utils.SendNewSOACreatedEmail(
					rec.Email,
					rec.Name,
					playerName,
					soa.SOANumber,
					soa.BillingPeriod,
					dueDate,
					emailItems,
					soa.TotalAmount,
					soa.Notes,
				)
			}
			if err != nil {
				failedCount++
				log.Printf("[EMAIL] Bulk SOA %s email failed for %s: %v", soa.SOANumber, rec.Email, err)
			} else {
				sentEmails++
				soaSentAny = true
			}
			time.Sleep(150 * time.Millisecond)
		}

		if soaSentAny {
			markSOAEmailSentAt(soa.SOAID, time.Now())
			sentSOAs++
			sentNumbers = append(sentNumbers, soa.SOANumber)
		}
	}

	msg := fmt.Sprintf("Sent SOA email for %d statement(s) (%d email(s)).", sentSOAs, sentEmails)
	if len(soas) == 0 {
		msg = "No matching Statements of Account found."
	} else if sentSOAs == 0 && skippedAlreadySent > 0 && skippedNoEmail == 0 && failedCount == 0 {
		msg = fmt.Sprintf("All %d matching SOA(s) were already emailed.", skippedAlreadySent)
	} else if sentSOAs == 0 && skippedNoEmail > 0 && failedCount == 0 {
		msg = fmt.Sprintf("Found %d unsent SOA(s), but no linked parent emails were available.", skippedNoEmail)
	}

	return c.JSON(fiber.Map{
		"message": msg,
		"result": fiber.Map{
			"checked_count":        len(soas),
			"sent_soa_count":       sentSOAs,
			"sent_email_count":     sentEmails,
			"skipped_already_sent": skippedAlreadySent,
			"skipped_no_email":     skippedNoEmail,
			"failed_count":         failedCount,
			"sent_soa_numbers":     sentNumbers,
		},
	})
}

func ProcessOverdueSOAReminders(force bool, specificSOAID int, cooldownDays int) OverdueReminderResult {
	if cooldownDays <= 0 {
		cooldownDays = defaultOverdueReminderCooldownDays
	}

	db := database.Get()
	todayISO := todayManilaISO()
	hasCol := hasLastOverdueEmailColumn()

	query := db.Model(&models.StatementOfAccount{}).
		Preload("Player").
		Where("balance > 0").
		Where("due_date < ?", todayISO)

	if specificSOAID > 0 {
		query = query.Where("soa_id = ?", specificSOAID)
	}

	var overdueSOAs []models.StatementOfAccount
	query.Order("due_date ASC, soa_id ASC").Find(&overdueSOAs)

	res := OverdueReminderResult{
		CheckedOverdue: len(overdueSOAs),
		SentSOANumbers: make([]string, 0),
	}
	cooldownDur := time.Duration(cooldownDays) * 24 * time.Hour

	for _, soa := range overdueSOAs {
		if soa.AmountPaid <= 0 && (soa.StatusID == nil || *soa.StatusID == models.RefSOAUnpaid) {
			overdueStatus := models.RefSOAOverdue
			db.Model(&soa).Update("status_id", overdueStatus)
		}

		if !force {
			if lastSent := getSOALastOverdueEmailAt(soa.SOAID, hasCol); lastSent != nil {
				if time.Since(*lastSent) < cooldownDur {
					res.SkippedCooldown++
					continue
				}
			}
		}

		recipients := collectSOARecipientParents(soa)
		if len(recipients) == 0 {
			res.SkippedNoEmail++
			continue
		}

		playerName := fmt.Sprintf("Player #%d", soa.PlayerID)
		if soa.Player != nil {
			if n := strings.TrimSpace(soa.Player.FirstName + " " + soa.Player.LastName); n != "" {
				playerName = n
			}
		}
		dueDate := soa.DueDate
		if len(dueDate) >= 10 {
			dueDate = dueDate[:10]
		}

		soaSentAny := false
		for _, rec := range recipients {
			if err := utils.SendOverdueSOAReminderEmail(
				rec.Email,
				rec.Name,
				playerName,
				soa.SOANumber,
				soa.BillingPeriod,
				dueDate,
				soa.Balance,
			); err != nil {
				res.FailedCount++
				log.Printf("[EMAIL] Overdue SOA %s reminder failed for %s: %v", soa.SOANumber, rec.Email, err)
			} else {
				res.SentEmailCount++
				soaSentAny = true
			}
			time.Sleep(150 * time.Millisecond)
		}

		if soaSentAny {
			markSOALastOverdueEmailAt(soa.SOAID, time.Now(), hasCol)
			res.SentSOACount++
			res.SentSOANumbers = append(res.SentSOANumbers, soa.SOANumber)
		}
	}

	return res
}

func TriggerOverdueSOARemindersAsync() {
	overdueMu.Lock()
	if time.Since(lastAutoCheckStarted) < 30*time.Minute {
		overdueMu.Unlock()
		return
	}
	lastAutoCheckStarted = time.Now()
	overdueMu.Unlock()

	go func() {
		res := ProcessOverdueSOAReminders(false, 0, defaultOverdueReminderCooldownDays)
		if res.SentSOACount > 0 || res.FailedCount > 0 {
			log.Printf("[EMAIL] Auto overdue SOA reminders: checked=%d sent_soas=%d sent_emails=%d failed=%d",
				res.CheckedOverdue, res.SentSOACount, res.SentEmailCount, res.FailedCount)
		}
	}()
}

func StartOverdueSOAReminderScheduler() {
	go func() {
		time.Sleep(15 * time.Second)
		TriggerOverdueSOARemindersAsync()

		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			TriggerOverdueSOARemindersAsync()
		}
	}()
}

func SendOverdueSOAReminders(c *fiber.Ctx) error {
	var req struct {
		Force        bool `json:"force"`
		SOAID        int  `json:"soa_id"`
		CooldownDays int  `json:"cooldown_days"`
	}
	_ = c.BodyParser(&req)

	res := ProcessOverdueSOAReminders(req.Force, req.SOAID, req.CooldownDays)

	msg := fmt.Sprintf("Sent overdue payment reminder for %d SOA(s) (%d email(s)).", res.SentSOACount, res.SentEmailCount)
	if res.CheckedOverdue == 0 {
		msg = "No overdue SOAs with remaining balance found."
	} else if res.SentSOACount == 0 && res.SkippedCooldown > 0 {
		msg = fmt.Sprintf("All %d overdue SOA(s) were already reminded recently (cooldown active).", res.SkippedCooldown)
	} else if res.SentSOACount == 0 && res.SkippedNoEmail > 0 {
		msg = fmt.Sprintf("Found %d overdue SOA(s), but no linked parent emails were available.", res.SkippedNoEmail)
	}

	return c.JSON(fiber.Map{
		"message": msg,
		"result":  res,
	})
}

func CronOverdueSOAReminders(c *fiber.Ctx) error {
	expected := strings.Trim(strings.TrimSpace(os.Getenv("CRON_SECRET")), "'\"")
	if expected == "" {
		return c.Status(503).JSON(fiber.Map{"error": "CRON_SECRET is not configured on server"})
	}
	provided := strings.TrimSpace(c.Get("X-Cron-Secret"))
	if provided == "" {
		provided = strings.TrimSpace(c.Query("secret"))
	}
	if provided != expected {
		return c.Status(401).JSON(fiber.Map{"error": "Unauthorized cron secret"})
	}

	res := ProcessOverdueSOAReminders(false, 0, defaultOverdueReminderCooldownDays)
	return c.JSON(fiber.Map{
		"message": "Cron overdue reminder check completed",
		"result":  res,
	})
}
