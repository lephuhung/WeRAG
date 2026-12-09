package repository

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newUsageCounterTestRepo(t *testing.T) (*usageCounterRepository, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.UsageCounter{}))
	require.NoError(t, db.Exec(`CREATE TABLE messages (id TEXT PRIMARY KEY, usage_metered_at DATETIME NULL)`).Error)
	return &usageCounterRepository{db: db}, db
}

func TestUsageCounterAddAccumulatesAndMergesDuplicates(t *testing.T) {
	repo, _ := newUsageCounterTestRepo(t)
	ctx := context.Background()

	inc := func(scope, id, metric, period string, d int64) types.UsageIncrement {
		return types.UsageIncrement{ScopeType: scope, ScopeID: id, Metric: metric, PeriodKey: period, Delta: d}
	}
	// Two increments of the same key in one batch must not trip the
	// "cannot affect row a second time" rule: they are merged first.
	require.NoError(t, repo.Add(ctx, []types.UsageIncrement{
		inc("tenant", "1", "tokens", "2026-10", 100),
		inc("tenant", "1", "tokens", "2026-10", 50),
		inc("user", "u1", "questions", "2026-10-13", 1),
		inc("user", "", "questions", "2026-10-13", 1), // dropped: empty scope id
	}))
	require.NoError(t, repo.Add(ctx, []types.UsageIncrement{
		inc("tenant", "1", "tokens", "2026-10", 25),
	}))

	rows, err := repo.Get(ctx, "tenant", "1", []string{"2026-10"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(175), rows[0].Value)

	rows, err = repo.Get(ctx, "user", "u1", []string{"2026-10-13", "2026-10"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(1), rows[0].Value)

	sums, err := repo.SumByPeriod(ctx, "tenant", "2026-10")
	require.NoError(t, err)
	require.Len(t, sums, 1)
	require.Equal(t, "tokens", sums[0].Metric)
	require.Equal(t, int64(175), sums[0].Value)
}

func TestUsageCounterAddMessageUsageOnce(t *testing.T) {
	repo, db := newUsageCounterTestRepo(t)
	ctx := context.Background()
	require.NoError(t, db.Exec(`INSERT INTO messages (id) VALUES ('m1')`).Error)
	incs := []types.UsageIncrement{{ScopeType: "tenant", ScopeID: "1", Metric: "tokens", PeriodKey: "2026-10", Delta: 50}}

	claimed, err := repo.AddMessageUsage(ctx, "m1", incs)
	require.NoError(t, err)
	require.True(t, claimed)

	claimed, err = repo.AddMessageUsage(ctx, "m1", incs)
	require.NoError(t, err)
	require.False(t, claimed, "second save of the same message must not count again")

	claimed, err = repo.AddMessageUsage(ctx, "missing", incs)
	require.NoError(t, err)
	require.False(t, claimed)

	rows, err := repo.Get(ctx, "tenant", "1", []string{"2026-10"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(50), rows[0].Value)
}

func TestUsageCounterFailedAddLeavesMessageUncounted(t *testing.T) {
	repo, db := newUsageCounterTestRepo(t)
	ctx := context.Background()
	require.NoError(t, db.Exec(`INSERT INTO messages (id) VALUES ('m1')`).Error)
	incs := []types.UsageIncrement{{ScopeType: "tenant", ScopeID: "1", Metric: "tokens", PeriodKey: "2026-10", Delta: 50}}

	// the counters cannot be written: the claim rolls back with them
	require.NoError(t, db.Migrator().RenameTable("usage_counters", "usage_counters_away"))
	_, err := repo.AddMessageUsage(ctx, "m1", incs)
	require.Error(t, err)
	require.NoError(t, db.Migrator().RenameTable("usage_counters_away", "usage_counters"))

	claimed, err := repo.AddMessageUsage(ctx, "m1", incs)
	require.NoError(t, err)
	require.True(t, claimed, "the retry counts the message the failed save could not")
	rows, err := repo.Get(ctx, "tenant", "1", []string{"2026-10"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(50), rows[0].Value)
}

// GetMany reads several scopes of one type in one query, with their ids.
func TestUsageCounterGetMany(t *testing.T) {
	repo, _ := newUsageCounterTestRepo(t)
	ctx := context.Background()
	inc := func(scope, id, period string, d int64) types.UsageIncrement {
		return types.UsageIncrement{ScopeType: scope, ScopeID: id, Metric: "questions", PeriodKey: period, Delta: d}
	}
	require.NoError(t, repo.Add(ctx, []types.UsageIncrement{
		inc("guest", "g1", "2026-10-13", 2), inc("guest", "g2", "2026-10-13", 5),
		inc("guest", "g3", "2026-10-13", 7), inc("user", "g1", "2026-10-13", 9),
		inc("guest", "g1", "2026-09-01", 1),
	}))
	rows, err := repo.GetMany(ctx, "guest", []string{"g1", "g2"}, []string{"2026-10-13"})
	require.NoError(t, err)
	got := map[string]int64{}
	for _, r := range rows {
		got[r.ScopeID] = r.Value
	}
	require.Equal(t, map[string]int64{"g1": 2, "g2": 5}, got)
	rows, err = repo.GetMany(ctx, "guest", nil, []string{"2026-10-13"})
	require.NoError(t, err)
	require.Empty(t, rows)
}

// An organization's member rows are read by their "<tenant id>:" prefix:
// tenant 1 never picks up tenant 10's or 11's rows, nor another month's.
func TestUsageCounterListMemberCountersStaysInTheOrganization(t *testing.T) {
	repo, _ := newUsageCounterTestRepo(t)
	ctx := context.Background()
	inc := func(id, period string, d int64) types.UsageIncrement {
		return types.UsageIncrement{ScopeType: types.UsageScopeMember, ScopeID: id,
			Metric: types.UsageMetricTokens, PeriodKey: period, Delta: d}
	}
	require.NoError(t, repo.Add(ctx, []types.UsageIncrement{
		inc(types.UsageMemberScopeID(1, "u-a"), "2026-11", 10),
		inc(types.UsageMemberScopeID(1, "u-b"), "2026-11", 20),
		inc(types.UsageMemberScopeID(1, "u-a"), "2026-10", 5),
		inc(types.UsageMemberScopeID(10, "u-a"), "2026-11", 300),
		inc(types.UsageMemberScopeID(11, "u-c"), "2026-11", 400),
		{ScopeType: types.UsageScopeUser, ScopeID: "1:u-x", Metric: types.UsageMetricTokens, PeriodKey: "2026-11", Delta: 9},
	}))
	rows, err := repo.ListMemberCounters(ctx, 1, "2026-11")
	require.NoError(t, err)
	got := map[string]int64{}
	for _, r := range rows {
		got[types.UsageMemberIDFromScope(1, r.ScopeID)] += r.Value
	}
	require.Equal(t, map[string]int64{"u-a": 10, "u-b": 20}, got)

	rows, err = repo.ListMemberCounters(ctx, 10, "2026-11")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(300), rows[0].Value)
}

func TestUsageMemberScopeIDBounds(t *testing.T) {
	require.Equal(t, "10003:u-1", types.UsageMemberScopeID(10003, "u-1"))
	require.Empty(t, types.UsageMemberScopeID(0, "u-1"))
	require.Empty(t, types.UsageMemberScopeID(10003, ""))
	long := make([]byte, 60)
	for i := range long {
		long[i] = 'a'
	}
	require.Empty(t, types.UsageMemberScopeID(10003, string(long)), "must fit usage_counters.scope_id")
	require.Equal(t, "u-1", types.UsageMemberIDFromScope(10003, "10003:u-1"))
	require.Empty(t, types.UsageMemberIDFromScope(1000, "10003:u-1"))
}

// SumDays sums the day rows of one scope in an inclusive range, per metric:
// month rows, other scopes, other metrics and days outside are left out.
func TestUsageCounterSumDays(t *testing.T) {
	repo, _ := newUsageCounterTestRepo(t)
	ctx := context.Background()
	inc := func(scope, id, metric, period string, d int64) types.UsageIncrement {
		return types.UsageIncrement{ScopeType: scope, ScopeID: id, Metric: metric, PeriodKey: period, Delta: d}
	}
	require.NoError(t, repo.Add(ctx, []types.UsageIncrement{
		inc("tenant", "1", "tokens", "2026-11-25", 1000), // before the range
		inc("tenant", "1", "tokens", "2026-11-26", 400),
		inc("tenant", "1", "tokens", "2026-12-03", 500),
		inc("tenant", "1", "tokens", "2026-12-04", 7000), // after the range
		inc("tenant", "1", "tokens", "2026-12", 90000),   // month row
		inc("tenant", "1", "questions", "2026-12-01", 3),
		inc("tenant", "1", "prompt_tokens", "2026-12-01", 80),
		inc("tenant", "2", "tokens", "2026-12-01", 60),
		inc("user", "1", "tokens", "2026-12-01", 50),
	}))

	sums, err := repo.SumDays(ctx, "tenant", "1", []string{"tokens", "questions"}, "2026-11-26", "2026-12-03")
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"tokens": 900, "questions": 3}, sums)

	sums, err = repo.SumDays(ctx, "tenant", "1", []string{"tokens"}, "2026-12-05", "2026-12-09")
	require.NoError(t, err)
	require.Empty(t, sums)
	sums, err = repo.SumDays(ctx, "tenant", "1", nil, "2026-11-01", "2026-12-31")
	require.NoError(t, err)
	require.Empty(t, sums)
}
