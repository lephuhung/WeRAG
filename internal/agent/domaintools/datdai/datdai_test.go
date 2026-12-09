package datdai

import (
	"math"
	"strings"
	"testing"
)

func f(v float64) *float64 { return &v }

func near(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) >= 1 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestTransferCostsContractAboveState(t *testing.T) {
	c, err := CalculateTransferCosts(TransferInput{ContractPrice: 2_000_000_000, LandArea: 100, LandUnitPrice: 12_000_000,
		HouseValue: 300_000_000, FeeRatio: 0.5, PITRate: 2})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "state", c.StateValue, 1_500_000_000)
	near(t, "base", c.Base, 2_000_000_000)
	near(t, "fee", c.Fee, 10_000_000)
	near(t, "pit", c.PIT, 40_000_000)
	near(t, "total", c.Total, 50_000_000)
	if !c.ContractUse {
		t.Error("contract price must be used")
	}
	out := c.Render()
	for _, want := range []string{"10.000.000 đ", "40.000.000 đ", "50.000.000 đ", "0,5%", "Giả định:", "miễn thuế TNCN", "Đọc kết quả: giá trên hợp đồng không thấp hơn"} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
}

func TestTransferCostsContractBelowState(t *testing.T) {
	c, err := CalculateTransferCosts(TransferInput{ContractPrice: 1_000_000_000, LandArea: 100, LandUnitPrice: 12_000_000,
		HouseValue: 300_000_000, FeeRatio: 0.5, PITRate: 2})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "base", c.Base, 1_500_000_000)
	near(t, "fee", c.Fee, 7_500_000)
	near(t, "pit", c.PIT, 30_000_000)
	if c.ContractUse || !strings.Contains(c.Reading(), "giá nhà nước") {
		t.Errorf("reading %q", c.Reading())
	}
}

func TestTransferCostsSplitContract(t *testing.T) {
	// land on the contract 1 tỷ < 1,2 tỷ by bảng giá → 1,2 tỷ; house 800 triệu > 300 triệu → contract
	c, err := CalculateTransferCosts(TransferInput{ContractPrice: 1_800_000_000, LandArea: 100, LandUnitPrice: 12_000_000,
		HouseValue: 300_000_000, ContractLand: f(1_000_000_000), ContractHouse: f(800_000_000), FeeRatio: 0.5, PITRate: 2})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "base", c.Base, 2_000_000_000)
	if c.ContractUse || !c.Split {
		t.Error("split, partly state price")
	}
	if _, err := CalculateTransferCosts(TransferInput{ContractPrice: 1_800_000_000, LandArea: 100, LandUnitPrice: 12_000_000,
		ContractLand: f(1_000_000_000), ContractHouse: f(700_000_000), FeeRatio: 0.5, PITRate: 2}); err == nil {
		t.Error("parts must add up to the contract price")
	}
	if _, err := CalculateTransferCosts(TransferInput{ContractPrice: 1_800_000_000, LandArea: 100, LandUnitPrice: 12_000_000,
		ContractLand: f(1_000_000_000), FeeRatio: 0.5, PITRate: 2}); err == nil {
		t.Error("both parts or none")
	}
}

func TestTransferCostsRejectsBadInput(t *testing.T) {
	ok := TransferInput{ContractPrice: 1e9, LandArea: 100, LandUnitPrice: 1e7, FeeRatio: 0.5, PITRate: 2}
	for name, mut := range map[string]func(*TransferInput){
		"nan price":      func(in *TransferInput) { in.ContractPrice = math.NaN() },
		"inf area":       func(in *TransferInput) { in.LandArea = math.Inf(1) },
		"zero area":      func(in *TransferInput) { in.LandArea = 0 },
		"no unit price":  func(in *TransferInput) { in.LandUnitPrice = 0 },
		"negative house": func(in *TransferInput) { in.HouseValue = -1 },
		"fraction fee":   func(in *TransferInput) { in.FeeRatio = 0.005 },
		"fee 100":        func(in *TransferInput) { in.FeeRatio = 100 },
		"zero pit":       func(in *TransferInput) { in.PITRate = 0 },
		"huge price":     func(in *TransferInput) { in.ContractPrice = 1e16 },
	} {
		in := ok
		mut(&in)
		if _, err := CalculateTransferCosts(in); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := CalculateTransferCosts(ok); err != nil {
		t.Fatal(err)
	}
}

func TestConversionAgricultural(t *testing.T) {
	c, err := CalculateConversionFee(ConversionInput{Case: CaseAgricultural, Area: 200, PriceAfter: 5_000_000, PriceBefore: 100_000})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "fee", c.Fee, 980_000_000)
	if !strings.Contains(c.Render(), "980.000.000 đ") {
		t.Error(c.Render())
	}
	z, err := CalculateConversionFee(ConversionInput{Case: CaseAgricultural, Area: 200, PriceAfter: 100_000, PriceBefore: 150_000})
	if err != nil {
		t.Fatal(err)
	}
	if z.Fee != 0 || !z.Zero || !strings.Contains(z.Reading(), "bằng không") {
		t.Errorf("fee %v reading %q", z.Fee, z.Reading())
	}
	if _, err := CalculateConversionFee(ConversionInput{Case: CaseAgricultural, Area: 200, PriceAfter: 5e6, PriceBefore: 1e5, Quota: f(120)}); err == nil {
		t.Error("tiers are only for the garden case")
	}
}

func TestConversionGardenTiers(t *testing.T) {
	in := ConversionInput{Case: CaseGarden, Area: 300, PriceAfter: 5_000_000, PriceBefore: 100_000,
		Quota: f(120), RatioWithin: f(30), RatioUpToOnce: f(50), RatioBeyond: f(100)}
	c, err := CalculateConversionFee(in)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "within", c.FeeWithin, 176_400_000)
	near(t, "up to once", c.FeeUpTo, 294_000_000)
	near(t, "beyond", c.FeeBeyond, 294_000_000)
	near(t, "fee", c.Fee, 764_400_000)
	if c.AreaWithin != 120 || c.AreaUpTo != 120 || c.AreaBeyond != 60 {
		t.Errorf("areas %v %v %v", c.AreaWithin, c.AreaUpTo, c.AreaBeyond)
	}
	in.Area = 100
	c, err = CalculateConversionFee(in)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "small", c.Fee, 147_000_000)
	if c.AreaUpTo != 0 || c.AreaBeyond != 0 {
		t.Error("only the first tier")
	}
	in.RatioWithin = f(0.3)
	if _, err := CalculateConversionFee(in); err == nil {
		t.Error("fraction ratio must be refused")
	}
	in.RatioWithin = nil
	if _, err := CalculateConversionFee(in); err == nil {
		t.Error("tier ratios are required")
	}
	if _, err := CalculateConversionFee(ConversionInput{Case: "dat_thue", Area: 1, PriceAfter: 1, PriceBefore: 0}); err == nil ||
		!strings.Contains(err.Error(), "103/2024/NĐ-CP") {
		t.Errorf("unknown case: %v", err)
	}
}

func TestFormat(t *testing.T) {
	for got, want := range map[string]string{
		FormatVND(1200000000): "1.200.000.000 đ",
		FormatVND(-5):         "-5 đ",
		FormatNumber(125.5):   "125,5",
		FormatNumber(1000):    "1.000",
		FormatPercent(0.005):  "0,5%",
		FormatPercent(0.02):   "2%",
	} {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
