package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
)

// Sentinel errors returned by tenantInvitationService. Callers compare
// with errors.Is to render the appropriate HTTP responses.
var (
	// ErrInvitationNotFound is returned when no invitation row matches
	// the supplied id.
	ErrInvitationNotFound = errors.New("invitation not found")

	// ErrPendingInvitationExists is returned by Create when a pending
	// invitation for (tenant, invitee) is already in flight. The
	// handler maps this to 409.
	ErrPendingInvitationExists = errors.New("a pending invitation for this user already exists")

	// ErrAlreadyMember is returned by Create when the invitee is
	// already an active member of the tenant; sending an invite would
	// be a no-op at best and a confusing UX at worst.
	ErrAlreadyMember = errors.New("user is already an active member of the organization")

	// ErrInvitationNotPending is returned by Accept / Decline / Revoke
	// when the row exists but has already been finalised. Maps to 409.
	ErrInvitationNotPending = errors.New("invitation is no longer pending")

	// ErrInvitationExpired is returned by Accept / Decline when the
	// pending row has aged past its expires_at. Maps to 410.
	ErrInvitationExpired = errors.New("invitation has expired")

	// ErrInvitationForbidden is returned by Accept / Decline when the
	// caller is not the invitee. Owner-driven Revoke is gated at the
	// route layer so this error only surfaces on the /me/ paths.
	ErrInvitationForbidden = errors.New("only the invitee can accept or decline this invitation")

	// ErrInvitationTokenInvalid is returned by LookupByToken /
	// AcceptByToken when the supplied plaintext token does not match
	// any active share-link row. The handler maps this to 410 Gone.
	// We deliberately collapse "unknown" / "expired" / "revoked" into
	// a single sentinel so an attacker can't probe which slots used
	// to exist.
	ErrInvitationTokenInvalid = errors.New("invitation token is invalid or has been revoked")

	// ErrInvitationTenantGone is returned by Create when the organization
	// does not exist (deleted) or is not one people join (a configuration
	// profile, the public portal). Accept and the share-link paths treat a
	// deleted organization as a missing invitation instead.
	ErrInvitationTenantGone = errors.New("organization not found")
)

// defaultInvitationTTL is the lifetime of a pending SHARE LINK before the
// lazy sweep transitions it to expired (a per-person invitation lasts
// types.OrgInvitationTTL, 3 days, like its notice). Operator override is via
// the WEKNORA_INVITATION_TTL env var (Go duration: "168h", "7d-ish");
// keeping this out of TenantConfig avoids a yaml migration for a knob
// that almost nobody is going to tweak.
const defaultInvitationTTL = 7 * 24 * time.Hour

// invitationTTL resolves the effective TTL at call time so an operator
// can hot-reload the override without restarting. The env var is parsed
// once per call; cost is negligible and beats a goroutine watching the
// environment.
func invitationTTL() time.Duration {
	raw := os.Getenv("WEKNORA_INVITATION_TTL")
	if raw == "" {
		return defaultInvitationTTL
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	// Allow "604800" seconds for callers that don't like Go duration
	// syntax — same shape as the rest of our int env knobs.
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return defaultInvitationTTL
}

// tenantInvitationService implements interfaces.TenantInvitationService.
type tenantInvitationService struct {
	repo      interfaces.TenantInvitationRepository
	memberSvc interfaces.TenantMemberService
	audit     interfaces.AuditLogService // optional; nil ⇒ no audit, business ops still succeed
	// notices, tenants and users are optional (nil in unit tests): the
	// in-app notices of an invitation and its answer, and the names they
	// carry. tenants also keeps invitations of a deleted organization from
	// being sent or accepted.
	notices interfaces.UserNotificationRepository
	tenants interfaces.TenantRepository
	users   interfaces.UserRepository
	now     func() time.Time // injection seam for tests
}

// NewTenantInvitationService wires the dependencies. memberSvc is
// required (Accept must create the tenant_members row); audit, notices,
// tenants and users are optional and follow the nil-safe pattern
// tenantMemberService uses.
func NewTenantInvitationService(
	repo interfaces.TenantInvitationRepository,
	memberSvc interfaces.TenantMemberService,
	audit interfaces.AuditLogService,
	notices interfaces.UserNotificationRepository,
	tenants interfaces.TenantRepository,
	users interfaces.UserRepository,
) interfaces.TenantInvitationService {
	return &tenantInvitationService{
		repo:      repo,
		memberSvc: memberSvc,
		audit:     audit,
		notices:   notices,
		tenants:   tenants,
		users:     users,
		now:       time.Now,
	}
}

// joinableTenant loads the organization an invitation is for. ok=false when
// it was deleted or is a hidden tenant (configuration profile, public
// portal), which nobody joins; err only for a failed lookup. Without a
// tenant repository (unit tests) every tenant counts as joinable.
func (s *tenantInvitationService) joinableTenant(ctx context.Context, tenantID uint64) (*types.Tenant, bool, error) {
	if s.tenants == nil {
		return nil, true, nil
	}
	t, err := s.tenants.GetTenantByID(ctx, tenantID)
	if errors.Is(err, apprepo.ErrTenantNotFound) || errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && t == nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if t.IsHiddenTenant() {
		return t, false, nil
	}
	return t, true, nil
}

// invitationRoleLabel is the role as the notices name it.
func invitationRoleLabel(role types.TenantRole) string {
	if role.IsTenantAdmin() {
		return "Quản trị viên"
	}
	return "Thành viên"
}

// displayName is the name a notice shows for a person: username, else email.
func displayName(u *types.User) string {
	if u == nil {
		return ""
	}
	if n := strings.TrimSpace(u.Username); n != "" {
		return n
	}
	return strings.TrimSpace(u.Email)
}

func (s *tenantInvitationService) userName(ctx context.Context, userID *string) string {
	if s.users == nil || userID == nil || *userID == "" {
		return ""
	}
	u, err := s.users.GetUserByID(ctx, *userID)
	if err != nil {
		return ""
	}
	return displayName(u)
}

func (s *tenantInvitationService) createNotice(ctx context.Context, n *types.UserNotification) {
	if s.notices == nil || n.UserID == "" {
		return
	}
	if _, err := s.notices.Create(ctx, n); err != nil {
		logger.Warnf(ctx, "tenant_invitation: notice %s for %s not written: %v", n.Kind, n.UserID, err)
	}
}

// notifyInvitee tells the invited person that an organization waits for
// their answer. Joining only adds the organization's documents: the notice
// says so, since their own chats and package stay in "Cá nhân".
func (s *tenantInvitationService) notifyInvitee(ctx context.Context, inv *types.TenantInvitation, tenant *types.Tenant) {
	name := ""
	if tenant != nil {
		name = tenant.Name
	}
	title := "Lời mời tham gia tổ chức"
	if name != "" {
		title = fmt.Sprintf("Lời mời tham gia tổ chức %s", name)
	}
	body := fmt.Sprintf("Vai trò: %s.", invitationRoleLabel(inv.Role))
	if inviter := s.userName(ctx, inv.InvitedBy); inviter != "" {
		body = fmt.Sprintf("%s mời bạn tham gia với vai trò %s.", inviter, invitationRoleLabel(inv.Role))
	}
	body += " Tham gia chỉ thêm quyền tra cứu văn bản của tổ chức; trò chuyện, tài liệu và gói của bạn vẫn ở mục Cá nhân."
	payload, _ := json.Marshal(types.UserNotificationOrgInvitationPayload{
		InvitationID: inv.ID, TenantID: inv.TenantID, TenantName: name, Role: inv.Role,
	})
	expires := inv.ExpiresAt
	s.createNotice(ctx, &types.UserNotification{
		TenantID: inv.TenantID, UserID: inv.InviteeUserID, Kind: types.UserNotificationOrgInvitation,
		Title: title, Body: body, Link: types.OrgInvitationsPath, Payload: types.JSON(payload),
		DedupeKey: inviteeNoticeKey(inv.ID), ExpiresAt: &expires,
	})
}

func inviteeNoticeKey(invID uint64) string { return fmt.Sprintf("org_invitation:%d", invID) }

// closeInviteeNotice closes the invitee's notice once the invitation is
// settled (answered, revoked, or the person joined another way), so the
// bell no longer points at a dead invitation.
func (s *tenantInvitationService) closeInviteeNotice(ctx context.Context, inv *types.TenantInvitation) {
	if s.notices == nil || inv == nil || inv.InviteeUserID == "" {
		return
	}
	if err := s.notices.CloseByDedupeKey(ctx, inv.InviteeUserID, inviteeNoticeKey(inv.ID), s.now()); err != nil {
		logger.Warnf(ctx, "tenant_invitation: notice of invitation %d not closed: %v", inv.ID, err)
	}
}

// NotifyAdminAssigned tells a person a SuperAdmin made them the admin of an
// organization (no answer needed). An invitation of theirs to it that was
// still waiting is revoked (superseded: they did not accept it, and its
// role is not the one they hold), with its notice closed.
func (s *tenantInvitationService) NotifyAdminAssigned(
	ctx context.Context, tenantID uint64, userID string, assignedBy *string,
) {
	if inv, err := s.repo.GetPendingByPair(ctx, tenantID, userID); err == nil && inv != nil {
		if err := s.Revoke(ctx, inv.ID); err != nil {
			logger.Warnf(ctx, "tenant_invitation: invitation %d not superseded by the admin assignment: %v", inv.ID, err)
		}
	}
	name := ""
	if t, ok, _ := s.joinableTenant(ctx, tenantID); ok && t != nil {
		name = t.Name
	}
	title := "Bạn được chỉ định làm quản trị tổ chức"
	if name != "" {
		title = fmt.Sprintf("Bạn được chỉ định làm quản trị tổ chức %s", name)
	}
	body := "Quản trị hệ thống đã chỉ định bạn."
	if by := s.userName(ctx, assignedBy); by != "" {
		body = fmt.Sprintf("%s đã chỉ định bạn.", by)
	}
	body += " Chuyển sang tổ chức trong menu tài khoản để quản lý thành viên và văn bản; mục Cá nhân của bạn vẫn giữ nguyên."
	payload, _ := json.Marshal(types.UserNotificationOrgInvitationPayload{
		TenantID: tenantID, TenantName: name, Role: types.TenantRoleAdmin,
	})
	expires := s.now().Add(types.OrgNoticeTTL)
	s.createNotice(ctx, &types.UserNotification{
		TenantID: tenantID, UserID: userID, Kind: types.UserNotificationOrgAdminAssigned,
		Title: title, Body: body, Link: types.OrgMembersPath, Payload: types.JSON(payload),
		// one notice per assignment: the same pair may be assigned again
		// after a removal
		DedupeKey: fmt.Sprintf("org_admin_assigned:%d:%s:%d", tenantID, userID, s.now().UnixNano()), ExpiresAt: &expires,
	})
}

// notifyInviter tells whoever sent a per-person invitation how it was
// answered.
func (s *tenantInvitationService) notifyInviter(ctx context.Context, inv *types.TenantInvitation, accepted bool) {
	if inv.InvitedBy == nil || *inv.InvitedBy == "" || *inv.InvitedBy == inv.InviteeUserID {
		return
	}
	invitee := s.userName(ctx, &inv.InviteeUserID)
	if invitee == "" {
		invitee = "Người được mời"
	}
	tenantName := ""
	if t, ok, _ := s.joinableTenant(ctx, inv.TenantID); ok && t != nil {
		tenantName = t.Name
	}
	expires := s.now().Add(types.OrgNoticeTTL)
	verb := "đã từ chối lời mời"
	if accepted {
		verb = "đã đồng ý tham gia"
	}
	title := fmt.Sprintf("%s %s", invitee, verb)
	if tenantName != "" {
		title = fmt.Sprintf("%s %s %s", invitee, verb, tenantName)
	}
	payload, _ := json.Marshal(types.UserNotificationOrgInvitationPayload{
		InvitationID: inv.ID, TenantID: inv.TenantID, TenantName: tenantName, Role: inv.Role,
		InviteeName: invitee, Accepted: &accepted,
	})
	s.createNotice(ctx, &types.UserNotification{
		TenantID: inv.TenantID, UserID: *inv.InvitedBy, Kind: types.UserNotificationOrgInvitationAnswered,
		Title: title, Body: fmt.Sprintf("Vai trò: %s.", invitationRoleLabel(inv.Role)),
		Link:      types.OrgMembersPath,
		Payload:   types.JSON(payload),
		DedupeKey: fmt.Sprintf("org_invitation_answered:%d", inv.ID),
		ExpiresAt: &expires,
	})
}

// emitAudit is the best-effort audit hook; mirrors tenantMemberService.
func (s *tenantInvitationService) emitAudit(ctx context.Context, entry *types.AuditLog) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Log(ctx, entry)
}

// detailsFor packs the role + invitation id into the audit Details so a
// reader can reconstruct "Alice invited Bob as Admin (inv #42)" without
// joining back to the invitations table.
func detailsFor(invID uint64, role types.TenantRole) types.JSON {
	b, _ := json.Marshal(map[string]any{
		"invitation_id": invID,
		"role":          string(role),
	})
	return types.JSON(b)
}

// sweep transitions overdue pending rows to expired before any List/
// Accept/Decline/Count read. Failures are logged and swallowed — a
// transient sweep error must not block a user from reading their
// inbox; the next call will sweep again.
func (s *tenantInvitationService) sweep(ctx context.Context) {
	if _, err := s.repo.SweepExpired(ctx, s.now()); err != nil {
		logger.Warnf(ctx, "tenant_invitation lazy sweep failed: %v", err)
	}
}

// Create issues a new pending invitation. Returns the standard
// conflict sentinels for the duplicate-pending and already-member
// cases.
func (s *tenantInvitationService) Create(
	ctx context.Context,
	tenantID uint64,
	inviteeUserID string,
	role types.TenantRole,
	invitedBy *string,
	message string,
) (*types.TenantInvitation, error) {
	effectiveRole, err := rejectRoleForAssignment(role)
	if err != nil {
		return nil, err
	}
	if err := rejectAPIKeyAdminAssignment(ctx, effectiveRole); err != nil {
		return nil, err
	}
	role = effectiveRole
	tenant, ok, err := s.joinableTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvitationTenantGone
	}
	// Reject early if the invitee is already an active member; the
	// handler renders this as "they're already in" rather than the
	// generic conflict.
	existing, err := s.memberSvc.GetMembership(ctx, inviteeUserID, tenantID)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Status == types.TenantMemberStatusActive {
		return nil, ErrAlreadyMember
	}

	now := s.now()
	inv := &types.TenantInvitation{
		TenantID:      tenantID,
		InviteeUserID: inviteeUserID,
		InvitedBy:     invitedBy,
		Role:          role,
		Status:        types.TenantInvitationStatusPending,
		Message:       message,
		// a per-person invitation lasts as long as its notice: 3 days
		ExpiresAt: now.Add(types.OrgInvitationTTL),
	}
	if err := s.repo.Create(ctx, inv); err != nil {
		if errors.Is(err, apprepo.ErrPendingInvitationExists) {
			return nil, ErrPendingInvitationExists
		}
		return nil, err
	}

	s.emitAudit(ctx, &types.AuditLog{
		TenantID:     tenantID,
		ActorUserID:  auditActor(ctx),
		ActorRole:    auditActorRole(ctx),
		Action:       types.AuditActionInvitationSent,
		TargetType:   "tenant_invitation",
		TargetID:     strconv.FormatUint(inv.ID, 10),
		TargetUserID: inviteeUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      detailsFor(inv.ID, role),
	})
	s.notifyInvitee(ctx, inv, tenant)
	return inv, nil
}

// Accept transitions a pending invitation into accepted AND creates
// the active tenant_members row in the same flow. We do NOT wrap both
// writes in a single DB transaction because TenantMemberService.AddMember
// owns its own write + audit emit and reaching across services here
// would force the audit-log writes to commit/rollback in lockstep.
// Instead, we order operations so the user-visible failure mode is
// "you couldn't accept the invitation"; if the membership insert fails
// AFTER the invitation transition committed (rare; collision on the
// tenant_members unique index would be the only realistic case), the
// row already in tenant_members wins and a subsequent Accept call sees
// ErrInvitationNotPending which the handler renders as 409.
func (s *tenantInvitationService) Accept(
	ctx context.Context,
	invID uint64,
	callerUserID string,
) (*types.TenantMember, error) {
	s.sweep(ctx)

	inv, err := s.repo.GetByID(ctx, invID)
	if err != nil {
		return nil, err
	}
	if inv == nil {
		return nil, ErrInvitationNotFound
	}
	if inv.InviteeUserID != callerUserID {
		return nil, ErrInvitationForbidden
	}
	if inv.Status != types.TenantInvitationStatusPending {
		return nil, ErrInvitationNotPending
	}
	if inv.IsExpired(s.now()) {
		// The sweep above should have flipped it already, but a row
		// can age past expires_at between the sweep and this read.
		// Treat it as expired regardless.
		return nil, ErrInvitationExpired
	}
	// An invitation of an organization deleted since cannot be accepted.
	if _, ok, err := s.joinableTenant(ctx, inv.TenantID); err != nil {
		return nil, err
	} else if !ok {
		logger.Infof(ctx, "tenant_invitation: invitation %d refused: organization %d is gone", invID, inv.TenantID)
		return nil, ErrInvitationTenantGone
	}

	now := s.now()
	if err := s.repo.MarkStatusIfPending(ctx, invID, types.TenantInvitationStatusAccepted, now); err != nil {
		// Another goroutine (concurrent click) won the race. Honour
		// the state machine.
		return nil, ErrInvitationNotPending
	}

	// Create the actual tenant_members row. Cross-service hop: the
	// member service handles its own audit (rbac.member_added) and
	// also enforces the (user, tenant) uniqueness invariant via the
	// repo. If it fails here the invitation is already accepted —
	// see comment above for why we don't rollback the invitation.
	member, err := s.memberSvc.AddMember(ctx, inv.InviteeUserID, inv.TenantID, inv.Role, inv.InvitedBy)
	if err != nil {
		// Special-case "already a member": that's the idempotent
		// outcome we want. Return the existing membership instead of
		// bubbling the error up to the invitee.
		if errors.Is(err, ErrMembershipAlreadyExists) {
			existing, getErr := s.memberSvc.GetMembership(ctx, inv.InviteeUserID, inv.TenantID)
			if getErr == nil && existing != nil {
				s.emitInvitationAccepted(ctx, inv)
				s.closeInviteeNotice(ctx, inv)
				s.notifyInviter(ctx, inv, true)
				return existing, nil
			}
		}
		logger.Errorf(ctx,
			"invitation %d accepted but tenant_members insert failed: %v",
			invID, err)
		return nil, err
	}

	s.emitInvitationAccepted(ctx, inv)
	s.closeInviteeNotice(ctx, inv)
	s.notifyInviter(ctx, inv, true)
	return member, nil
}

// MarkPendingAcceptedIfExists reconciles a stale per-user pending row when
// another join path (a share link) already made the invitee a member. member_added
// audit from AddMember is the authoritative trail; we only flip status here.
func (s *tenantInvitationService) MarkPendingAcceptedIfExists(
	ctx context.Context,
	tenantID uint64,
	inviteeUserID string,
) error {
	s.sweep(ctx)
	inv, err := s.repo.GetPendingByPair(ctx, tenantID, inviteeUserID)
	if err != nil {
		return err
	}
	if inv == nil {
		return nil
	}
	if err := s.repo.MarkStatusIfPending(ctx, inv.ID, types.TenantInvitationStatusAccepted, s.now()); err != nil {
		return err
	}
	s.closeInviteeNotice(ctx, inv)
	return nil
}

// reconcilePendingInvitation closes a per-user invitation after another
// successful join path (for example a multi-use share link) has already
// established the membership. This keeps the invitation inbox consistent
// without turning a bookkeeping failure into a failed join after the member
// row has already been committed.
func (s *tenantInvitationService) reconcilePendingInvitation(
	ctx context.Context,
	tenantID uint64,
	inviteeUserID string,
) {
	if err := s.MarkPendingAcceptedIfExists(ctx, tenantID, inviteeUserID); err != nil {
		logger.Warnf(ctx,
			"failed to reconcile pending invitation for tenant %d user %s: %v",
			tenantID, inviteeUserID, err)
	}
}

// emitInvitationAccepted writes the rbac.invitation_accepted audit row.
// Actor is the invitee (acting on their own inbox); target is the same
// user since the action is self-directed.
func (s *tenantInvitationService) emitInvitationAccepted(ctx context.Context, inv *types.TenantInvitation) {
	s.emitAudit(ctx, &types.AuditLog{
		TenantID:     inv.TenantID,
		ActorUserID:  auditActor(ctx),
		ActorRole:    auditActorRole(ctx),
		Action:       types.AuditActionInvitationAccepted,
		TargetType:   "tenant_invitation",
		TargetID:     strconv.FormatUint(inv.ID, 10),
		TargetUserID: inv.InviteeUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      detailsFor(inv.ID, inv.Role),
	})
}

// Decline transitions the pending row into declined. Only the invitee
// themselves can call this.
func (s *tenantInvitationService) Decline(
	ctx context.Context,
	invID uint64,
	callerUserID string,
) error {
	s.sweep(ctx)

	inv, err := s.repo.GetByID(ctx, invID)
	if err != nil {
		return err
	}
	if inv == nil {
		return ErrInvitationNotFound
	}
	if inv.InviteeUserID != callerUserID {
		return ErrInvitationForbidden
	}
	if inv.Status != types.TenantInvitationStatusPending {
		return ErrInvitationNotPending
	}
	if inv.IsExpired(s.now()) {
		return ErrInvitationExpired
	}

	if err := s.repo.MarkStatusIfPending(ctx, invID, types.TenantInvitationStatusDeclined, s.now()); err != nil {
		return ErrInvitationNotPending
	}

	s.emitAudit(ctx, &types.AuditLog{
		TenantID:     inv.TenantID,
		ActorUserID:  auditActor(ctx),
		ActorRole:    auditActorRole(ctx),
		Action:       types.AuditActionInvitationDeclined,
		TargetType:   "tenant_invitation",
		TargetID:     strconv.FormatUint(inv.ID, 10),
		TargetUserID: inv.InviteeUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      detailsFor(inv.ID, inv.Role),
	})
	s.closeInviteeNotice(ctx, inv)
	s.notifyInviter(ctx, inv, false)
	return nil
}

// Revoke transitions the pending row into revoked. Route-layer Owner
// gate guarantees the caller is allowed to act on this tenant; this
// method does not re-check role.
func (s *tenantInvitationService) Revoke(ctx context.Context, invID uint64) error {
	s.sweep(ctx)

	inv, err := s.repo.GetByID(ctx, invID)
	if err != nil {
		return err
	}
	if inv == nil {
		return ErrInvitationNotFound
	}
	if inv.Status != types.TenantInvitationStatusPending {
		return ErrInvitationNotPending
	}

	if err := s.repo.MarkStatusIfPending(ctx, invID, types.TenantInvitationStatusRevoked, s.now()); err != nil {
		return ErrInvitationNotPending
	}

	s.emitAudit(ctx, &types.AuditLog{
		TenantID:     inv.TenantID,
		ActorUserID:  auditActor(ctx),
		ActorRole:    auditActorRole(ctx),
		Action:       types.AuditActionInvitationRevoked,
		TargetType:   "tenant_invitation",
		TargetID:     strconv.FormatUint(inv.ID, 10),
		TargetUserID: inv.InviteeUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      detailsFor(inv.ID, inv.Role),
	})
	s.closeInviteeNotice(ctx, inv)
	return nil
}

// GetByID returns the row or (nil, nil) without sweeping. The handler
// uses this for narrow per-row checks where running a full sweep just
// to read one row would be wasted work; List* paths still sweep.
func (s *tenantInvitationService) GetByID(
	ctx context.Context,
	invID uint64,
) (*types.TenantInvitation, error) {
	return s.repo.GetByID(ctx, invID)
}

// ListByTenant sweeps then returns. The tenant-side management UI
// expects expired rows to surface correctly; running the sweep here
// guarantees the page reflects reality even if no other code path has
// touched the table recently.
func (s *tenantInvitationService) ListByTenant(
	ctx context.Context,
	tenantID uint64,
	includeTerminal bool,
) ([]*types.TenantInvitation, error) {
	s.sweep(ctx)
	return s.repo.ListByTenant(ctx, tenantID, includeTerminal)
}

// ListTenantInvitationsPage sweeps then returns a page plus total rows
// matching the same filter as ListByTenant.
func (s *tenantInvitationService) ListTenantInvitationsPage(
	ctx context.Context,
	tenantID uint64,
	includeTerminal bool,
	page, pageSize int,
) ([]*types.TenantInvitation, int64, error) {
	const (
		defSize = 20
		maxSize = 100
	)
	s.sweep(ctx)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = defSize
	}
	if pageSize > maxSize {
		pageSize = maxSize
	}
	total, err := s.repo.CountByTenantList(ctx, tenantID, includeTerminal)
	if err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * pageSize
	rows, err := s.repo.ListByTenantPage(ctx, tenantID, includeTerminal, offset, pageSize)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListByInvitee sweeps then returns. Same reasoning as ListByTenant.
func (s *tenantInvitationService) ListByInvitee(
	ctx context.Context,
	inviteeUserID string,
	includeTerminal bool,
) ([]*types.TenantInvitation, error) {
	s.sweep(ctx)
	return s.repo.ListByInvitee(ctx, inviteeUserID, includeTerminal)
}

// CountPendingByInvitee sweeps then counts. The avatar-row badge polls
// this endpoint so a stale sweep would manifest as a phantom "1" on
// the bell icon for the full polling interval; sweeping inline is
// worth the extra UPDATE.
func (s *tenantInvitationService) CountPendingByInvitee(
	ctx context.Context,
	inviteeUserID string,
) (int64, error) {
	s.sweep(ctx)
	return s.repo.CountPendingByInvitee(ctx, inviteeUserID)
}

// invitationTokenBytes is the raw entropy length for share-link
// tokens before base64url encoding. 32 bytes -> 256 bits, well above
// the 128-bit floor for unguessable opaque tokens.
const invitationTokenBytes = 32

// generateShareLinkToken returns a freshly-randomised plaintext token
// (base64url, no padding) for a new share-link invitation.
func generateShareLinkToken() (string, error) {
	buf := make([]byte, invitationTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// CreateShareLink issues a multi-use share-link invitation. The token
// is generated server-side and persisted plaintext on the row so the
// management UI can re-display it on demand. Per-user invitation
// constraints (already-member, duplicate-pending) do NOT apply here:
// share-link rows have no specific invitee, multiple can coexist on
// the same tenant, and consumption is non-destructive (see
// AcceptByToken).
func (s *tenantInvitationService) CreateShareLink(
	ctx context.Context,
	tenantID uint64,
	role types.TenantRole,
	invitedBy *string,
	message string,
) (*types.TenantInvitation, string, error) {
	effectiveRole, err := rejectRoleForAssignment(role)
	if err != nil {
		return nil, "", err
	}
	if err := rejectAPIKeyAdminAssignment(ctx, effectiveRole); err != nil {
		return nil, "", err
	}
	role = effectiveRole
	if _, ok, err := s.joinableTenant(ctx, tenantID); err != nil {
		return nil, "", err
	} else if !ok {
		return nil, "", ErrInvitationTenantGone
	}
	token, err := generateShareLinkToken()
	if err != nil {
		return nil, "", err
	}
	now := s.now()
	inv := &types.TenantInvitation{
		TenantID:      tenantID,
		InviteeUserID: "", // share-link rows have no specific invitee
		Token:         token,
		InvitedBy:     invitedBy,
		Role:          role,
		Status:        types.TenantInvitationStatusPending,
		Message:       message,
		ExpiresAt:     now.Add(invitationTTL()),
	}
	if err := s.repo.Create(ctx, inv); err != nil {
		return nil, "", err
	}
	s.emitAudit(ctx, &types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: auditActor(ctx),
		ActorRole:   auditActorRole(ctx),
		Action:      types.AuditActionInvitationSent,
		TargetType:  "tenant_invitation",
		TargetID:    strconv.FormatUint(inv.ID, 10),
		// TargetUserID intentionally empty — share-link has no invitee yet.
		Outcome: types.AuditOutcomeSuccess,
		Details: detailsFor(inv.ID, role),
	})
	return inv, token, nil
}

// LookupByToken resolves a plaintext share-link token to its row.
// Sweeps overdue rows first so an expired link is reflected as
// expired rather than letting the registration page accept it for a
// few extra seconds. Multi-use semantics: a successful lookup does
// not consume or modify the row.
func (s *tenantInvitationService) LookupByToken(
	ctx context.Context,
	plainToken string,
) (*types.TenantInvitation, error) {
	plainToken = strings.TrimSpace(plainToken)
	if plainToken == "" {
		return nil, ErrInvitationTokenInvalid
	}
	s.sweep(ctx)
	inv, err := s.repo.GetActiveByToken(ctx, plainToken)
	if err != nil {
		return nil, err
	}
	// The caller only hears "invalid or revoked" (no probing which links
	// existed); the log says which case it was.
	if inv == nil {
		logger.Infof(ctx, "tenant_invitation: invite link refused: unknown, revoked or already expired token")
		return nil, ErrInvitationTokenInvalid
	}
	if inv.IsExpired(s.now()) {
		logger.Infof(ctx, "tenant_invitation: invite link %d refused: expired at %s", inv.ID, inv.ExpiresAt.Format(time.RFC3339))
		return nil, ErrInvitationTokenInvalid
	}
	// The link of a deleted organization is dead like a revoked one.
	if _, ok, err := s.joinableTenant(ctx, inv.TenantID); err != nil {
		return nil, err
	} else if !ok {
		logger.Infof(ctx, "tenant_invitation: invite link %d refused: organization %d is gone", inv.ID, inv.TenantID)
		return nil, ErrInvitationTokenInvalid
	}
	return inv, nil
}

// AcceptByToken adds newUserID to the share-link's tenant + role.
// Unlike Accept, the invitation row itself is NOT mutated — share-link
// rows stay pending across uses. Idempotent: an existing membership
// is returned untouched (callers shouldn't see role downgrade just
// because they clicked the same link twice from different devices).
func (s *tenantInvitationService) AcceptByToken(
	ctx context.Context,
	plainToken string,
	newUserID string,
) (*types.TenantMember, error) {
	if newUserID == "" {
		return nil, errors.New("newUserID is required")
	}
	inv, err := s.LookupByToken(ctx, plainToken)
	if err != nil {
		return nil, err
	}
	member, err := s.memberSvc.AddMember(ctx, newUserID, inv.TenantID, inv.Role, inv.InvitedBy)
	if err != nil {
		if errors.Is(err, ErrMembershipAlreadyExists) {
			existing, getErr := s.memberSvc.GetMembership(ctx, newUserID, inv.TenantID)
			if getErr == nil && existing != nil {
				s.reconcilePendingInvitation(ctx, inv.TenantID, newUserID)
				return existing, nil
			}
		}
		logger.Errorf(ctx,
			"share-link %d accept failed for user %s: %v",
			inv.ID, newUserID, err)
		return nil, err
	}
	// Bump usage counter so the management UI can show "N người đã tham gia".
	// Best-effort: a failure here doesn't undo the membership the user
	// just earned — log and move on. The counter is for display only;
	// audit log + tenant_members rows are the authoritative trail.
	if incErr := s.repo.IncrementAcceptedCount(ctx, inv.ID); incErr != nil {
		logger.Warnf(ctx,
			"share-link %d accepted_count bump failed (membership still created): %v",
			inv.ID, incErr)
	}
	// A user may have received a direct invitation and then joined through
	// a share link first. Close that direct invitation now so its notification
	// cannot be accepted a second time and produce a misleading audit event.
	s.reconcilePendingInvitation(ctx, inv.TenantID, newUserID)
	s.emitAudit(ctx, &types.AuditLog{
		TenantID:     inv.TenantID,
		ActorUserID:  auditActor(ctx),
		ActorRole:    auditActorRole(ctx),
		Action:       types.AuditActionInvitationAccepted,
		TargetType:   "tenant_invitation",
		TargetID:     strconv.FormatUint(inv.ID, 10),
		TargetUserID: newUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      detailsFor(inv.ID, inv.Role),
	})
	return member, nil
}
