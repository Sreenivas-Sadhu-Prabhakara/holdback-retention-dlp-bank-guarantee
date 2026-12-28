package holdback

import (
	"fmt"
	"strconv"
	"strings"
)

// Money in this tool is always an int64 count of the currency's minor unit:
// paise for rupees, centavos for pesos. A float never touches an amount.

// Currency is the currency a project is billed in. A project has exactly one,
// fixed when it is created, and totals are only ever added within a currency.
type Currency string

const (
	INR Currency = "INR"
	PHP Currency = "PHP"
)

// Currencies is the list the interface offers.
func Currencies() []Currency { return []Currency{INR, PHP} }

// Valid reports whether the code is one this tool handles.
func (c Currency) Valid() bool { return c == INR || c == PHP }

// Symbol is the sign printed before an amount.
func (c Currency) Symbol() string {
	switch c {
	case INR:
		return "₹"
	case PHP:
		return "₱"
	}
	return string(c) + " "
}

// MaxAmount bounds every typed amount (10^11 rupees or pesos). It keeps every
// multiplication in this package far inside int64.
const MaxAmount int64 = 10_000_000_000_000

// ParseAmount reads an amount typed by a person into minor units. It accepts
// digits with at most two decimals after a point, and commas only as a
// well-formed thousands separator: Indian grouping (1,00,000) or
// international grouping (100,000). Anything else is refused with a message
// that repeats what was typed, because silently dropping the comma from "1,5"
// or "80,50" turns 1.5 into 15 and 80.50 into 8,050.
func ParseAmount(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"₹", "₱", "Rs.", "Rs", "PHP", "INR"} {
		s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
	}
	if s == "" {
		return 0, fmt.Errorf("no amount was typed")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("%q is negative: amounts here are never below zero", raw)
	}
	whole, frac, hasPoint := strings.Cut(s, ".")
	if hasPoint && (frac == "" || len(frac) > 2 || !allDigits(frac)) {
		return 0, fmt.Errorf("%q: type at most two digits after the decimal point", raw)
	}
	if strings.Contains(whole, ",") {
		if !wellGrouped(whole) {
			return 0, fmt.Errorf("%q: that comma is not a thousands separator (write 1,00,000 or 100,000, and use a point for decimals, as in 1.5)", raw)
		}
		whole = strings.ReplaceAll(whole, ",", "")
	}
	if whole == "" || !allDigits(whole) {
		return 0, fmt.Errorf("%q is not an amount", raw)
	}
	if len(whole) > 12 {
		return 0, fmt.Errorf("%q is larger than this tool accepts", raw)
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not an amount", raw)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	cents, _ := strconv.ParseInt(frac, 10, 64)
	total := units*100 + cents
	if total > MaxAmount {
		return 0, fmt.Errorf("%q is larger than this tool accepts", raw)
	}
	return total, nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// wellGrouped accepts 1,234,567 (groups of three) and 12,34,567 (a last group
// of three, groups of two before it), and nothing else.
func wellGrouped(whole string) bool {
	groups := strings.Split(whole, ",")
	for _, g := range groups {
		if !allDigits(g) {
			return false
		}
	}
	first, last := groups[0], groups[len(groups)-1]
	if len(last) != 3 || len(first) > 3 || first[0] == '0' {
		return false
	}
	international, indian := len(first) <= 3, len(first) <= 2
	for _, g := range groups[1 : len(groups)-1] {
		international = international && len(g) == 3
		indian = indian && len(g) == 2
	}
	if len(groups) == 2 {
		return true // 1,234 or 12,345 reads the same in both systems
	}
	return international || indian
}

// FormatAmount prints minor units with the currency's own grouping: Indian
// lakh/crore grouping for rupees, groups of three for pesos.
func FormatAmount(minor int64, c Currency) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	whole := strconv.FormatInt(minor/100, 10)
	return fmt.Sprintf("%s%s%s.%02d", sign, c.Symbol(), group(whole, c == INR), minor%100)
}

func group(digits string, indian bool) string {
	if len(digits) <= 3 {
		return digits
	}
	head, tail := digits[:len(digits)-3], digits[len(digits)-3:]
	step := 3
	if indian {
		step = 2
	}
	var parts []string
	for len(head) > step {
		parts = append([]string{head[len(head)-step:]}, parts...)
		head = head[:len(head)-step]
	}
	parts = append([]string{head}, parts...)
	return strings.Join(parts, ",") + "," + tail
}

// ParsePercent reads a percentage such as "5", "2.5" or "7.25%" into basis
// points (hundredths of a per cent), refusing more than two decimals and
// anything outside 0 to 100.
func ParsePercent(raw string) (int, error) {
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "%"))
	if s == "" {
		return 0, fmt.Errorf("no percentage was typed")
	}
	whole, frac, hasPoint := strings.Cut(s, ".")
	if !allDigits(whole) || (hasPoint && (len(frac) == 0 || len(frac) > 2 || !allDigits(frac))) {
		return 0, fmt.Errorf("%q is not a percentage (type it like 5 or 2.5)", raw)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if len(whole) > 3 {
		return 0, fmt.Errorf("%q is more than 100 per cent", raw)
	}
	w, _ := strconv.Atoi(whole)
	f, _ := strconv.Atoi(frac)
	bp := w*100 + f
	if bp > 10000 {
		return 0, fmt.Errorf("%q is more than 100 per cent", raw)
	}
	return bp, nil
}

// FormatPercent prints basis points as a percentage without trailing zeros.
func FormatPercent(bp int) string {
	s := fmt.Sprintf("%d.%02d", bp/100, bp%100)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s + "%"
}

// PercentOf is amount × bp / 10000, rounded half up to the minor unit. Both
// inputs are non-negative everywhere this is called.
func PercentOf(amount int64, bp int) int64 {
	return (amount*int64(bp) + 5000) / 10000
}

// Split divides total by shares (basis points summing to 10000). Each share
// is rounded down and the paise left over go to the last share, so the parts
// always add back to exactly the total.
func Split(total int64, shares []int) []int64 {
	out := make([]int64, len(shares))
	var given int64
	for i, bp := range shares {
		out[i] = total * int64(bp) / 10000
		given += out[i]
	}
	if len(out) > 0 {
		out[len(out)-1] += total - given
	}
	return out
}
