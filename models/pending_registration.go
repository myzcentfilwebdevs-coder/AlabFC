package models

import "time"

type PendingRegistrationRecord struct {
	PendingID     int       `gorm:"primaryKey;column:pending_id" json:"pending_id"`
	Username      string    `gorm:"column:username" json:"username"`
	Email         string    `gorm:"column:email" json:"email"`
	PasswordHash  string    `gorm:"column:password_hash" json:"-"`
	RoleID        int       `gorm:"column:role_id" json:"role_id"`
	StatusID      int       `gorm:"column:status_id" json:"status_id"`
	FirstName     string    `gorm:"column:first_name" json:"first_name"`
	MiddleName    string    `gorm:"column:middle_name" json:"middle_name"`
	LastName      string    `gorm:"column:last_name" json:"last_name"`
	Birthdate     *string   `gorm:"column:birthdate" json:"birthdate"`
	GenderID      *int      `gorm:"column:gender_id" json:"gender_id"`
	PhoneNumber   string    `gorm:"column:phone_number" json:"phone_number"`
	Address       string    `gorm:"column:address" json:"address"`
	AvatarURL     string    `gorm:"column:avatar_url" json:"avatar_url"`
	TotpSecret    string    `gorm:"column:totp_secret" json:"-"`
	EmailToken    string    `gorm:"column:email_token" json:"-"`
	EmailVerified bool      `gorm:"column:email_verified" json:"email_verified"`
	ExpiresAt     time.Time `gorm:"column:expires_at" json:"expires_at"`
	CreatedAt     time.Time `gorm:"column:created_at" json:"created_at"`
}

func (PendingRegistrationRecord) TableName() string {
	return "pending_registrations"
}
