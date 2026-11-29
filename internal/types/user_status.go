package types

// UserStatusFilter narrows the SuperAdmin user list by account state. The
// three states match the badges of the user-management page and do not
// overlap: a locked account is "disabled" whether or not its address is
// confirmed.
type UserStatusFilter string

const (
	// UserStatusAll (empty) lists every account.
	UserStatusAll UserStatusFilter = ""
	// UserStatusActive: can sign in and the address is confirmed.
	UserStatusActive UserStatusFilter = "active"
	// UserStatusUnverified: not locked, address not confirmed yet.
	UserStatusUnverified UserStatusFilter = "unverified"
	// UserStatusDisabled: locked by a SuperAdmin (users.is_active = false).
	UserStatusDisabled UserStatusFilter = "disabled"
	// UserStatusIdle: not locked and not signed in for UserIdleDays days
	// (never signed in counts from the creation of the account). It may
	// overlap "active" and "unverified".
	UserStatusIdle UserStatusFilter = "idle"
)

// UserIdleDays is the inactivity window of UserStatusIdle.
const UserIdleDays = 90

// IsValid reports whether f is one of the known filters (empty included).
func (f UserStatusFilter) IsValid() bool {
	switch f {
	case UserStatusAll, UserStatusActive, UserStatusUnverified, UserStatusDisabled, UserStatusIdle:
		return true
	}
	return false
}
