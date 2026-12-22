package models

import "time"

type AuditLog struct {
	AuditID     int       `gorm:"primaryKey;column:audit_id" json:"audit_id"`
	ActorUserID *int      `gorm:"column:actor_user_id" json:"actor_user_id"`
	ActorRoleID *int      `gorm:"column:actor_role_id" json:"actor_role_id"`
	Action      string    `gorm:"column:action" json:"action"`
	EntityType  string    `gorm:"column:entity_type" json:"entity_type"`
	EntityID    *int      `gorm:"column:entity_id" json:"entity_id"`
	IPAddress   string    `gorm:"column:ip_address" json:"ip_address"`
	UserAgent   string    `gorm:"column:user_agent" json:"user_agent"`
	Details     string    `gorm:"column:details" json:"details"`
	CreatedAt   time.Time `gorm:"column:created_at" json:"created_at"`
}

func (AuditLog) TableName() string {
	return "audit_logs"
}
