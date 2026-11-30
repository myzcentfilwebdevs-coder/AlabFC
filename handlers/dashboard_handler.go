package handlers

import (
	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

func GetDashboard(c *fiber.Ctx) error {
	userID, _ := c.Locals("user_id").(int)
	db := database.Get()

	var user models.User
	if err := db.Preload("Profile").First(&user, userID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "User not found"})
	}

	roleID := user.RoleID
	roleName := getRoleName(roleID)
	moduleIDs, modules := getRoleModules(roleID)

	var playerIDs []int
	var children []models.ParentPlayer
	var parentCatSet map[int]bool

	if roleID == models.RefRoleParent {
		db.Preload("Player").Where("parent_user_id = ?", userID).Find(&children)
		parentCatSet = make(map[int]bool)
		for _, ch := range children {
			playerIDs = append(playerIDs, ch.PlayerID)
			if ch.Player != nil && ch.Player.AgeCategoryID != nil && *ch.Player.AgeCategoryID > 0 {
				parentCatSet[*ch.Player.AgeCategoryID] = true
			}
		}
	}

	var upcomingTournaments []models.Tournament
	db.Where("status_id = 37 OR start_date >= CURRENT_DATE").
		Order("start_date ASC").
		Limit(5).
		Find(&upcomingTournaments)

	var totalUpcomingTournaments int64
	db.Model(&models.Tournament{}).
		Where("status_id = 37 OR start_date >= CURRENT_DATE").
		Count(&totalUpcomingTournaments)

	var rawSessions []models.TrainingSession
	db.Preload("AgeCategory").Preload("Coach.Profile").
		Where("session_date >= ?", todayManilaISO()).
		Order("session_date ASC, session_id ASC").
		Find(&rawSessions)

	refMap := getRefMap()
	upcomingSessions := make([]fiber.Map, 0)
	for _, s := range rawSessions {
		if roleID == models.RefRoleParent {
			if len(playerIDs) == 0 || !sessionMatchesCategorySet(s, parentCatSet) {
				continue
			}
		}
		upcomingSessions = append(upcomingSessions, formatTrainingSession(s, refMap))
		if len(upcomingSessions) >= 10 {
			break
		}
	}

	var totalPlayers int64
	if roleID == models.RefRoleParent {
		totalPlayers = int64(len(playerIDs))
	} else {
		db.Model(&models.Player{}).Count(&totalPlayers)
	}

	var recentAttendance []models.PlayerAttendance
	if roleID == models.RefRoleAdmin || roleID == models.RefRoleCoach {
		db.Preload("Player").Preload("Status").Order("created_at DESC").Limit(10).Find(&recentAttendance)
	} else if len(playerIDs) > 0 {
		db.Preload("Player").Preload("Status").Where("player_id IN ?", playerIDs).Order("created_at DESC").Limit(10).Find(&recentAttendance)
	} else {
		recentAttendance = []models.PlayerAttendance{}
	}

	var pendingSOAs []models.StatementOfAccount
	var totalBalance float64

	if roleID == models.RefRoleAdmin {
		db.Preload("Player").Preload("Status").
			Where("status_id IN ?", []int{models.RefSOAUnpaid, models.RefSOAPartial, 45}).
			Order("due_date ASC").
			Limit(10).
			Find(&pendingSOAs)
		db.Model(&models.StatementOfAccount{}).
			Where("status_id IN ?", []int{models.RefSOAUnpaid, models.RefSOAPartial, 45}).
			Select("COALESCE(SUM(balance), 0)").
			Scan(&totalBalance)
	} else if roleID == models.RefRoleParent {
		query := db.Preload("Player").Preload("Status").Where("parent_user_id = ?", userID)
		if len(playerIDs) > 0 {
			query = db.Preload("Player").Preload("Status").Where("parent_user_id = ? OR player_id IN ?", userID, playerIDs)
		}
		query.Order("due_date ASC").Limit(10).Find(&pendingSOAs)
		for _, soa := range pendingSOAs {
			totalBalance += soa.Balance
		}
	} else {
		pendingSOAs = []models.StatementOfAccount{}
	}

	return c.JSON(fiber.Map{
		"user":      user,
		"role_id":   roleID,
		"role_name": roleName,
		"access": fiber.Map{
			"module_ids": moduleIDs,
			"modules":    modules,
		},
		"stats": fiber.Map{
			"upcoming_tournaments": totalUpcomingTournaments,
			"upcoming_sessions":    len(upcomingSessions),
			"total_players":        totalPlayers,
			"pending_soa_count":    len(pendingSOAs),
			"total_balance":        totalBalance,
		},
		"children":             children,
		"upcoming_tournaments": upcomingTournaments,
		"upcoming_sessions":    upcomingSessions,
		"recent_attendance":    recentAttendance,
		"soas":                 pendingSOAs,
	})
}
