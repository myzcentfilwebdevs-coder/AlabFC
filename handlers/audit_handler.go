package handlers

import (
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"alabapi/database"
	"alabapi/models"

	"github.com/gofiber/fiber/v2"
)

var (
	tableCacheMu sync.RWMutex
	tableCache   = make(map[string]tableCacheEntry)
)

type tableCacheEntry struct {
	exists    bool
	checkedAt time.Time
}

func dbHasTable(tableName string) bool {
	key := strings.ToLower(strings.TrimSpace(tableName))
	if key == "" {
		return false
	}

	tableCacheMu.RLock()
	if entry, ok := tableCache[key]; ok {
		if entry.exists || time.Since(entry.checkedAt) < 30*time.Second {
			tableCacheMu.RUnlock()
			return entry.exists
		}
	}
	tableCacheMu.RUnlock()

	db := database.Get()
	if db == nil {
		return false
	}

	var cnt int64
	err := db.Raw(`
		SELECT COUNT(*)
		FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name = ?
	`, key).Scan(&cnt).Error
	exists := err == nil && cnt > 0

	tableCacheMu.Lock()
	tableCache[key] = tableCacheEntry{exists: exists, checkedAt: time.Now()}
	tableCacheMu.Unlock()
	return exists
}

func RecordAuditLog(c *fiber.Ctx, action, entityType string, entityID *int, details fiber.Map) {
	var actorUserID *int
	var actorRoleID *int
	ipAddr := ""
	userAgent := ""

	if c != nil {
		if uid, ok := c.Locals("user_id").(int); ok && uid > 0 {
			v := uid
			actorUserID = &v
		}
		if rid, ok := c.Locals("role_id").(int); ok && rid > 0 {
			v := rid
			actorRoleID = &v
		}
		ipAddr = strings.TrimSpace(c.IP())
		userAgent = strings.TrimSpace(c.Get("User-Agent"))
		if len(userAgent) > 250 {
			userAgent = userAgent[:250]
		}
	}

	detailsJSON := "{}"
	if details != nil {
		if raw, err := json.Marshal(details); err == nil {
			detailsJSON = string(raw)
		}
	}

	uidStr := "anonymous"
	if actorUserID != nil {
		uidStr = strconv.Itoa(*actorUserID)
	}
	eidStr := "-"
	if entityID != nil {
		eidStr = strconv.Itoa(*entityID)
	}
	log.Printf("[AUDIT] action=%s entity=%s:%s actor=%s ip=%s details=%s", action, entityType, eidStr, uidStr, ipAddr, detailsJSON)

	if !dbHasTable("audit_logs") {
		return
	}

	entry := models.AuditLog{
		ActorUserID: actorUserID,
		ActorRoleID: actorRoleID,
		Action:      strings.TrimSpace(action),
		EntityType:  strings.TrimSpace(entityType),
		EntityID:    entityID,
		IPAddress:   ipAddr,
		UserAgent:   userAgent,
		Details:     detailsJSON,
		CreatedAt:   time.Now(),
	}

	go func(rec models.AuditLog) {
		if db := database.Get(); db != nil {
			if err := db.Create(&rec).Error; err != nil {
				log.Printf("[AUDIT] failed to save audit_logs row: %v", err)
			}
		}
	}(entry)
}

func GetAuditLogs(c *fiber.Ctx) error {
	if !dbHasTable("audit_logs") {
		return c.JSON(fiber.Map{
			"table_ready": false,
			"count":       0,
			"logs":        []fiber.Map{},
			"message":     "audit_logs table is not yet created in AlabDB.",
		})
	}

	limit := 100
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		if parsed, err := strconv.Atoi(rawLimit); err == nil && parsed > 0 {
			if parsed > 500 {
				parsed = 500
			}
			limit = parsed
		}
	}

	db := database.Get()
	query := db.Model(&models.AuditLog{})

	if action := strings.TrimSpace(c.Query("action")); action != "" {
		query = query.Where("LOWER(action) = LOWER(?)", action)
	}
	if entityType := strings.TrimSpace(c.Query("entity_type")); entityType != "" {
		query = query.Where("LOWER(entity_type) = LOWER(?)", entityType)
	}
	if actorID := strings.TrimSpace(c.Query("actor_user_id")); actorID != "" {
		if parsed, err := strconv.Atoi(actorID); err == nil && parsed > 0 {
			query = query.Where("actor_user_id = ?", parsed)
		}
	}

	var logs []models.AuditLog
	query.Order("created_at DESC, audit_id DESC").Limit(limit).Find(&logs)

	actorIDs := make([]int, 0)
	seen := make(map[int]bool)
	for _, l := range logs {
		if l.ActorUserID != nil && *l.ActorUserID > 0 && !seen[*l.ActorUserID] {
			seen[*l.ActorUserID] = true
			actorIDs = append(actorIDs, *l.ActorUserID)
		}
	}

	actorNames := make(map[int]string)
	if len(actorIDs) > 0 {
		var users []models.User
		db.Preload("Profile").Where("user_id IN ?", actorIDs).Find(&users)
		for _, u := range users {
			name := u.Username
			if u.Profile != nil {
				if full := strings.TrimSpace(u.Profile.FirstName + " " + u.Profile.LastName); full != "" {
					name = full
				}
			}
			actorNames[u.UserID] = name
		}
	}

	refMap := getRefMap()
	result := make([]fiber.Map, 0, len(logs))
	for _, l := range logs {
		actorName := "System / Anonymous"
		if l.ActorUserID != nil && *l.ActorUserID > 0 {
			if n, ok := actorNames[*l.ActorUserID]; ok {
				actorName = n
			} else {
				actorName = "User #" + strconv.Itoa(*l.ActorUserID)
			}
		}
		actorRole := ""
		if l.ActorRoleID != nil && *l.ActorRoleID > 0 {
			actorRole = refMap[*l.ActorRoleID]
		}

		var detailsObj interface{}
		if err := json.Unmarshal([]byte(l.Details), &detailsObj); err != nil {
			detailsObj = l.Details
		}

		result = append(result, fiber.Map{
			"audit_id":      l.AuditID,
			"actor_user_id": l.ActorUserID,
			"actor_name":    actorName,
			"actor_role":    actorRole,
			"action":        l.Action,
			"entity_type":   l.EntityType,
			"entity_id":     l.EntityID,
			"ip_address":    l.IPAddress,
			"user_agent":    l.UserAgent,
			"details":       detailsObj,
			"created_at":    l.CreatedAt,
		})
	}

	return c.JSON(fiber.Map{
		"table_ready": true,
		"count":       len(result),
		"logs":        result,
	})
}
