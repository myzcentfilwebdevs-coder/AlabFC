package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

func formatCoachSummary(u models.User) fiber.Map {
	firstName, middleName, lastName, phone, avatar := "", "", "", "", ""
	if u.Profile != nil {
		firstName = u.Profile.FirstName
		middleName = u.Profile.MiddleName
		lastName = u.Profile.LastName
		phone = u.Profile.PhoneNumber
		avatar = u.Profile.AvatarURL
	}
	fullName := strings.TrimSpace(firstName + " " + lastName)
	if fullName == "" {
		fullName = u.Username
	}
	return fiber.Map{
		"coach_user_id": u.UserID,
		"user_id":       u.UserID,
		"username":      u.Username,
		"email":         u.Email,
		"first_name":    firstName,
		"middle_name":   middleName,
		"last_name":     lastName,
		"full_name":     fullName,
		"phone_number":  phone,
		"avatar_url":    avatar,
	}
}

func upsertCoachAttendance(sessionID, coachUserID int, statusID *int, statusName, remarks string, recordedBy *int) (models.CoachAttendance, error) {
	resolvedID, lowerStatus, err := resolveAttendanceStatus(statusID, statusName)
	if err != nil {
		return models.CoachAttendance{}, err
	}

	var checkIn *time.Time
	if lowerStatus == "present" {
		now := time.Now().In(manilaTZ)
		checkIn = &now
	}

	db := database.Get()
	var record models.CoachAttendance

	err = db.Where("session_id = ? AND coach_user_id = ?", sessionID, coachUserID).First(&record).Error
	if err != nil {
		record = models.CoachAttendance{
			SessionID:   sessionID,
			CoachUserID: coachUserID,
			StatusID:    resolvedID,
			CheckInTime: checkIn,
			Remarks:     remarks,
			RecordedBy:  recordedBy,
		}
		err = db.Create(&record).Error
	} else {
		record.StatusID = resolvedID
		record.Remarks = remarks
		record.RecordedBy = recordedBy
		record.CheckInTime = checkIn
		err = db.Save(&record).Error
	}

	return record, err
}

func GetDailyCoachAttendance(c *fiber.Ctx) error {
	date := normalizeISODate(c.Query("date"))
	if date == "" {
		date = todayManilaISO()
	}

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID != models.RefRoleAdmin && roleID != models.RefRoleCoach {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: only admins and coaches can access coach attendance"})
	}

	isRegular, dayName := isRegularTrainingDay(date)
	db := database.Get()
	refMap := getRefMap()

	var sessions []models.TrainingSession
	db.Preload("AgeCategory").Preload("Coach.Profile").
		Where("session_date = ?", date).
		Order("session_id ASC").
		Find(&sessions)

	hasSession := len(sessions) > 0
	isTrainingDay := isRegular || hasSession
	scheduleType := "No Training Scheduled"
	if isRegular {
		scheduleType = "Regular Training"
	} else if hasSession {
		scheduleType = "Added Training Session"
	}

	formattedSessions := make([]fiber.Map, 0, len(sessions))
	for _, s := range sessions {
		formattedSessions = append(formattedSessions, formatTrainingSession(s, refMap))
	}

	var activeSession *models.TrainingSession
	requestedSessionID, _ := strconv.Atoi(strings.TrimSpace(c.Query("session_id")))
	if requestedSessionID > 0 {
		for i := range sessions {
			if sessions[i].SessionID == requestedSessionID {
				activeSession = &sessions[i]
				break
			}
		}
	}
	if activeSession == nil && len(sessions) > 0 {
		activeSession = &sessions[0]
	}

	coachQuery := db.Preload("Profile").Where("role_id = ?", models.RefRoleCoach)
	if roleID == models.RefRoleCoach {
		coachQuery = coachQuery.Where("user_id = ?", userID)
	}

	var coaches []models.User
	coachQuery.Order("user_id ASC").Find(&coaches)

	attByCoach := make(map[int]models.CoachAttendance)
	if activeSession != nil {
		var records []models.CoachAttendance
		db.Preload("Status").Where("session_id = ?", activeSession.SessionID).Find(&records)
		for _, r := range records {
			attByCoach[r.CoachUserID] = r
		}
	}

	presentCount, absentCount, unmarkedCount := 0, 0, 0
	rows := make([]fiber.Map, 0, len(coaches))

	for _, coach := range coaches {
		info := formatCoachSummary(coach)

		var attendanceID *int
		var sessionID *int
		var statusID *int
		statusName := ""
		var checkInTime *time.Time
		remarks := ""

		if rec, ok := attByCoach[coach.UserID]; ok {
			aID := rec.CoachAttendanceID
			sID := rec.SessionID
			attendanceID = &aID
			sessionID = &sID
			statusID = rec.StatusID
			checkInTime = rec.CheckInTime
			remarks = rec.Remarks
			if rec.Status != nil {
				statusName = rec.Status.Details
			} else if rec.StatusID != nil {
				statusName = refMap[*rec.StatusID]
			}
		}

		lowerStatus := strings.ToLower(statusName)
		attended := lowerStatus == "present"

		switch lowerStatus {
		case "present":
			presentCount++
		case "absent":
			absentCount++
		default:
			statusName = ""
			unmarkedCount++
		}

		info["session_id"] = sessionID
		info["coach_attendance_id"] = attendanceID
		info["status_id"] = statusID
		info["status"] = statusName
		info["attended"] = attended
		info["check_in_time"] = checkInTime
		info["remarks"] = remarks
		rows = append(rows, info)
	}

	var defaultSessionID *int
	if activeSession != nil {
		id := activeSession.SessionID
		defaultSessionID = &id
	}

	return c.JSON(fiber.Map{
		"date":            date,
		"day_name":        dayName,
		"is_training_day": isTrainingDay,
		"schedule_type":   scheduleType,
		"session_id":      defaultSessionID,
		"sessions":        formattedSessions,
		"summary": fiber.Map{
			"total_coaches": len(rows),
			"present":       presentCount,
			"absent":        absentCount,
			"unmarked":      unmarkedCount,
		},
		"coaches": rows,
	})
}

func RecordDailyCoachAttendance(c *fiber.Ctx) error {
	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID != models.RefRoleAdmin && roleID != models.RefRoleCoach {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: only admins and coaches can record coach attendance"})
	}

	var req struct {
		Date        string `json:"date"`
		SessionID   int    `json:"session_id"`
		CoachUserID int    `json:"coach_user_id"`
		UserID      int    `json:"user_id"`
		StatusID    *int   `json:"status_id"`
		Status      string `json:"status"`
		Remarks     string `json:"remarks"`
		Records     []struct {
			CoachUserID int    `json:"coach_user_id"`
			UserID      int    `json:"user_id"`
			StatusID    *int   `json:"status_id"`
			Status      string `json:"status"`
			Remarks     string `json:"remarks"`
		} `json:"records"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	date := normalizeISODate(req.Date)
	if date == "" {
		date = todayManilaISO()
	}

	var recordedBy *int
	if userID > 0 {
		recordedBy = &userID
	}

	isRegular, dayName := isRegularTrainingDay(date)
	db := database.Get()

	var session models.TrainingSession
	var found bool

	if req.SessionID > 0 {
		if err := db.First(&session, req.SessionID).Error; err == nil {
			found = true
			date = normalizeISODate(session.SessionDate)
			_, dayName = isRegularTrainingDay(date)
		}
	}

	if !found {
		if err := db.Where("session_date = ?", date).Order("session_id ASC").First(&session).Error; err == nil {
			found = true
		}
	}

	if !found {
		if !isRegular {
			return c.Status(400).JSON(fiber.Map{
				"error": fmt.Sprintf("No training session scheduled on %s (%s). Regular training is Saturday & Sunday, or add a training session first.", dayName, date),
			})
		}
		session = models.TrainingSession{
			Title:       fmt.Sprintf("Regular Training - %s (%s)", dayName, date),
			SessionDate: date,
			CoachUserID: recordedBy,
		}
		if err := db.Create(&session).Error; err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}

	if len(req.Records) > 0 {
		if roleID != models.RefRoleAdmin {
			return c.Status(403).JSON(fiber.Map{"error": "Forbidden: only admins can bulk-mark coach attendance"})
		}
		saved := 0
		for _, item := range req.Records {
			cid := item.CoachUserID
			if cid == 0 {
				cid = item.UserID
			}
			if cid == 0 {
				continue
			}
			if _, err := upsertCoachAttendance(session.SessionID, cid, item.StatusID, item.Status, item.Remarks, recordedBy); err == nil {
				saved++
			}
		}
		return c.JSON(fiber.Map{
			"message":    "Coach attendance saved",
			"date":       date,
			"day_name":   dayName,
			"session_id": session.SessionID,
			"saved":      saved,
		})
	}

	cid := req.CoachUserID
	if cid == 0 {
		cid = req.UserID
	}
	if cid == 0 && roleID == models.RefRoleCoach {
		cid = userID
	}
	if cid == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "coach_user_id or records is required"})
	}

	if roleID == models.RefRoleCoach && cid != userID {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: coaches can only record their own attendance"})
	}

	record, err := upsertCoachAttendance(session.SessionID, cid, req.StatusID, req.Status, req.Remarks, recordedBy)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	db.Preload("Status").Preload("Coach.Profile").First(&record, record.CoachAttendanceID)
	return c.JSON(fiber.Map{
		"message":    "Coach attendance saved",
		"date":       date,
		"day_name":   dayName,
		"session_id": session.SessionID,
		"data":       record,
	})
}

func GetAllCoachesAttendanceHistory(c *fiber.Ctx) error {
	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID != models.RefRoleAdmin && roleID != models.RefRoleCoach {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: only admins and coaches can view coach attendance history"})
	}

	db := database.Get()
	today := todayManilaISO()

	coachQuery := db.Preload("Profile").Where("role_id = ?", models.RefRoleCoach)
	if roleID == models.RefRoleCoach {
		coachQuery = coachQuery.Where("user_id = ?", userID)
	}

	var coaches []models.User
	coachQuery.Order("user_id ASC").Find(&coaches)

	attQuery := db.Preload("Session").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = coach_attendance.session_id")

	if month := strings.TrimSpace(c.Query("month")); month != "" {
		attQuery = attQuery.Where("TO_CHAR(training_sessions.session_date, 'YYYY-MM') = ?", month)
	}
	if fromDate := normalizeISODate(c.Query("from")); fromDate != "" {
		attQuery = attQuery.Where("training_sessions.session_date >= ?", fromDate)
	}
	if toDate := normalizeISODate(c.Query("to")); toDate != "" {
		attQuery = attQuery.Where("training_sessions.session_date <= ?", toDate)
	}

	var allRecords []models.CoachAttendance
	attQuery.Order("training_sessions.session_date DESC, coach_attendance.created_at DESC").Find(&allRecords)

	recordsByCoach := make(map[int][]models.CoachAttendance)
	for _, r := range allRecords {
		recordsByCoach[r.CoachUserID] = append(recordsByCoach[r.CoachUserID], r)
	}

	result := make([]fiber.Map, 0, len(coaches))
	for _, coach := range coaches {
		info := formatCoachSummary(coach)
		cRecords := recordsByCoach[coach.UserID]

		present, absent := 0, 0
		attendedToday := false
		todayStatus := ""
		history := make([]fiber.Map, 0, len(cRecords))

		for _, r := range cRecords {
			statusName := ""
			if r.Status != nil {
				statusName = r.Status.Details
			}
			sessionDate, sessionTitle, venue := "", "", ""
			if r.Session != nil {
				sessionDate = normalizeISODate(r.Session.SessionDate)
				sessionTitle = r.Session.Title
				venue = r.Session.Venue
			}

			lowerStatus := strings.ToLower(statusName)
			if lowerStatus != "present" && lowerStatus != "absent" {
				continue
			}

			attended := lowerStatus == "present"
			if attended {
				present++
			} else {
				absent++
			}

			if sessionDate == today {
				todayStatus = statusName
				attendedToday = attended
			}

			history = append(history, fiber.Map{
				"coach_attendance_id": r.CoachAttendanceID,
				"session_id":          r.SessionID,
				"date":                sessionDate,
				"session_title":       sessionTitle,
				"venue":               venue,
				"status":              statusName,
				"attended":            attended,
				"check_in_time":       r.CheckInTime,
				"remarks":             r.Remarks,
			})
		}

		totalCount := present + absent
		rate := 0.0
		if totalCount > 0 {
			rate = float64(present) / float64(totalCount) * 100
		}

		info["attended_today"] = attendedToday
		info["today_status"] = todayStatus
		info["summary"] = fiber.Map{
			"total":           totalCount,
			"present":         present,
			"absent":          absent,
			"attendance_rate": rate,
		}
		info["history"] = history
		result = append(result, info)
	}

	return c.JSON(fiber.Map{
		"today":   today,
		"count":   len(result),
		"coaches": result,
	})
}

func GetCoachAttendanceHistory(c *fiber.Ctx) error {
	coachID, err := strconv.Atoi(c.Params("coach_id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid coach_id"})
	}

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID != models.RefRoleAdmin && !(roleID == models.RefRoleCoach && userID == coachID) {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you are not allowed to view this coach's attendance"})
	}

	db := database.Get()
	var coach models.User
	if err := db.Preload("Profile").First(&coach, coachID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Coach not found"})
	}

	targetDate := normalizeISODate(c.Query("date"))
	month := strings.TrimSpace(c.Query("month"))
	fromDate := normalizeISODate(c.Query("from"))
	toDate := normalizeISODate(c.Query("to"))
	today := todayManilaISO()

	query := db.Preload("Session").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = coach_attendance.session_id").
		Where("coach_attendance.coach_user_id = ?", coachID)

	if targetDate != "" {
		query = query.Where("training_sessions.session_date = ?", targetDate)
	}
	if month != "" {
		query = query.Where("TO_CHAR(training_sessions.session_date, 'YYYY-MM') = ?", month)
	}
	if fromDate != "" {
		query = query.Where("training_sessions.session_date >= ?", fromDate)
	}
	if toDate != "" {
		query = query.Where("training_sessions.session_date <= ?", toDate)
	}

	var records []models.CoachAttendance
	query.Order("training_sessions.session_date DESC, coach_attendance.created_at DESC").Find(&records)

	present, absent := 0, 0
	attendedToday := false
	todayStatus := ""
	dailyList := make([]fiber.Map, 0, len(records))

	for _, r := range records {
		statusName := ""
		if r.Status != nil {
			statusName = r.Status.Details
		}

		sessionDate, sessionTitle, venue := "", "", ""
		if r.Session != nil {
			sessionDate = normalizeISODate(r.Session.SessionDate)
			sessionTitle = r.Session.Title
			venue = r.Session.Venue
		}

		lowerStatus := strings.ToLower(statusName)
		if lowerStatus != "present" && lowerStatus != "absent" {
			continue
		}

		attended := lowerStatus == "present"
		if attended {
			present++
		} else {
			absent++
		}

		if sessionDate == today {
			todayStatus = statusName
			attendedToday = attended
		}

		dailyList = append(dailyList, fiber.Map{
			"coach_attendance_id": r.CoachAttendanceID,
			"session_id":          r.SessionID,
			"date":                sessionDate,
			"session_title":       sessionTitle,
			"venue":               venue,
			"status_id":           r.StatusID,
			"status":              statusName,
			"attended":            attended,
			"check_in_time":       r.CheckInTime,
			"remarks":             r.Remarks,
		})
	}

	totalCount := present + absent
	rate := 0.0
	if totalCount > 0 {
		rate = float64(present) / float64(totalCount) * 100
	}

	return c.JSON(fiber.Map{
		"coach":          formatCoachSummary(coach),
		"today":          today,
		"attended_today": attendedToday,
		"today_status":   todayStatus,
		"summary": fiber.Map{
			"total":           totalCount,
			"present":         present,
			"absent":          absent,
			"attendance_rate": rate,
		},
		"history": dailyList,
	})
}
