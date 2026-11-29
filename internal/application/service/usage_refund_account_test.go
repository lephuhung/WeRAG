package service

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

// Money may be owed to the person while a refund of their package is open:
// the deletion is refused; once it is done, the deletion clears the bank
// details they gave (the amount and the reference stay).
func TestAccountDeletionWaitsForAnOpenRefundAndClearsPayout(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	require.NoError(t, f.db.AutoMigrate(&types.UsageRefund{}, &types.UsageRefundMessage{}))
	f.user(t, "u1", "an@example.com")
	now := time.Now()
	r := &types.UsageRefund{ID: "r1", RefundCode: "HT1", OrderID: "o1", ScopeType: "user", ScopeID: "u1",
		Status: types.UsageRefundAwaitingPayoutInfo, AmountVND: 30000, PayoutBankName: "BIDV",
		PayoutAccountNo: "5210192524", PayoutAccountName: "AN", PayoutSetBy: "u1", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, f.db.Create(r).Error)
	require.NoError(t, f.db.Create(&types.UsageRefundMessage{ID: "m1", RefundID: "r1", AuthorID: "u1",
		AuthorRole: "requester", BankName: "BIDV", AccountNo: "5210192524", AccountName: "AN", CreatedAt: now}).Error)

	require.ErrorIs(t, f.svc.CheckDeletable(ctx, "u1"), ErrAccountDeleteOpenRefund)
	_, err := f.svc.DeleteAccount(ctx, "u1")
	require.ErrorIs(t, err, ErrAccountDeleteOpenRefund)

	require.NoError(t, f.db.Model(r).Updates(map[string]any{"status": types.UsageRefundPaid, "transfer_ref": "FT1"}).Error)
	_, err = f.svc.DeleteAccount(ctx, "u1")
	require.NoError(t, err)
	var got types.UsageRefund
	require.NoError(t, f.db.Where("id = ?", "r1").First(&got).Error)
	require.Empty(t, got.PayoutAccountNo)
	require.Empty(t, got.PayoutBankName)
	require.Equal(t, "FT1", got.TransferRef)
	require.EqualValues(t, 30000, got.AmountVND)
	var msg types.UsageRefundMessage
	require.NoError(t, f.db.Where("id = ?", "m1").First(&msg).Error)
	require.Empty(t, msg.AccountNo)
}

// The export holds the person's refunds with their own messages only, and
// not who decided them.
func TestAccountExportIncludesOwnRefunds(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	require.NoError(t, f.db.AutoMigrate(&types.UsageRefund{}, &types.UsageRefundMessage{}))
	f.user(t, "u1", "an@example.com")
	now := time.Now()
	require.NoError(t, f.db.Create(&types.UsageRefund{ID: "r1", RefundCode: "HT-AN", OrderID: "o1", ScopeType: "user",
		ScopeID: "u1", Status: types.UsageRefundPaid, AmountVND: 30000, DecidedBy: "super-xyz", PaidBy: "super-xyz",
		CreatedAt: now, UpdatedAt: now}).Error)
	require.NoError(t, f.db.Create(&types.UsageRefund{ID: "r2", RefundCode: "HT-BINH", OrderID: "o2", ScopeType: "user",
		ScopeID: "u2", Status: types.UsageRefundRequested, CreatedAt: now, UpdatedAt: now}).Error)
	require.NoError(t, f.db.Create(&types.UsageRefundMessage{ID: "m1", RefundID: "r1", AuthorID: "u1", AuthorRole: "requester",
		Body: "tin-của-an", CreatedAt: now}).Error)
	require.NoError(t, f.db.Create(&types.UsageRefundMessage{ID: "m2", RefundID: "r1", AuthorID: "super-xyz", AuthorRole: "admin",
		Body: "tin-của-quản-trị", CreatedAt: now}).Error)

	var buf bytes.Buffer
	_, err := NewAccountExportService(f.db).WriteExport(ctx, "u1", &buf)
	require.NoError(t, err)
	files := readZip(t, buf.Bytes())
	got := files["billing_refunds.json"]
	require.Contains(t, got, "HT-AN")
	require.Contains(t, got, "tin-của-an")
	for _, other := range []string{"HT-BINH", "tin-của-quản-trị", "super-xyz"} {
		require.False(t, strings.Contains(got, other), "leaked %q", other)
	}
}

// The only member of a Tổ chức cannot delete the account (which deletes the
// Tổ chức) while a refund of it is open.
func TestAccountDeletionWaitsForAnOpenRefundOfARunAloneOrganization(t *testing.T) {
	ctx := context.Background()
	f := newAccountDeleteFixture(t)
	require.NoError(t, f.db.AutoMigrate(&types.UsageRefund{}, &types.UsageRefundMessage{}))
	f.user(t, "solo", "solo@example.com")
	f.tenant(t, 20, "Văn phòng Luật Một Mình")
	f.member(t, 20, "solo", types.TenantRoleAdmin)
	now := time.Now()
	r := &types.UsageRefund{ID: "r1", RefundCode: "HT1", OrderID: "o1", ScopeType: "tenant", ScopeID: "20",
		Status: types.UsageRefundRequested, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, f.db.Create(r).Error)
	err := f.svc.CheckDeletable(ctx, "solo")
	require.ErrorIs(t, err, ErrAccountDeleteOpenRefund)
	var org *AccountDeleteOpenRefundError
	require.ErrorAs(t, err, &org)
	require.Equal(t, "Văn phòng Luật Một Mình", org.TenantName)
	require.NoError(t, f.db.Model(r).Update("status", types.UsageRefundRejected).Error)
	require.NoError(t, f.svc.CheckDeletable(ctx, "solo"))
}
