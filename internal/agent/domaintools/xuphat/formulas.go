package xuphat

import (
	"fmt"
	"math"
)

// Agent tools that run these formulas.
const (
	ToolFineLevel   = "calculate_fine_level"
	ToolLatePayment = "calculate_late_fine_payment"
)

// Formula ids, as written in domain-packs/xu-phat-vphc/formulas.yaml.
const (
	FormulaAverage      = "muc_phat_trung_binh"
	FormulaCircumstance = "muc_phat_theo_tinh_tiet"
	FormulaLatePayment  = "tien_cham_nop_phat"
)

type formulaFunc = func(map[string]float64) (map[string]float64, error)

// FineFormulas maps the formula ids of calculate_fine_level to their pure
// implementations; inputs and outputs use the variable names of
// formulas.yaml.
func FineFormulas() map[string]formulaFunc {
	return map[string]formulaFunc{
		FormulaAverage: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "muc_toi_thieu", "muc_toi_da", "he_so_doi_tuong")
			if err != nil {
				return nil, err
			}
			f, err := CalculateFineLevel(FineInput{Min: v[0], Max: v[1], SubjectFactor: v[2], Subject: SubjectIndividual})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"khung_toi_thieu": f.FrameMin, "khung_toi_da": f.FrameMax, "muc_trung_binh": f.Average}, nil
		},
		FormulaCircumstance: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "muc_toi_thieu", "muc_toi_da", "he_so_doi_tuong", "so_tinh_tiet_giam_nhe", "so_tinh_tiet_tang_nang")
			if err != nil {
				return nil, err
			}
			mit, err := wholeNumber("so_tinh_tiet_giam_nhe", v[3])
			if err != nil {
				return nil, err
			}
			agg, err := wholeNumber("so_tinh_tiet_tang_nang", v[4])
			if err != nil {
				return nil, err
			}
			f, err := CalculateFineLevel(FineInput{Min: v[0], Max: v[1], SubjectFactor: v[2],
				Mitigating: mit, Aggravating: agg, Subject: SubjectIndividual})
			if err != nil {
				return nil, err
			}
			fixed := 0.0
			if f.Fixed {
				fixed = 1
			}
			return map[string]float64{"tinh_tiet_rong": float64(f.Net), "muc_duoi": f.Lower, "muc_tren": f.Upper,
				"co_dinh": fixed, "muc_trung_binh": f.Average}, nil
		},
	}
}

// LateFormulas maps the formula id of calculate_late_fine_payment to its
// pure implementation.
func LateFormulas() map[string]formulaFunc {
	return map[string]formulaFunc{
		FormulaLatePayment: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "so_tien_chua_nop", "ty_le_moi_ngay", "so_ngay_cham")
			if err != nil {
				return nil, err
			}
			days, err := wholeNumber("so_ngay_cham", v[2])
			if err != nil {
				return nil, err
			}
			l, err := CalculateLatePayment(LateInput{Unpaid: v[0], DailyRate: v[1], Days: days})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_cham_nop_moi_ngay": l.PerDay, "tien_cham_nop": l.Surcharge, "tong_phai_nop": l.Total}, nil
		},
	}
}

// WholeNumber reads a count given as a number: a non-negative integer
// within int range, never rounded ("1.5 tình tiết" is refused).
func WholeNumber(name string, v float64) (int, error) { return wholeNumber(name, v) }

func wholeNumber(name string, v float64) (int, error) {
	if !finite(v) || v < 0 || v != math.Trunc(v) || v > 1e6 {
		return 0, fmt.Errorf("%s phải là số nguyên không âm", name)
	}
	return int(v), nil
}

// need returns the named inputs in order; a missing one is an error, never
// a default.
func need(in map[string]float64, names ...string) ([]float64, error) {
	out := make([]float64, len(names))
	for i, name := range names {
		v, ok := in[name]
		if !ok {
			return nil, fmt.Errorf("thiếu biến %s", name)
		}
		out[i] = v
	}
	return out, nil
}
