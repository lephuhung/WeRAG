package types

// Self-service account rights (Decree 13/2023/NĐ-CP on personal data
// protection): consent at sign-up, a copy of one's own data, deleting the
// account, and moving it to another address.

// TermsVersion names the version of the terms of use (/dieu-khoan) and
// the privacy policy (/chinh-sach-bao-mat) a sign-up consents to: the
// "updated" date of frontend-next/lib/legal-content.ts (LEGAL_OPERATOR).
// Bump both together when those pages change.
const TermsVersion = "2026-11-29"

// Audit actions of the account self-service.
const (
	// AuditActionAccountDataExported: the person downloaded the copy of
	// their data (GET /auth/me/export). Details: bytes, truncated.
	AuditActionAccountDataExported AuditAction = "auth.data_exported"
	// AuditActionAccountDeleted: the person deleted their own account.
	AuditActionAccountDeleted AuditAction = "auth.account_deleted"
	// AuditActionSystemUserDeleted: a SuperAdmin deleted an account.
	AuditActionSystemUserDeleted AuditAction = "system.user_deleted"
	// AuditActionAccountEmailChanged: the account moved to a new address
	// through the confirmation link mailed there.
	AuditActionAccountEmailChanged AuditAction = "auth.email_changed"
)

// UserNotificationEmailChanged: the sign-in address of the account was
// changed (payload: none; the body names the new address).
const UserNotificationEmailChanged = "email_changed"

// DeletedUserEmailDomain is the domain of the address an anonymized
// (deleted) account gets: deleted-<id>@deleted.invalid. ".invalid" is
// reserved (RFC 2606), so no mail can ever reach it.
const DeletedUserEmailDomain = "deleted.invalid"
