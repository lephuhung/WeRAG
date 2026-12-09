package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// referralService implements interfaces.ReferralService (types/referral.go
// for the rules).
type referralService struct {
	repo          interfaces.ReferralRepository
	users         interfaces.UserRepository
	settings      interfaces.SystemSettingService
	notifications interfaces.UserNotificationRepository
	now           func() time.Time
}

// NewReferralService creates the service.
func NewReferralService(
	repo interfaces.ReferralRepository,
	users interfaces.UserRepository,
	settings interfaces.SystemSettingService,
	notifications interfaces.UserNotificationRepository,
) interfaces.ReferralService {
	return &referralService{repo: repo, users: users, settings: settings, notifications: notifications, now: time.Now}
}

// NewReferralLedger exposes the service as the billing's ledger (DI).
func NewReferralLedger(s interfaces.ReferralService) interfaces.ReferralLedger { return s }

const (
	referralPageSizeDefault = 20
	referralPageSizeMax     = 100
	referralNoteMaxRunes    = 500
	// referralPageLink is the web app's referral page (notification link).
	referralPageLink = "/platform/system/workspace/referrals"
)

// referralConfig is the settings as one read.
type referralConfig struct {
	enabled         bool
	rewardPercent   int64
	rewardMaxVND    int64
	firstOrderOnly  bool
	windowDays      int64
	bindDays        int64
	spendMaxPercent int64
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *referralService) config(ctx context.Context) referralConfig {
	if s.settings == nil {
		return referralConfig{rewardPercent: types.DefaultReferralRewardPercent, firstOrderOnly: true,
			bindDays: types.DefaultReferralBindDays, spendMaxPercent: types.DefaultReferralSpendMaxPercent}
	}
	return referralConfig{
		enabled: s.settings.GetBool(ctx, types.ReferralEnabledSettingKey, "", false),
		rewardPercent: clampInt64(s.settings.GetInt(ctx, types.ReferralRewardPercentSettingKey, "",
			types.DefaultReferralRewardPercent), 0, 100),
		rewardMaxVND:   max(s.settings.GetInt(ctx, types.ReferralRewardMaxVNDSettingKey, "", 0), 0),
		firstOrderOnly: s.settings.GetBool(ctx, types.ReferralFirstOrderOnlySettingKey, "", true),
		windowDays:     max(s.settings.GetInt(ctx, types.ReferralWindowDaysSettingKey, "", 0), 0),
		bindDays:       max(s.settings.GetInt(ctx, types.ReferralBindDaysSettingKey, "", types.DefaultReferralBindDays), 0),
		spendMaxPercent: clampInt64(s.settings.GetInt(ctx, types.ReferralSpendMaxPercentSettingKey, "",
			types.DefaultReferralSpendMaxPercent), 0, 100),
	}
}

func referralPage(page, size int) (offset, limit int) {
	if size <= 0 {
		size = referralPageSizeDefault
	}
	if size > referralPageSizeMax {
		size = referralPageSizeMax
	}
	if page <= 0 {
		page = 1
	}
	return (page - 1) * size, size
}

func newReferralCode() (string, error) {
	b := make([]byte, types.ReferralCodeLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, len(b))
	for i, x := range b {
		out[i] = usageOrderCodeAlphabet[int(x)%len(usageOrderCodeAlphabet)]
	}
	return string(out), nil
}

// ensureCode returns userID's code, creating it when missing (each attempt
// a savepoint: a code collision or a concurrent creation is retried/read).
func (s *referralService) ensureCode(ctx context.Context, userID string) (string, error) {
	for attempt := 0; attempt < 5; attempt++ {
		c, err := s.repo.GetCodeByUser(ctx, userID)
		if err != nil {
			return "", err
		}
		if c != nil {
			return c.Code, nil
		}
		code, err := newReferralCode()
		if err != nil {
			return "", err
		}
		err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
			return s.repo.CreateCode(ctx, &types.ReferralCode{UserID: userID, Code: code, CreatedAt: s.now()})
		})
		if err == nil {
			return code, nil
		}
		if !isUniqueViolation(err) {
			return "", err
		}
	}
	return "", errors.New("referral code: too many collisions")
}

// userName is the username (else email) of id, "" when unknown.
func (s *referralService) userName(ctx context.Context, id string) string {
	if s.users == nil || id == "" {
		return ""
	}
	u, err := s.users.GetUserByID(ctx, id)
	if err != nil || u == nil {
		return ""
	}
	if u.Username != "" {
		return u.Username
	}
	return u.Email
}

func referralRefusal(status int, reason, msg string) error {
	var e *apperrors.AppError
	if status == 409 {
		e = apperrors.NewConflictError(msg)
	} else {
		e = apperrors.NewBadRequestError(msg)
	}
	return e.WithDetails(map[string]string{"reason": reason})
}

// bindBlocked says why userID may not enter a code now ("" = may), the
// code-independent checks of Bind.
func (s *referralService) bindBlocked(ctx context.Context, cfg referralConfig, userID string) (string, error) {
	ref, err := s.repo.GetReferral(ctx, userID)
	if err != nil {
		return "", err
	}
	if ref != nil {
		return types.ReferralReasonAlreadyBound, nil
	}
	if !cfg.enabled {
		return types.ReferralReasonDisabled, nil
	}
	paid, err := s.repo.HasPaidOrderCreatedBy(ctx, userID)
	if err != nil {
		return "", err
	}
	if paid {
		return types.ReferralReasonHasPaidOrder, nil
	}
	if cfg.bindDays > 0 && s.users != nil {
		u, err := s.users.GetUserByID(ctx, userID)
		if err != nil {
			return "", err
		}
		if u != nil && s.now().Sub(u.CreatedAt) > time.Duration(cfg.bindDays)*24*time.Hour {
			return types.ReferralReasonBindWindowPassed, nil
		}
	}
	return "", nil
}

// bind binds userID to code under the user lock (in the transaction of ctx).
func (s *referralService) bind(ctx context.Context, cfg referralConfig, userID, rawCode, source string) error {
	if !cfg.enabled {
		return referralRefusal(400, types.ReferralReasonDisabled, "referrals are turned off")
	}
	code := types.NormalizeReferralCode(rawCode)
	if code == "" || utf8.RuneCountInString(code) > 16 {
		return referralRefusal(400, types.ReferralReasonCodeNotFound, "referral code not found")
	}
	owner, err := s.repo.GetCodeByCode(ctx, code)
	if err != nil {
		return err
	}
	if owner == nil {
		return referralRefusal(400, types.ReferralReasonCodeNotFound, "referral code not found")
	}
	if owner.UserID == userID {
		return referralRefusal(400, types.ReferralReasonOwnCode, "you cannot use your own referral code")
	}
	if err := s.repo.LockUser(ctx, userID); err != nil {
		return err
	}
	reason, err := s.bindBlocked(ctx, cfg, userID)
	if err != nil {
		return err
	}
	switch reason {
	case "":
	case types.ReferralReasonAlreadyBound:
		return referralRefusal(409, reason, "this account already has a referrer")
	case types.ReferralReasonHasPaidOrder:
		return referralRefusal(409, reason, "a referral code can only be entered before the first paid order")
	case types.ReferralReasonBindWindowPassed:
		return referralRefusal(409, reason, "the time to enter a referral code has passed")
	default:
		return referralRefusal(400, reason, "referral code cannot be used")
	}
	ownerRef, err := s.repo.GetReferral(ctx, owner.UserID)
	if err != nil {
		return err
	}
	if ownerRef != nil && ownerRef.ReferrerUserID == userID {
		return referralRefusal(409, types.ReferralReasonCycle, "this account referred the code's owner")
	}
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		return s.repo.CreateReferral(ctx, &types.Referral{
			RefereeUserID: userID, ReferrerUserID: owner.UserID, Code: code, Source: source, CreatedAt: s.now(),
		})
	})
	if isUniqueViolation(err) {
		return referralRefusal(409, types.ReferralReasonAlreadyBound, "this account already has a referrer")
	}
	return err
}

func (s *referralService) CheckCode(ctx context.Context, code string) bool {
	code = types.NormalizeReferralCode(code)
	if code == "" || utf8.RuneCountInString(code) > 16 || !s.config(ctx).enabled {
		return false
	}
	c, err := s.repo.GetCodeByCode(ctx, code)
	return err == nil && c != nil
}

func (s *referralService) BindAtSignup(ctx context.Context, userID, code string) {
	if strings.TrimSpace(code) == "" || userID == "" {
		return
	}
	cfg := s.config(ctx)
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		return s.bind(ctx, cfg, userID, code, types.ReferralSourceSignup)
	})
	if err != nil {
		logger.Infof(ctx, "[Referral] sign-up of %s: referral code ignored: %v", userID, err)
		return
	}
	logger.Infof(ctx, "[Referral] sign-up of %s bound to a referral code", userID)
}

func (s *referralService) Bind(ctx context.Context, userID, code string) (*types.ReferralSummary, error) {
	cfg := s.config(ctx)
	if err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		return s.bind(ctx, cfg, userID, code, types.ReferralSourceManual)
	}); err != nil {
		return nil, err
	}
	return s.Summary(ctx, userID)
}

func (s *referralService) Summary(ctx context.Context, userID string) (*types.ReferralSummary, error) {
	cfg := s.config(ctx)
	code, err := s.ensureCode(ctx, userID)
	if err != nil {
		return nil, err
	}
	sums, err := s.repo.Sums(ctx, userID)
	if err != nil {
		return nil, err
	}
	total, paying, err := s.repo.CountReferees(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &types.ReferralSummary{
		Enabled: cfg.enabled, Code: code, RewardPercent: cfg.rewardPercent, RewardMaxVND: cfg.rewardMaxVND,
		FirstOrderOnly: cfg.firstOrderOnly, WindowDays: cfg.windowDays, SpendMaxPercent: cfg.spendMaxPercent,
		BalanceVND: sums.BalanceVND, EarnedVND: sums.EarnedVND, SpentVND: sums.SpentVND,
		RefereeCount: total, PayingRefereeCount: paying,
	}
	ref, err := s.repo.GetReferral(ctx, userID)
	if err != nil {
		return nil, err
	}
	if ref != nil {
		out.Referrer = &types.ReferralReferrer{
			Name: types.MaskReferralName(s.userName(ctx, ref.ReferrerUserID)), BoundAt: ref.CreatedAt,
		}
	}
	if out.BindBlockedReason, err = s.bindBlocked(ctx, cfg, userID); err != nil {
		return nil, err
	}
	out.CanBind = out.BindBlockedReason == ""
	return out, nil
}

func (s *referralService) Ledger(
	ctx context.Context, userID string, page, pageSize int, unmasked bool,
) (*types.ReferralLedgerPage, error) {
	offset, limit := referralPage(page, pageSize)
	rows, total, err := s.repo.ListEntries(ctx, userID, offset, limit)
	if err != nil {
		return nil, err
	}
	out := &types.ReferralLedgerPage{Items: make([]types.ReferralLedgerItem, 0, len(rows)), Total: total}
	names := map[string]string{}
	for _, e := range rows {
		it := types.ReferralLedgerItem{ID: e.ID, Kind: e.Kind, AmountVND: e.AmountVND, OrderCode: e.OrderCode,
			BaseVND: e.BaseVND, RatePercent: e.RatePercent, Note: e.Note, CreatedAt: e.CreatedAt}
		if e.RefereeUserID != nil && *e.RefereeUserID != "" {
			n, ok := names[*e.RefereeUserID]
			if !ok {
				n = s.userName(ctx, *e.RefereeUserID)
				names[*e.RefereeUserID] = n
			}
			if unmasked {
				it.RefereeName = n
			} else {
				it.RefereeName = types.MaskReferralName(n)
			}
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func (s *referralService) Referees(ctx context.Context, userID string, page, pageSize int) (*types.ReferralRefereePage, error) {
	offset, limit := referralPage(page, pageSize)
	rows, total, err := s.repo.ListReferees(ctx, userID, offset, limit)
	if err != nil {
		return nil, err
	}
	out := &types.ReferralRefereePage{Items: make([]types.ReferralRefereeItem, 0, len(rows)), Total: total}
	for _, r := range rows {
		out.Items = append(out.Items, types.ReferralRefereeItem{
			Name: types.MaskReferralName(s.userName(ctx, r.RefereeUserID)), JoinedAt: r.JoinedAt,
			HasPaid: r.HasPaid, EarnedVND: r.EarnedVND,
		})
	}
	return out, nil
}

func (s *referralService) AdminList(ctx context.Context, q string, page, pageSize int) (*types.ReferralAdminPage, error) {
	offset, limit := referralPage(page, pageSize)
	sum, err := s.repo.AdminSummary(ctx)
	if err != nil {
		return nil, err
	}
	items, total, err := s.repo.AdminList(ctx, q, offset, limit)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []types.ReferralAdminItem{}
	}
	return &types.ReferralAdminPage{Summary: sum, Items: items, Total: total}, nil
}

func (s *referralService) Adjust(ctx context.Context, userID string, amountVND int64, note, adminID string) (int64, error) {
	note = strings.TrimSpace(note)
	if amountVND == 0 {
		return 0, apperrors.NewBadRequestError("amount_vnd must not be 0").
			WithDetails(map[string]string{"reason": "amount_zero"})
	}
	if note == "" {
		return 0, apperrors.NewBadRequestError("note is required").
			WithDetails(map[string]string{"reason": "note_required"})
	}
	if utf8.RuneCountInString(note) > referralNoteMaxRunes {
		return 0, apperrors.NewBadRequestError(fmt.Sprintf("note must be at most %d characters", referralNoteMaxRunes))
	}
	if s.users != nil {
		if u, err := s.users.GetUserByID(ctx, userID); err != nil || u == nil {
			return 0, apperrors.NewNotFoundError("user not found")
		}
	}
	var balance int64
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		if err := s.repo.LockUser(ctx, userID); err != nil {
			return err
		}
		if err := s.repo.CreateEntry(ctx, &types.ReferralLedgerEntry{
			ID: uuid.NewString(), UserID: userID, Kind: types.ReferralLedgerAdjust, AmountVND: amountVND,
			Note: note, CreatedBy: adminID, CreatedAt: s.now(),
		}); err != nil {
			return err
		}
		sums, err := s.repo.Sums(ctx, userID)
		balance = sums.BalanceVND
		return err
	})
	if err != nil {
		return 0, err
	}
	logger.Infof(ctx, "[Referral] %s adjusted the reward balance of %s by %d VND", adminID, userID, amountVND)
	return balance, nil
}

// ---- billing hooks ----------------------------------------------------------

func (s *referralService) SpendableBalance(ctx context.Context, userID string) (int64, error) {
	if userID == "" {
		return 0, nil
	}
	sums, err := s.repo.Sums(ctx, userID)
	if err != nil {
		return 0, err
	}
	return max(sums.BalanceVND, 0), nil
}

func (s *referralService) SpendMaxPercent(ctx context.Context) int64 {
	return s.config(ctx).spendMaxPercent
}

func (s *referralService) HoldForOrder(ctx context.Context, o *types.UsageOrder) error {
	if o == nil || o.RewardVND <= 0 {
		return nil
	}
	if o.CreatedBy == "" {
		return errors.New("referral: an order using a reward balance has no creator")
	}
	if err := s.repo.LockUser(ctx, o.CreatedBy); err != nil {
		return err
	}
	held, err := s.repo.OrderHeld(ctx, o.CreatedBy, o.ID)
	if err != nil {
		return err
	}
	need := o.RewardVND + held // held is ≤ 0
	if need <= 0 {
		return nil
	}
	sums, err := s.repo.Sums(ctx, o.CreatedBy)
	if err != nil {
		return err
	}
	if sums.BalanceVND < need {
		return apperrors.NewConflictError(fmt.Sprintf(
			"the reward balance (%d VND) no longer covers the %d VND order %s uses", max(sums.BalanceVND, 0), need, o.OrderCode)).
			WithDetails(map[string]any{"reason": types.ReferralReasonRewardInsufficient,
				"balance_vnd": max(sums.BalanceVND, 0), "reward_vnd": o.RewardVND})
	}
	id := o.ID
	return s.repo.CreateEntry(ctx, &types.ReferralLedgerEntry{
		ID: uuid.NewString(), UserID: o.CreatedBy, Kind: types.ReferralLedgerSpend, AmountVND: -need,
		OrderID: &id, OrderCode: o.OrderCode, CreatedAt: s.now(),
	})
}

func (s *referralService) ReleaseForOrder(ctx context.Context, o *types.UsageOrder) error {
	if o == nil || o.RewardVND <= 0 || o.CreatedBy == "" {
		return nil
	}
	if err := s.repo.LockUser(ctx, o.CreatedBy); err != nil {
		return err
	}
	held, err := s.repo.OrderHeld(ctx, o.CreatedBy, o.ID)
	if err != nil || held >= 0 {
		return err
	}
	id := o.ID
	return s.repo.CreateEntry(ctx, &types.ReferralLedgerEntry{
		ID: uuid.NewString(), UserID: o.CreatedBy, Kind: types.ReferralLedgerRelease, AmountVND: -held,
		OrderID: &id, OrderCode: o.OrderCode, CreatedAt: s.now(),
	})
}

func (s *referralService) EarnForOrder(ctx context.Context, o *types.UsageOrder) *types.ReferralLedgerEntry {
	if o == nil || o.TotalVND <= 0 || o.CreatedBy == "" || types.IsSyntheticUserID(o.CreatedBy) {
		return nil
	}
	cfg := s.config(ctx)
	if !cfg.enabled || cfg.rewardPercent <= 0 {
		return nil
	}
	var out *types.ReferralLedgerEntry
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		ref, err := s.repo.GetReferral(ctx, o.CreatedBy)
		if err != nil || ref == nil {
			return err
		}
		if prev, err := s.repo.GetOrderEntry(ctx, o.ID, types.ReferralLedgerEarn); err != nil || prev != nil {
			return err
		}
		paidAt := s.now()
		if o.PaidAt != nil {
			paidAt = *o.PaidAt
		}
		if cfg.windowDays > 0 && paidAt.After(ref.CreatedAt.Add(time.Duration(cfg.windowDays)*24*time.Hour)) {
			return nil
		}
		if cfg.firstOrderOnly {
			earned, err := s.repo.HasEarnForReferee(ctx, o.CreatedBy)
			if err != nil || earned {
				return err
			}
		}
		reward := mulDivFloor(o.TotalVND, cfg.rewardPercent, 100)
		if cfg.rewardMaxVND > 0 && reward > cfg.rewardMaxVND {
			reward = cfg.rewardMaxVND
		}
		if reward <= 0 {
			return nil
		}
		id, referee := o.ID, o.CreatedBy
		e := &types.ReferralLedgerEntry{
			ID: uuid.NewString(), UserID: ref.ReferrerUserID, Kind: types.ReferralLedgerEarn, AmountVND: reward,
			OrderID: &id, OrderCode: o.OrderCode, RefereeUserID: &referee, BaseVND: o.TotalVND,
			RatePercent: int(cfg.rewardPercent), CreatedAt: s.now(),
		}
		if err := s.repo.CreateEntry(ctx, e); err != nil {
			return err
		}
		out = e
		return nil
	})
	if err != nil {
		if !isUniqueViolation(err) {
			logger.Warnf(ctx, "[Referral] order %s: earning the referral reward failed: %v", o.OrderCode, err)
		}
		return nil
	}
	if out != nil {
		logger.Infof(ctx, "[Referral] order %s paid: referrer %s earned %d VND", o.OrderCode, out.UserID, out.AmountVND)
	}
	return out
}

func (s *referralService) NotifyEarned(ctx context.Context, e *types.ReferralLedgerEntry) {
	if e == nil || s.notifications == nil || e.OrderID == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	name := ""
	if e.RefereeUserID != nil {
		name = types.MaskReferralName(s.userName(ctx, *e.RefereeUserID))
	}
	payload, _ := json.Marshal(types.UserNotificationReferralRewardPayload{
		AmountVND: e.AmountVND, OrderCode: e.OrderCode, RefereeName: name,
	})
	body := fmt.Sprintf("Bạn nhận %s thưởng giới thiệu", formatVND(e.AmountVND))
	if name != "" {
		body += " từ đơn hàng của " + name
	}
	body += ". Số dư thưởng dùng để thanh toán các đơn hàng của bạn."
	if _, err := s.notifications.Create(ctx, &types.UserNotification{
		UserID: e.UserID, Kind: types.UserNotificationReferralReward, Title: "Thưởng giới thiệu",
		Body: body, Link: referralPageLink, Payload: types.JSON(payload), DedupeKey: "referral_reward:" + *e.OrderID,
	}); err != nil {
		logger.Warnf(ctx, "[Referral] order %s: notifying the referrer failed: %v", e.OrderCode, err)
	}
}

func (s *referralService) ReverseForOrder(ctx context.Context, o *types.UsageOrder) error {
	if o == nil {
		return nil
	}
	earn, err := s.repo.GetOrderEntry(ctx, o.ID, types.ReferralLedgerEarn)
	if err != nil || earn == nil {
		return err
	}
	if rev, err := s.repo.GetOrderEntry(ctx, o.ID, types.ReferralLedgerReversal); err != nil || rev != nil {
		return err
	}
	if err := s.repo.LockUser(ctx, earn.UserID); err != nil {
		return err
	}
	id := o.ID
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		return s.repo.CreateEntry(ctx, &types.ReferralLedgerEntry{
			ID: uuid.NewString(), UserID: earn.UserID, Kind: types.ReferralLedgerReversal, AmountVND: -earn.AmountVND,
			OrderID: &id, OrderCode: earn.OrderCode, RefereeUserID: earn.RefereeUserID, BaseVND: earn.BaseVND,
			RatePercent: earn.RatePercent, Note: "hoàn tiền đơn " + o.OrderCode, CreatedAt: s.now(),
		})
	})
	if isUniqueViolation(err) {
		return nil
	}
	return err
}
