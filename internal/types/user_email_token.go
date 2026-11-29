package types

import "time"

// Purposes of a UserEmailToken.
const (
	// EmailTokenVerify proves the sign-up address (the activation link).
	EmailTokenVerify = "verify"
	// EmailTokenReset lets the owner of the address set a new password.
	EmailTokenReset = "reset"
	// EmailTokenChangeEmail moves the account to the address it was
	// mailed to (PendingEmail).
	EmailTokenChangeEmail = "change_email"
	// EmailTokenRevertEmail, mailed to the old address after a change,
	// moves the account back there (PendingEmail = the old address).
	EmailTokenRevertEmail = "revert_email"
	// EmailTokenDeleteAccount confirms the deletion of an account that has
	// no usable password (provisioned through OIDC).
	EmailTokenDeleteAccount = "delete_account"
)

// Lifetimes of the mailed links.
const (
	EmailVerifyTokenTTL = 24 * time.Hour
	EmailResetTokenTTL  = time.Hour
	EmailChangeTokenTTL = 24 * time.Hour
	EmailRevertTokenTTL = 72 * time.Hour
	EmailDeleteTokenTTL = time.Hour
	// EmailTokenResendCooldown is the least time between two mails of the
	// same purpose to one account (abuse and mailbox flooding).
	EmailTokenResendCooldown = 60 * time.Second
)

// UserEmailToken is one mailed one-time link (migration 000205). The mail
// carries the random token; the row keeps only its SHA-256.
type UserEmailToken struct {
	ID        string `json:"id"         gorm:"type:varchar(36);primaryKey"`
	UserID    string `json:"user_id"    gorm:"type:varchar(36);not null;index:idx_user_email_tokens_user_purpose"`
	Purpose   string `json:"purpose"    gorm:"type:varchar(16);not null;index:idx_user_email_tokens_user_purpose"`
	TokenHash string `json:"-"          gorm:"type:varchar(64);not null;uniqueIndex"`
	Email     string `json:"email"      gorm:"type:varchar(255);not null;default:''"`
	// PendingEmail is the new address of a change_email link (migration
	// 000209); "" for the other purposes.
	PendingEmail string     `json:"pending_email" gorm:"type:varchar(255);not null;default:''"`
	ExpiresAt    time.Time  `json:"expires_at" gorm:"not null"`
	UsedAt       *time.Time `json:"used_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

// TableName returns the table name.
func (UserEmailToken) TableName() string { return "user_email_tokens" }
