package laodong

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func f(v float64) *float64 { return &v }

func TestCalculateOvertime(t *testing.T) {
	// 10.400.000 đ for 208 normal hours → 50.000 đ an hour
	o, err := CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", PeriodPay: 10400000, PeriodHours: 208, OvertimeHours: 4, OvertimeRate: 150})
	require.NoError(t, err)
	assert.Equal(t, 50000.0, o.HourlyWage)
	assert.Equal(t, 300000.0, o.OvertimePay)
	assert.Equal(t, 300000.0, o.Total)
	assert.Contains(t, o.Render(), "Giả định:")
	assert.Contains(t, o.Render(), "300.000 đ")

	// night: 8 normal hours at night, 2 overtime hours at night after a day
	// without daytime overtime
	o, err = CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", HourlyWage: 50000, OvertimeRate: 150, NightHours: 8, NightRate: f(30),
		NightOvertimeHours: 2, NightOvertimeExtra: f(20), DaytimeRate: f(100)})
	require.NoError(t, err)
	assert.Equal(t, 0.0, o.OvertimePay)
	assert.InDelta(t, 120000, o.NightExtra, 1e-6)
	assert.InDelta(t, 200000, o.NightOvertime, 1e-6) // (75.000 + 15.000 + 10.000) × 2
	assert.InDelta(t, 320000, o.Total, 1e-6)
}

func TestCalculateOvertimeRefuses(t *testing.T) {
	for name, in := range map[string]OvertimeInput{
		"day type":            {DayType: "x", HourlyWage: 1, OvertimeHours: 1, OvertimeRate: 150},
		"no wage":             {DayType: "ngay_thuong", OvertimeHours: 1, OvertimeRate: 150},
		"both wages":          {DayType: "ngay_thuong", HourlyWage: 1, PeriodPay: 1, PeriodHours: 1, OvertimeHours: 1, OvertimeRate: 150},
		"fraction rate":       {DayType: "ngay_thuong", HourlyWage: 50000, OvertimeHours: 1, OvertimeRate: 1.5},
		"no hours":            {DayType: "ngay_thuong", HourlyWage: 50000, OvertimeRate: 150},
		"NaN hours":           {DayType: "ngay_thuong", HourlyWage: 50000, OvertimeHours: math.NaN(), OvertimeRate: 150},
		"inf wage":            {DayType: "ngay_thuong", HourlyWage: math.Inf(1), OvertimeHours: 1, OvertimeRate: 150},
		"night without rate":  {DayType: "ngay_thuong", HourlyWage: 50000, NightHours: 2},
		"night ot no extra":   {DayType: "ngay_thuong", HourlyWage: 50000, OvertimeRate: 150, NightRate: f(30), NightOvertimeHours: 2},
		"night fraction rate": {DayType: "ngay_thuong", HourlyWage: 50000, NightHours: 2, NightRate: f(0.3)},
	} {
		_, err := CalculateOvertime(in)
		assert.Error(t, err, name)
	}
}

func TestAllowanceYears(t *testing.T) {
	for months, want := range map[float64]float64{0: 0, 1: 0.5, 6: 0.5, 7: 1, 12: 1, 18: 1.5, 19: 2, 40: 3.5, 107: 9} {
		assert.Equal(t, want, AllowanceYears(months), "%v months", months)
	}
}

func TestCalculateSeverance(t *testing.T) {
	s, err := CalculateSeverance(SeveranceInput{Kind: AllowanceSeverance, TotalMonths: 100, InsuredMonths: 60, AverageWage: 12000000, MonthsPerYear: 0.5})
	require.NoError(t, err)
	assert.Equal(t, 40.0, s.Months)
	assert.Equal(t, 3.5, s.Years)
	assert.Equal(t, 21000000.0, s.Amount)
	assert.Contains(t, s.Render(), "21.000.000 đ")

	// job loss: the minimum applies when the years give less
	s, err = CalculateSeverance(SeveranceInput{Kind: AllowanceJobLoss, TotalMonths: 18, AverageWage: 12000000, MonthsPerYear: 1, MinimumMonths: f(2)})
	require.NoError(t, err)
	assert.Equal(t, 18000000.0, s.ByYears)
	assert.Equal(t, 24000000.0, s.Amount)
	assert.True(t, s.FloorApplied)

	// everything insured: nothing for severance
	s, err = CalculateSeverance(SeveranceInput{Kind: AllowanceSeverance, TotalMonths: 60, InsuredMonths: 60, AverageWage: 12000000, MonthsPerYear: 0.5})
	require.NoError(t, err)
	assert.Equal(t, 0.0, s.Amount)
	assert.Contains(t, s.Reading(), "bảo hiểm thất nghiệp")
}

func TestCalculateSeveranceRefuses(t *testing.T) {
	for name, in := range map[string]SeveranceInput{
		"kind":           {Kind: "x", TotalMonths: 12, AverageWage: 1, MonthsPerYear: 0.5},
		"fraction month": {Kind: AllowanceSeverance, TotalMonths: 12.5, AverageWage: 1, MonthsPerYear: 0.5},
		"insured > all":  {Kind: AllowanceSeverance, TotalMonths: 12, InsuredMonths: 13, AverageWage: 1, MonthsPerYear: 0.5},
		"no wage":        {Kind: AllowanceSeverance, TotalMonths: 12, MonthsPerYear: 0.5},
		"no per year":    {Kind: AllowanceSeverance, TotalMonths: 12, AverageWage: 1},
		"no minimum":     {Kind: AllowanceJobLoss, TotalMonths: 12, AverageWage: 1, MonthsPerYear: 1},
		"minimum on sev": {Kind: AllowanceSeverance, TotalMonths: 12, AverageWage: 1, MonthsPerYear: 0.5, MinimumMonths: f(2)},
		"NaN":            {Kind: AllowanceSeverance, TotalMonths: math.NaN(), AverageWage: 1, MonthsPerYear: 0.5},
	} {
		_, err := CalculateSeverance(in)
		assert.Error(t, err, name)
	}
}

func TestCalculateInsurance(t *testing.T) {
	s, err := CalculateInsurance(InsuranceInput{Wage: 60000000, SocialCap: 50600000, SocialEmployee: 8, SocialEmployer: 17,
		OccupationalRate: f(0.5), HealthEmployee: f(1.5), HealthEmployer: f(3),
		UnemploymentEmployee: f(1), UnemploymentEmployer: f(1), UnemploymentCap: f(106200000)})
	require.NoError(t, err)
	assert.Equal(t, 50600000.0, s.SocialBase)
	assert.InDelta(t, 4048000, s.SocialEmployee, 1e-6)
	assert.InDelta(t, 8602000, s.SocialEmployer, 1e-6)
	assert.InDelta(t, 253000, s.Occupational, 1e-6)
	assert.InDelta(t, 759000, s.HealthEmployee, 1e-6)
	assert.InDelta(t, 1518000, s.HealthEmployer, 1e-6)
	assert.InDelta(t, 600000, s.UnemploymentEmployee, 1e-6)
	assert.InDelta(t, 600000, s.UnemploymentEmployerPay, 1e-6)
	assert.InDelta(t, 4048000+759000+600000, s.TotalEmployee, 1e-6)
	assert.Contains(t, s.Render(), "(bằng mức trần)")

	// only social insurance: the others are named as not computed
	s, err = CalculateInsurance(InsuranceInput{Wage: 10000000, SocialCap: 50600000, SocialEmployee: 8, SocialEmployer: 17})
	require.NoError(t, err)
	assert.InDelta(t, 2500000, s.SocialEmployee+s.SocialEmployer, 1e-6)
	assert.Contains(t, s.Render(), "Chưa tính quỹ bảo hiểm tai nạn lao động, bệnh nghề nghiệp, BHYT, BHTN")
}

func TestCalculateInsuranceRefuses(t *testing.T) {
	for name, in := range map[string]InsuranceInput{
		"no wage":        {SocialCap: 1, SocialEmployee: 8, SocialEmployer: 17},
		"no cap":         {Wage: 1, SocialEmployee: 8, SocialEmployer: 17},
		"fraction rate":  {Wage: 1, SocialCap: 1, SocialEmployee: 0.08, SocialEmployer: 17},
		"health half":    {Wage: 1, SocialCap: 1, SocialEmployee: 8, SocialEmployer: 17, HealthEmployee: f(1.5)},
		"bhtn no cap":    {Wage: 1, SocialCap: 1, SocialEmployee: 8, SocialEmployer: 17, UnemploymentEmployee: f(1), UnemploymentEmployer: f(1)},
		"rate too large": {Wage: 1, SocialCap: 1, SocialEmployee: 80, SocialEmployer: 17},
		"NaN cap":        {Wage: 1, SocialCap: math.NaN(), SocialEmployee: 8, SocialEmployer: 17},
	} {
		_, err := CalculateInsurance(in)
		assert.Error(t, err, name)
	}
}

func TestFormulaFuncsRefuseMissingInputs(t *testing.T) {
	for _, set := range []map[string]func(map[string]float64) (map[string]float64, error){OvertimeFormulas(), SeveranceFormulas(), InsuranceFormulas()} {
		for id, fn := range set {
			_, err := fn(map[string]float64{})
			assert.Error(t, err, id)
		}
	}
}
