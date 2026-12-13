package handlers

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

var (
	manilaTZ        = time.FixedZone("Asia/Manila", 8*3600)
	ageRangePattern = regexp.MustCompile(`(?i)u[-\s]*(\d+)\s*(?:-|–|—|to)\s*u[-\s]*(\d+)`)
	ageNumPattern   = regexp.MustCompile(`(?i)u[-\s]*(\d+)`)
)

func todayManilaISO() string {
	return time.Now().In(manilaTZ).Format("2006-01-02")
}

func normalizeISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 {
		s = s[:10]
	}
	return s
}

func normalizeOptionalTime(val *string) *string {
	if val == nil {
		return nil
	}
	s := strings.TrimSpace(*val)
	if s == "" {
		return nil
	}
	return &s
}

func getRefMap() map[int]string {
	var refs []models.GenericReference
	database.Get().Find(&refs)
	m := make(map[int]string, len(refs))
	for _, r := range refs {
		m[r.Seqnum] = r.Details
	}
	return m
}

func getAgeCategoryRefs() []models.GenericReference {
	db := database.Get()
	var parent models.GenericReference
	parentID := 19
	if err := db.Where("parent_id = 0 AND LOWER(details) = LOWER(?)", "Age Category").First(&parent).Error; err == nil {
		parentID = parent.Seqnum
	}
	var refs []models.GenericReference
	db.Where("parent_id = ?", parentID).Order("seqnum ASC").Find(&refs)
	return refs
}

func matchAgeCategoryByName(raw string, ageRefs []models.GenericReference) []int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "all") || strings.EqualFold(trimmed, "all divisions") || strings.EqualFold(trimmed, "all categories") {
		return nil
	}

	if m := ageRangePattern.FindStringSubmatch(trimmed); len(m) == 3 {
		low, err1 := strconv.Atoi(m[1])
		high, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil {
			if low > high {
				low, high = high, low
			}
			ids := make([]int, 0)
			for _, ref := range ageRefs {
				if nm := ageNumPattern.FindStringSubmatch(ref.Details); len(nm) == 2 {
					if ageVal, err := strconv.Atoi(nm[1]); err == nil && ageVal >= low && ageVal <= high {
						ids = append(ids, ref.Seqnum)
					}
				}
			}
			if len(ids) > 0 {
				return ids
			}
		}
	}

	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.ReplaceAll(s, "-", "")
		s = strings.ReplaceAll(s, " ", "")
		return s
	}

	parts := strings.Split(trimmed, ",")
	ids := make([]int, 0, len(parts))
	for _, p := range parts {
		target := norm(p)
		if target == "" || target == "all" || target == "alldivisions" {
			continue
		}
		found := false
		for _, ref := range ageRefs {
			if norm(ref.Details) == target {
				ids = append(ids, ref.Seqnum)
				found = true
				break
			}
		}
		if !found {
			if seq := getRefSeqnumByName(p); seq != nil {
				ids = append(ids, *seq)
			}
		}
	}
	return ids
}

func parseFlexibleIntList(raw json.RawMessage) []int {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var intSlice []int
	if err := json.Unmarshal(raw, &intSlice); err == nil {
		return intSlice
	}
	var csv string
	if err := json.Unmarshal(raw, &csv); err == nil {
		return parseModuleIDs(csv)
	}
	return nil
}

func resolveSessionAgeCategories(names []string, singleName string, rawIDs json.RawMessage, singleID *int) (string, *int) {
	ageRefs := getAgeCategoryRefs()
	seen := make(map[int]bool)
	ids := make([]int, 0)

	addID := func(id int) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	if singleID != nil && *singleID > 0 {
		addID(*singleID)
	}
	for _, id := range parseFlexibleIntList(rawIDs) {
		addID(id)
	}
	for _, id := range matchAgeCategoryByName(singleName, ageRefs) {
		addID(id)
	}
	for _, n := range names {
		for _, id := range matchAgeCategoryByName(n, ageRefs) {
			addID(id)
		}
	}

	if len(ids) == 0 {
		return "", nil
	}

	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	first := ids[0]
	return strings.Join(parts, ","), &first
}

func getSessionCategoryIDs(s models.TrainingSession) []int {
	ids := parseModuleIDs(s.AgeCategoryIDs)
	if len(ids) == 0 && s.AgeCategoryID != nil && *s.AgeCategoryID > 0 {
		ids = []int{*s.AgeCategoryID}
	}
	return ids
}

func sessionMatchesCategorySet(s models.TrainingSession, allowedCats map[int]bool) bool {
	catIDs := getSessionCategoryIDs(s)
	if len(catIDs) == 0 {
		return true
	}
	for _, cid := range catIDs {
		if allowedCats[cid] {
			return true
		}
	}
	return false
}

func sessionMatchesFilterIDs(s models.TrainingSession, filterIDs []int) bool {
	if len(filterIDs) == 0 {
		return true
	}
	catIDs := getSessionCategoryIDs(s)
	if len(catIDs) == 0 {
		return true
	}
	filterSet := make(map[int]bool, len(filterIDs))
	for _, id := range filterIDs {
		filterSet[id] = true
	}
	for _, cid := range catIDs {
		if filterSet[cid] {
			return true
		}
	}
	return false
}

func formatTrainingSession(s models.TrainingSession, refMap map[int]string) fiber.Map {
	cleanDate := normalizeISODate(s.SessionDate)
	isRegular, dayName := isRegularTrainingDay(cleanDate)
	scheduleType := "Weekday Training"
	if isRegular {
		scheduleType = "Regular Training"
	}

	catIDs := getSessionCategoryIDs(s)
	catNames := make([]string, 0, len(catIDs))
	for _, id := range catIDs {
		if name, ok := refMap[id]; ok && strings.TrimSpace(name) != "" {
			catNames = append(catNames, name)
		}
	}
	catLabel := strings.Join(catNames, ", ")

	startTime := ""
	if s.StartTime != nil {
		startTime = strings.TrimSpace(*s.StartTime)
	}
	endTime := ""
	if s.EndTime != nil {
		endTime = strings.TrimSpace(*s.EndTime)
	}

	coachName := ""
	if s.Coach != nil {
		if s.Coach.Profile != nil {
			coachName = strings.TrimSpace(s.Coach.Profile.FirstName + " " + s.Coach.Profile.LastName)
		}
		if coachName == "" {
			coachName = s.Coach.Username
		}
	}

	return fiber.Map{
		"id":               s.SessionID,
		"session_id":       s.SessionID,
		"title":            s.Title,
		"session_date":     cleanDate,
		"day_name":         dayName,
		"schedule_type":    scheduleType,
		"start_time":       startTime,
		"end_time":         endTime,
		"venue":            s.Venue,
		"location":         s.Venue,
		"age_category_id":  s.AgeCategoryID,
		"age_category_ids": catIDs,
		"age_categories":   catNames,
		"age_category":     catLabel,
		"remarks":          s.Remarks,
		"coach_user_id":    s.CoachUserID,
		"coach_name":       coachName,
		"created_at":       s.CreatedAt,
	}
}

func isRegularTrainingDay(dateStr string) (bool, string) {
	t, err := time.Parse("2006-01-02", normalizeISODate(dateStr))
	if err != nil {
		return false, ""
	}
	wd := t.Weekday()
	return wd == time.Saturday || wd == time.Sunday, wd.String()
}

func resolveAttendanceStatus(statusID *int, statusName string) (*int, string, error) {
	if strings.TrimSpace(statusName) != "" {
		lower := strings.ToLower(strings.TrimSpace(statusName))
		if lower != "present" && lower != "absent" {
			return nil, "", fmt.Errorf("status must be Present or Absent")
		}
		seq := getRefSeqnumByName(statusName)
		if seq == nil {
			if lower == "present" {
				id := 32
				seq = &id
			} else {
				id := 33
				seq = &id
			}
		}
		return seq, lower, nil
	}

	if statusID != nil {
		refMap := getRefMap()
		name := strings.ToLower(strings.TrimSpace(refMap[*statusID]))
		if name != "present" && name != "absent" {
			return nil, "", fmt.Errorf("status_id must be Present or Absent")
		}
		return statusID, name, nil
	}

	return nil, "", fmt.Errorf("status is required (Present or Absent)")
}

func GetTrainingSessions(c *fiber.Ctx) error {
	db := database.Get()
	query := db.Preload("AgeCategory").Preload("Coach.Profile").Order("session_date DESC, session_id DESC")

	if date := normalizeISODate(c.Query("date")); date != "" {
		query = query.Where("session_date = ?", date)
	}
	if month := strings.TrimSpace(c.Query("month")); month != "" {
		query = query.Where("TO_CHAR(session_date, 'YYYY-MM') = ?", month)
	}
	if strings.EqualFold(strings.TrimSpace(c.Query("upcoming")), "true") {
		query = query.Where("session_date >= ?", todayManilaISO()).Order("session_date ASC, session_id ASC")
	}

	var sessions []models.TrainingSession
	query.Find(&sessions)

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)

	var parentCatSet map[int]bool
	var hasLinkedChildren bool
	if roleID == models.RefRoleParent {
		childIDs := getParentChildIDs(userID)
		hasLinkedChildren = len(childIDs) > 0
		parentCatSet = getParentChildAgeCategoryIDs(userID)
	}

	ageRefs := getAgeCategoryRefs()
	var filterIDs []int
	if ageCat := strings.TrimSpace(c.Query("age_category")); ageCat != "" {
		filterIDs = matchAgeCategoryByName(ageCat, ageRefs)
	} else if ageCatID := strings.TrimSpace(c.Query("age_category_id")); ageCatID != "" {
		filterIDs = parseModuleIDs(ageCatID)
	}

	refMap := getRefMap()
	result := make([]fiber.Map, 0, len(sessions))
	for _, s := range sessions {
		if roleID == models.RefRoleParent {
			if !hasLinkedChildren || !sessionMatchesCategorySet(s, parentCatSet) {
				continue
			}
		}
		if len(filterIDs) > 0 && !sessionMatchesFilterIDs(s, filterIDs) {
			continue
		}
		result = append(result, formatTrainingSession(s, refMap))
	}

	return c.JSON(result)
}

func CreateTrainingSession(c *fiber.Ctx) error {
	var req struct {
		Title          string          `json:"title"`
		SessionDate    string          `json:"session_date"`
		StartTime      *string         `json:"start_time"`
		EndTime        *string         `json:"end_time"`
		Venue          string          `json:"venue"`
		Location       string          `json:"location"`
		AgeCategory    string          `json:"age_category"`
		AgeCategoryID  *int            `json:"age_category_id"`
		AgeCategories  []string        `json:"age_categories"`
		AgeCategoryIDs json.RawMessage `json:"age_category_ids"`
		Remarks        string          `json:"remarks"`
		Description    string          `json:"description"`
		CoachUserID    *int            `json:"coach_user_id"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	sessionDate := normalizeISODate(req.SessionDate)
	if strings.TrimSpace(req.Title) == "" || sessionDate == "" {
		return c.Status(400).JSON(fiber.Map{"error": "title and session_date are required"})
	}

	catCSV, firstCatID := resolveSessionAgeCategories(req.AgeCategories, req.AgeCategory, req.AgeCategoryIDs, req.AgeCategoryID)

	venue := strings.TrimSpace(req.Venue)
	if venue == "" {
		venue = strings.TrimSpace(req.Location)
	}

	remarks := strings.TrimSpace(req.Remarks)
	if remarks == "" {
		remarks = strings.TrimSpace(req.Description)
	}

	coachID := req.CoachUserID
	if coachID == nil {
		if uid, ok := c.Locals("user_id").(int); ok && uid > 0 {
			coachID = &uid
		}
	}

	session := models.TrainingSession{
		Title:          strings.TrimSpace(req.Title),
		SessionDate:    sessionDate,
		StartTime:      normalizeOptionalTime(req.StartTime),
		EndTime:        normalizeOptionalTime(req.EndTime),
		Venue:          venue,
		AgeCategoryID:  firstCatID,
		AgeCategoryIDs: catCSV,
		Remarks:        remarks,
		CoachUserID:    coachID,
	}

	db := database.Get()
	if err := db.Create(&session).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	db.Preload("AgeCategory").Preload("Coach.Profile").First(&session, session.SessionID)
	formatted := formatTrainingSession(session, getRefMap())
	return c.Status(201).JSON(fiber.Map{
		"message":    "Training session created",
		"session_id": session.SessionID,
		"session":    formatted,
		"data":       formatted,
	})
}

func UpdateTrainingSession(c *fiber.Ctx) error {
	db := database.Get()
	var session models.TrainingSession
	if err := db.First(&session, c.Params("id")).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Training session not found"})
	}

	var req struct {
		Title          string          `json:"title"`
		SessionDate    string          `json:"session_date"`
		StartTime      *string         `json:"start_time"`
		EndTime        *string         `json:"end_time"`
		Venue          *string         `json:"venue"`
		Location       *string         `json:"location"`
		AgeCategory    *string         `json:"age_category"`
		AgeCategoryID  *int            `json:"age_category_id"`
		AgeCategories  *[]string       `json:"age_categories"`
		AgeCategoryIDs json.RawMessage `json:"age_category_ids"`
		Remarks        *string         `json:"remarks"`
		Description    *string         `json:"description"`
		CoachUserID    *int            `json:"coach_user_id"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if strings.TrimSpace(req.Title) != "" {
		session.Title = strings.TrimSpace(req.Title)
	}
	if cleanDate := normalizeISODate(req.SessionDate); cleanDate != "" {
		session.SessionDate = cleanDate
	}
	if req.StartTime != nil {
		session.StartTime = normalizeOptionalTime(req.StartTime)
	}
	if req.EndTime != nil {
		session.EndTime = normalizeOptionalTime(req.EndTime)
	}
	if req.Venue != nil {
		session.Venue = strings.TrimSpace(*req.Venue)
	} else if req.Location != nil {
		session.Venue = strings.TrimSpace(*req.Location)
	}
	if req.Remarks != nil {
		session.Remarks = strings.TrimSpace(*req.Remarks)
	} else if req.Description != nil {
		session.Remarks = strings.TrimSpace(*req.Description)
	}

	hasCategoryUpdate := req.AgeCategories != nil || req.AgeCategory != nil || req.AgeCategoryID != nil || (len(req.AgeCategoryIDs) > 0 && string(req.AgeCategoryIDs) != "null")
	if hasCategoryUpdate {
		var cats []string
		if req.AgeCategories != nil {
			cats = *req.AgeCategories
		}
		singleCat := ""
		if req.AgeCategory != nil {
			singleCat = *req.AgeCategory
		}
		catCSV, firstCatID := resolveSessionAgeCategories(cats, singleCat, req.AgeCategoryIDs, req.AgeCategoryID)
		session.AgeCategoryIDs = catCSV
		session.AgeCategoryID = firstCatID
	}

	if req.CoachUserID != nil {
		session.CoachUserID = req.CoachUserID
	}

	if err := db.Save(&session).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	db.Preload("AgeCategory").Preload("Coach.Profile").First(&session, session.SessionID)
	formatted := formatTrainingSession(session, getRefMap())
	return c.JSON(fiber.Map{
		"message":    "Training session updated",
		"session_id": session.SessionID,
		"session":    formatted,
		"data":       formatted,
	})
}

func DeleteTrainingSession(c *fiber.Ctx) error {
	sessionID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid session_id"})
	}
	res := database.Get().Where("session_id = ?", sessionID).Delete(&models.TrainingSession{})
	if res.Error != nil {
		return c.Status(500).JSON(fiber.Map{"error": res.Error.Error()})
	}
	if res.RowsAffected == 0 {
		return c.Status(404).JSON(fiber.Map{"error": "Training session not found"})
	}
	return c.JSON(fiber.Map{"message": "Training session deleted"})
}

func GetSessionAttendance(c *fiber.Ctx) error {
	sessionID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid session_id"})
	}

	db := database.Get()
	var session models.TrainingSession
	if err := db.Preload("AgeCategory").Preload("Coach.Profile").First(&session, sessionID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Training session not found"})
	}

	refMap := getRefMap()
	formattedSession := formatTrainingSession(session, refMap)

	playerQuery := db.Model(&models.Player{})

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID == models.RefRoleParent {
		childIDs := getParentChildIDs(userID)
		parentCats := getParentChildAgeCategoryIDs(userID)
		if len(childIDs) == 0 || !sessionMatchesCategorySet(session, parentCats) {
			return c.Status(403).JSON(fiber.Map{
				"error": "Forbidden: this training session is not assigned to your child's age category",
			})
		}
		playerQuery = playerQuery.Where("player_id IN ?", childIDs)
	}

	catIDs := getSessionCategoryIDs(session)
	if len(catIDs) > 0 && strings.ToLower(c.Query("all_players")) != "true" {
		playerQuery = playerQuery.Where("age_category_id IN ?", catIDs)
	}

	var players []models.Player
	playerQuery.Order("last_name ASC, first_name ASC").Find(&players)

	var records []models.PlayerAttendance
	db.Preload("Status").Where("session_id = ?", sessionID).Find(&records)

	attByPlayer := make(map[int]models.PlayerAttendance, len(records))
	for _, r := range records {
		attByPlayer[r.PlayerID] = r
	}

	presentCount, absentCount, unmarkedCount := 0, 0, 0

	rows := make([]fiber.Map, 0, len(players))
	for _, p := range players {
		ageCategory, position := "", ""
		if p.AgeCategoryID != nil {
			ageCategory = refMap[*p.AgeCategoryID]
		}
		if p.PositionID != nil {
			position = refMap[*p.PositionID]
		}

		var attendanceID *int
		var statusID *int
		statusName := ""
		var checkInTime *time.Time
		remarks := ""

		if rec, ok := attByPlayer[p.PlayerID]; ok {
			idCopy := rec.AttendanceID
			attendanceID = &idCopy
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

		rows = append(rows, fiber.Map{
			"player_id":      p.PlayerID,
			"player_user_id": p.PlayerID,
			"first_name":     p.FirstName,
			"last_name":      p.LastName,
			"full_name":      strings.TrimSpace(p.FirstName + " " + p.LastName),
			"jersey_number":  p.JerseyNumber,
			"is_scholar":     p.IsScholar,
			"is_guest":       p.IsGuest && !p.IsScholar,
			"age_category":   ageCategory,
			"position":       position,
			"avatar_url":     p.AvatarURL,
			"attendance_id":  attendanceID,
			"status_id":      statusID,
			"status":         statusName,
			"attended":       attended,
			"check_in_time":  checkInTime,
			"remarks":        remarks,
		})
	}

	return c.JSON(fiber.Map{
		"session": formattedSession,
		"summary": fiber.Map{
			"total_players": len(rows),
			"present":       presentCount,
			"absent":        absentCount,
			"unmarked":      unmarkedCount,
		},
		"players": rows,
	})
}

func upsertPlayerAttendance(sessionID, playerID int, statusID *int, statusName, remarks string, recordedBy *int) (models.PlayerAttendance, error) {
	resolvedID, lowerStatus, err := resolveAttendanceStatus(statusID, statusName)
	if err != nil {
		return models.PlayerAttendance{}, err
	}

	var checkIn *time.Time
	if lowerStatus == "present" {
		now := time.Now().In(manilaTZ)
		checkIn = &now
	}

	db := database.Get()
	var record models.PlayerAttendance

	err = db.Where("session_id = ? AND player_id = ?", sessionID, playerID).First(&record).Error
	if err != nil {
		record = models.PlayerAttendance{
			SessionID:   sessionID,
			PlayerID:    playerID,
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

func RecordAttendance(c *fiber.Ctx) error {
	var req struct {
		SessionID    int    `json:"session_id"`
		PlayerID     int    `json:"player_id"`
		PlayerUserID int    `json:"player_user_id"`
		StatusID     *int   `json:"status_id"`
		Status       string `json:"status"`
		Remarks      string `json:"remarks"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	pid := req.PlayerID
	if pid == 0 {
		pid = req.PlayerUserID
	}

	if req.SessionID == 0 || pid == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "session_id and player_id are required"})
	}

	var recordedBy *int
	if uid, ok := c.Locals("user_id").(int); ok && uid > 0 {
		recordedBy = &uid
	}

	record, err := upsertPlayerAttendance(req.SessionID, pid, req.StatusID, req.Status, req.Remarks, recordedBy)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	database.Get().Preload("Status").Preload("Player").First(&record, record.AttendanceID)
	return c.JSON(fiber.Map{
		"message": "Attendance saved",
		"data":    record,
	})
}

func RecordBulkAttendance(c *fiber.Ctx) error {
	var req struct {
		SessionID int `json:"session_id"`
		Records   []struct {
			PlayerID     int    `json:"player_id"`
			PlayerUserID int    `json:"player_user_id"`
			StatusID     *int   `json:"status_id"`
			Status       string `json:"status"`
			Remarks      string `json:"remarks"`
		} `json:"records"`
	}

	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if req.SessionID == 0 || len(req.Records) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "session_id and records are required"})
	}

	var recordedBy *int
	if uid, ok := c.Locals("user_id").(int); ok && uid > 0 {
		recordedBy = &uid
	}

	saved := 0
	for _, item := range req.Records {
		pid := item.PlayerID
		if pid == 0 {
			pid = item.PlayerUserID
		}
		if pid == 0 {
			continue
		}
		if _, err := upsertPlayerAttendance(req.SessionID, pid, item.StatusID, item.Status, item.Remarks, recordedBy); err == nil {
			saved++
		}
	}

	return c.JSON(fiber.Map{
		"message": "Bulk attendance saved",
		"saved":   saved,
	})
}

func GetPlayerAttendanceHistory(c *fiber.Ctx) error {
	playerID, err := strconv.Atoi(c.Params("player_id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid player_id"})
	}

	if !canAccessPlayer(c, playerID) {
		return c.Status(403).JSON(fiber.Map{"error": "Forbidden: you are not allowed to view this player's attendance"})
	}

	db := database.Get()
	var player models.Player
	if err := db.First(&player, playerID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "Player not found"})
	}

	targetDate := normalizeISODate(c.Query("date"))
	month := strings.TrimSpace(c.Query("month"))
	fromDate := normalizeISODate(c.Query("from"))
	toDate := normalizeISODate(c.Query("to"))
	today := todayManilaISO()

	query := db.Preload("Session.AgeCategory").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = player_attendance.session_id").
		Where("player_attendance.player_id = ?", playerID)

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

	var records []models.PlayerAttendance
	query.Order("training_sessions.session_date DESC, player_attendance.created_at DESC").Find(&records)

	refMap := getRefMap()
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
			"attendance_id": r.AttendanceID,
			"session_id":    r.SessionID,
			"date":          sessionDate,
			"session_title": sessionTitle,
			"venue":         venue,
			"status_id":     r.StatusID,
			"status":        statusName,
			"attended":      attended,
			"check_in_time": r.CheckInTime,
			"remarks":       r.Remarks,
		})
	}

	totalCount := present + absent
	rate := 0.0
	if totalCount > 0 {
		rate = float64(present) / float64(totalCount) * 100
	}

	return c.JSON(fiber.Map{
		"player":         formatPlayer(player, refMap),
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

func GetAllPlayersAttendanceHistory(c *fiber.Ctx) error {
	db := database.Get()
	today := todayManilaISO()

	playerQuery := db.Model(&models.Player{})

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)
	if roleID == models.RefRoleParent {
		childIDs := getParentChildIDs(userID)
		if len(childIDs) == 0 {
			return c.JSON(fiber.Map{"today": today, "count": 0, "players": []fiber.Map{}})
		}
		playerQuery = playerQuery.Where("player_id IN ?", childIDs)
	}

	if ageCat := strings.TrimSpace(c.Query("age_category")); ageCat != "" {
		if seq := getRefSeqnumByName(ageCat); seq != nil {
			playerQuery = playerQuery.Where("age_category_id = ?", *seq)
		}
	} else if ageCatID := strings.TrimSpace(c.Query("age_category_id")); ageCatID != "" {
		playerQuery = playerQuery.Where("age_category_id = ?", ageCatID)
	}

	var players []models.Player
	playerQuery.Order("last_name ASC, first_name ASC").Find(&players)

	attQuery := db.Preload("Session").
		Preload("Status").
		Joins("JOIN training_sessions ON training_sessions.session_id = player_attendance.session_id")

	if month := strings.TrimSpace(c.Query("month")); month != "" {
		attQuery = attQuery.Where("TO_CHAR(training_sessions.session_date, 'YYYY-MM') = ?", month)
	}
	if fromDate := normalizeISODate(c.Query("from")); fromDate != "" {
		attQuery = attQuery.Where("training_sessions.session_date >= ?", fromDate)
	}
	if toDate := normalizeISODate(c.Query("to")); toDate != "" {
		attQuery = attQuery.Where("training_sessions.session_date <= ?", toDate)
	}

	var allRecords []models.PlayerAttendance
	attQuery.Order("training_sessions.session_date DESC, player_attendance.created_at DESC").Find(&allRecords)

	recordsByPlayer := make(map[int][]models.PlayerAttendance)
	for _, r := range allRecords {
		recordsByPlayer[r.PlayerID] = append(recordsByPlayer[r.PlayerID], r)
	}

	refMap := getRefMap()
	result := make([]fiber.Map, 0, len(players))

	for _, p := range players {
		ageCategory, position := "", ""
		if p.AgeCategoryID != nil {
			ageCategory = refMap[*p.AgeCategoryID]
		}
		if p.PositionID != nil {
			position = refMap[*p.PositionID]
		}

		pRecords := recordsByPlayer[p.PlayerID]
		present, absent := 0, 0
		attendedToday := false
		todayStatus := ""
		history := make([]fiber.Map, 0, len(pRecords))

		for _, r := range pRecords {
			statusName := ""
			if r.Status != nil {
				statusName = r.Status.Details
			}
			sessionDate, sessionTitle := "", ""
			if r.Session != nil {
				sessionDate = normalizeISODate(r.Session.SessionDate)
				sessionTitle = r.Session.Title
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
				"attendance_id": r.AttendanceID,
				"session_id":    r.SessionID,
				"date":          sessionDate,
				"session_title": sessionTitle,
				"status":        statusName,
				"attended":      attended,
				"check_in_time": r.CheckInTime,
				"remarks":       r.Remarks,
			})
		}

		totalCount := present + absent
		rate := 0.0
		if totalCount > 0 {
			rate = float64(present) / float64(totalCount) * 100
		}

		result = append(result, fiber.Map{
			"player_id":      p.PlayerID,
			"player_user_id": p.PlayerID,
			"first_name":     p.FirstName,
			"last_name":      p.LastName,
			"full_name":      strings.TrimSpace(p.FirstName + " " + p.LastName),
			"jersey_number":  p.JerseyNumber,
			"is_scholar":     p.IsScholar,
			"is_guest":       p.IsGuest && !p.IsScholar,
			"age_category":   ageCategory,
			"position":       position,
			"avatar_url":     p.AvatarURL,
			"attended_today": attendedToday,
			"today_status":   todayStatus,
			"summary": fiber.Map{
				"total":           totalCount,
				"present":         present,
				"absent":          absent,
				"attendance_rate": rate,
			},
			"history": history,
		})
	}

	return c.JSON(fiber.Map{
		"today":   today,
		"count":   len(result),
		"players": result,
	})
}

func GetDailyAttendance(c *fiber.Ctx) error {
	date := normalizeISODate(c.Query("date"))
	if date == "" {
		date = todayManilaISO()
	}

	isRegular, dayName := isRegularTrainingDay(date)
	db := database.Get()
	refMap := getRefMap()

	userID, _ := c.Locals("user_id").(int)
	roleID, _ := c.Locals("role_id").(int)

	var childIDs []int
	var parentCatSet map[int]bool
	if roleID == models.RefRoleParent {
		childIDs = getParentChildIDs(userID)
		parentCatSet = getParentChildAgeCategoryIDs(userID)
	}

	var rawSessions []models.TrainingSession
	db.Preload("AgeCategory").Preload("Coach.Profile").
		Where("session_date = ?", date).
		Order("session_id ASC").
		Find(&rawSessions)

	visibleSessions := make([]models.TrainingSession, 0, len(rawSessions))
	for _, s := range rawSessions {
		if roleID == models.RefRoleParent {
			if len(childIDs) == 0 || !sessionMatchesCategorySet(s, parentCatSet) {
				continue
			}
		}
		visibleSessions = append(visibleSessions, s)
	}

	hasSession := len(visibleSessions) > 0
	isTrainingDay := isRegular || hasSession
	scheduleType := "No Training Scheduled"
	if isRegular {
		scheduleType = "Regular Training"
	} else if hasSession {
		scheduleType = "Added Training Session"
	}

	formattedSessions := make([]fiber.Map, 0, len(visibleSessions))
	for _, s := range visibleSessions {
		formattedSessions = append(formattedSessions, formatTrainingSession(s, refMap))
	}

	var activeSession *models.TrainingSession
	requestedSessionID, _ := strconv.Atoi(strings.TrimSpace(c.Query("session_id")))
	if requestedSessionID > 0 {
		for i := range visibleSessions {
			if visibleSessions[i].SessionID == requestedSessionID {
				activeSession = &visibleSessions[i]
				break
			}
		}
	}
	if activeSession == nil && len(visibleSessions) > 0 {
		activeSession = &visibleSessions[0]
	}

	playerQuery := db.Model(&models.Player{})

	if roleID == models.RefRoleParent {
		if len(childIDs) == 0 {
			return c.JSON(fiber.Map{
				"date":            date,
				"day_name":        dayName,
				"is_training_day": isTrainingDay,
				"schedule_type":   scheduleType,
				"session_id":      nil,
				"sessions":        formattedSessions,
				"summary":         fiber.Map{"total_players": 0, "present": 0, "absent": 0, "unmarked": 0},
				"players":         []fiber.Map{},
			})
		}
		playerQuery = playerQuery.Where("player_id IN ?", childIDs)
	}

	if activeSession != nil && strings.ToLower(c.Query("all_players")) != "true" {
		if catIDs := getSessionCategoryIDs(*activeSession); len(catIDs) > 0 {
			playerQuery = playerQuery.Where("age_category_id IN ?", catIDs)
		}
	}

	if ageCat := strings.TrimSpace(c.Query("age_category")); ageCat != "" {
		if ids := matchAgeCategoryByName(ageCat, getAgeCategoryRefs()); len(ids) > 0 {
			playerQuery = playerQuery.Where("age_category_id IN ?", ids)
		}
	} else if ageCatID := strings.TrimSpace(c.Query("age_category_id")); ageCatID != "" {
		if ids := parseModuleIDs(ageCatID); len(ids) > 0 {
			playerQuery = playerQuery.Where("age_category_id IN ?", ids)
		}
	}

	var players []models.Player
	playerQuery.Order("last_name ASC, first_name ASC").Find(&players)

	attByPlayer := make(map[int]models.PlayerAttendance)
	if activeSession != nil {
		var records []models.PlayerAttendance
		db.Preload("Status").Where("session_id = ?", activeSession.SessionID).Find(&records)
		for _, r := range records {
			attByPlayer[r.PlayerID] = r
		}
	}

	presentCount, absentCount, unmarkedCount := 0, 0, 0

	rows := make([]fiber.Map, 0, len(players))
	for _, p := range players {
		ageCategory, position := "", ""
		if p.AgeCategoryID != nil {
			ageCategory = refMap[*p.AgeCategoryID]
		}
		if p.PositionID != nil {
			position = refMap[*p.PositionID]
		}

		var attendanceID *int
		var sessionID *int
		var statusID *int
		statusName := ""
		var checkInTime *time.Time
		remarks := ""

		if rec, ok := attByPlayer[p.PlayerID]; ok {
			aID := rec.AttendanceID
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

		rows = append(rows, fiber.Map{
			"player_id":      p.PlayerID,
			"player_user_id": p.PlayerID,
			"first_name":     p.FirstName,
			"last_name":      p.LastName,
			"full_name":      strings.TrimSpace(p.FirstName + " " + p.LastName),
			"jersey_number":  p.JerseyNumber,
			"is_scholar":     p.IsScholar,
			"is_guest":       p.IsGuest && !p.IsScholar,
			"age_category":   ageCategory,
			"position":       position,
			"avatar_url":     p.AvatarURL,
			"session_id":     sessionID,
			"attendance_id":  attendanceID,
			"status_id":      statusID,
			"status":         statusName,
			"attended":       attended,
			"check_in_time":  checkInTime,
			"remarks":        remarks,
		})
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
			"total_players": len(rows),
			"present":       presentCount,
			"absent":        absentCount,
			"unmarked":      unmarkedCount,
		},
		"players": rows,
	})
}

func RecordDailyAttendance(c *fiber.Ctx) error {
	var req struct {
		Date         string `json:"date"`
		SessionID    int    `json:"session_id"`
		PlayerID     int    `json:"player_id"`
		PlayerUserID int    `json:"player_user_id"`
		StatusID     *int   `json:"status_id"`
		Status       string `json:"status"`
		Remarks      string `json:"remarks"`
		Records      []struct {
			PlayerID     int    `json:"player_id"`
			PlayerUserID int    `json:"player_user_id"`
			StatusID     *int   `json:"status_id"`
			Status       string `json:"status"`
			Remarks      string `json:"remarks"`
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
	if uid, ok := c.Locals("user_id").(int); ok && uid > 0 {
		recordedBy = &uid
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
		saved := 0
		for _, item := range req.Records {
			pid := item.PlayerID
			if pid == 0 {
				pid = item.PlayerUserID
			}
			if pid == 0 {
				continue
			}
			if _, err := upsertPlayerAttendance(session.SessionID, pid, item.StatusID, item.Status, item.Remarks, recordedBy); err == nil {
				saved++
			}
		}
		return c.JSON(fiber.Map{
			"message":    "Daily attendance saved",
			"date":       date,
			"day_name":   dayName,
			"session_id": session.SessionID,
			"saved":      saved,
		})
	}

	pid := req.PlayerID
	if pid == 0 {
		pid = req.PlayerUserID
	}
	if pid == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "player_id or records is required"})
	}

	record, err := upsertPlayerAttendance(session.SessionID, pid, req.StatusID, req.Status, req.Remarks, recordedBy)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}

	db.Preload("Status").Preload("Player").First(&record, record.AttendanceID)
	return c.JSON(fiber.Map{
		"message":    "Daily attendance saved",
		"date":       date,
		"day_name":   dayName,
		"session_id": session.SessionID,
		"data":       record,
	})
}
