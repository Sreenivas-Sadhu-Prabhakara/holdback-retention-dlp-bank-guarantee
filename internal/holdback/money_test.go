package holdback

import "testing"

// Hazard: a mistyped amount read as a different amount (trap 25).
func TestParseAmountCommas(t *testing.T) {
	ok := map[string]int64{
		"1,00,000":     10000000,
		"100,000":      10000000,
		"10,00,000.50": 100000050,
		"1,000,000":    100000000,
		"12,345":       1234500,
		"₹ 2,500.5":    250050,
		"Rs. 99":       9900,
		"0.07":         7,
		"750":          75000,
	}
	for in, want := range ok {
		got, err := ParseAmount(in)
		if err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"1,5", "1,00,00", "80,50", "123,45,678", "1,0000", "1.234", "1.", "-5", "", "abc", "1,,000", ",100", "0,500", "1 000"} {
		if got, err := ParseAmount(bad); err == nil {
			t.Errorf("ParseAmount(%q) = %d, want a refusal", bad, got)
		}
	}
}

func TestParseAmountRefusalRepeatsInput(t *testing.T) {
	_, err := ParseAmount("80,50")
	if err == nil || !contains(err.Error(), `"80,50"`) {
		t.Fatalf("refusal should repeat what was typed, got %v", err)
	}
}

func TestFormatAmountGrouping(t *testing.T) {
	cases := []struct {
		minor int64
		c     Currency
		want  string
	}{
		{10000000, INR, "₹1,00,000.00"},
		{12345678905, INR, "₹12,34,56,789.05"},
		{10000000, PHP, "₱100,000.00"},
		{5, PHP, "₱0.05"},
		{-150, INR, "-₹1.50"},
	}
	for _, c := range cases {
		if got := FormatAmount(c.minor, c.c); got != c.want {
			t.Errorf("FormatAmount(%d,%s) = %s, want %s", c.minor, c.c, got, c.want)
		}
	}
}

func TestParsePercent(t *testing.T) {
	ok := map[string]int{"5": 500, "2.5": 250, "7.25%": 725, "100": 10000, "0": 0}
	for in, want := range ok {
		if got, err := ParsePercent(in); err != nil || got != want {
			t.Errorf("ParsePercent(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"5.125", "101", "-1", "five", "", "1000"} {
		if _, err := ParsePercent(bad); err == nil {
			t.Errorf("ParsePercent(%q) should be refused", bad)
		}
	}
}

// Rounding is half up, stated, and tested at the half.
func TestPercentOfRoundsHalfUp(t *testing.T) {
	if got := PercentOf(10, 500); got != 1 { // 0.5 paise -> 1
		t.Errorf("5%% of 10 paise = %d, want 1", got)
	}
	if got := PercentOf(9, 500); got != 0 { // 0.45 paise -> 0
		t.Errorf("5%% of 9 paise = %d, want 0", got)
	}
	if got := PercentOf(123456789, 500); got != 6172839 { // 6172839.45
		t.Errorf("got %d", got)
	}
}

// Hazard: tranches that do not add back to what was held.
func TestSplitAddsBackExactly(t *testing.T) {
	for _, total := range []int64{0, 1, 3, 99, 100001, 987654321} {
		for _, shares := range [][]int{{5000, 5000}, {3333, 3333, 3334}, {10000}, {2500, 2500, 5000}, {1, 9999}} {
			parts := Split(total, shares)
			var sum int64
			for _, p := range parts {
				if p < 0 {
					t.Fatalf("negative part %v", parts)
				}
				sum += p
			}
			if sum != total {
				t.Errorf("Split(%d,%v) = %v sums to %d", total, shares, parts, sum)
			}
		}
	}
	if got := Split(101, []int{5000, 5000}); got[0] != 50 || got[1] != 51 {
		t.Errorf("odd paisa should go to the last tranche, got %v", got)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
