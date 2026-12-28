package holdback

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var (
	today = MustParseDate("2026-12-29")
	clock = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
)

func halfHalf() Terms {
	return Terms{RateBP: 500, DLPMonths: 12, PayDays: 30, Tranches: []Tranche{
		{ShareBP: 5000, Trigger: TriggerCompletion}, {ShareBP: 5000, Trigger: TriggerDLPEnd}}}
}

func newProject(t *testing.T, r *Register, name string, c Currency, terms Terms) Project {
	t.Helper()
	p, err := r.AddProject(Project{Name: name, Client: "Client " + name, Currency: c}, terms, today, clock)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func add(t *testing.T, r *Register, in Input) Entry {
	t.Helper()
	e, err := r.Append(in, today, clock)
	if err != nil {
		t.Fatalf("append %+v: %v", in, err)
	}
	return e
}

func bill(p, ref, on string, gross, ret int64) Input {
	return Input{Kind: KindBill, Project: p, Ref: ref, On: MustParseDate(on), Gross: gross, Amount: ret}
}

func pos(t *testing.T, r *Register, p string, asOf string) Position {
	t.Helper()
	x, err := r.Position(p, MustParseDate(asOf))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// The worked example on the docs page, checked by hand there.
func TestWorkedExample(t *testing.T) {
	r := New()
	p := newProject(t, r, "School block", INR, halfHalf())
	add(t, r, bill(p.ID, "RA-1", "2025-06-30", 4000000_00, 200000_00))
	add(t, r, bill(p.ID, "RA-2", "2025-09-30", 3500000_00, 175000_00))
	add(t, r, bill(p.ID, "RA-3", "2025-12-31", 2512345_67, 125617_28))
	add(t, r, Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2026-01-31")})
	add(t, r, Input{Kind: KindRelease, Project: p.ID, On: MustParseDate("2026-04-15"), Amount: 200000_00, Ref: "UTR 1"})

	x := pos(t, r, p.ID, "2026-12-29")
	if x.Deducted != 500617_28 || x.Released != 200000_00 || x.Held != 300617_28 {
		t.Fatalf("deducted %d released %d held %d", x.Deducted, x.Released, x.Held)
	}
	if x.DLPEnd != MustParseDate("2027-01-31") {
		t.Fatalf("DLP end %s", x.DLPEnd)
	}
	// RA-3: 5% of 25,12,345.67 = 1,25,617.2835 -> 1,25,617.28: no flag.
	if len(x.Bills[2].Flags) != 0 {
		t.Errorf("RA-3 flags %v", x.Bills[2].Flags)
	}
	t1, t2 := x.Tranches[0], x.Tranches[1]
	if t1.Amount != 250308_64 || t2.Amount != 250308_64 {
		t.Fatalf("tranches %d %d", t1.Amount, t2.Amount)
	}
	if t1.Covered != 200000_00 || t1.Outstanding != 50308_64 || t1.Status != StatusOverdue || t1.PayBy != MustParseDate("2026-03-02") {
		t.Errorf("tranche 1 %+v", t1)
	}
	if t2.Status != StatusNotDue || t2.Days != 33 || t2.PayBy != MustParseDate("2027-03-02") {
		t.Errorf("tranche 2 %+v", t2)
	}
	if x.ClaimableNow != 50308_64 || x.Overdue != 50308_64 || x.NotYetDue != 250308_64 || x.Undated != 0 {
		t.Errorf("claimable %d overdue %d notyet %d undated %d", x.ClaimableNow, x.Overdue, x.NotYetDue, x.Undated)
	}
}

// Hazard 1: a corrected or withdrawn bill still counted.
func TestCorrectionAndWithdrawalNotDoubleCounted(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	b1 := add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	b2 := add(t, r, bill(p.ID, "RA-2", "2026-02-10", 100000, 5000))
	add(t, r, Input{Kind: KindBill, Project: p.ID, Supersedes: b1.Seq, Ref: "RA-1", On: MustParseDate("2026-01-10"), Gross: 200000, Amount: 10000})
	add(t, r, Input{Kind: KindWithdraw, Project: p.ID, Target: b2.Seq, Note: "entered on the wrong project"})
	x := pos(t, r, p.ID, "2026-12-29")
	if x.Deducted != 10000 || len(x.Bills) != 1 {
		t.Fatalf("deducted %d over %d bills", x.Deducted, len(x.Bills))
	}
	// Both stay visible in the history.
	lines := r.Ledger(p.ID)
	var superseded, withdrawn bool
	for _, l := range lines {
		superseded = superseded || (l.Seq == b1.Seq && l.SupersededBy > 0 && !l.Counted)
		withdrawn = withdrawn || (l.Seq == b2.Seq && l.WithdrawnBy > 0 && !l.Counted)
	}
	if !superseded || !withdrawn {
		t.Fatalf("history lost: %+v", lines)
	}
	// A superseded entry cannot be corrected again; only the latest version.
	if _, err := r.Append(Input{Kind: KindBill, Project: p.ID, Supersedes: b1.Seq, Ref: "RA-1", On: MustParseDate("2026-01-10"), Gross: 1, Amount: 0}, today, clock); err == nil {
		t.Fatal("correcting a superseded entry should be refused")
	}
}

// Hazard 1 (trap 16): a correction recorded late gives the same totals as one in order.
func TestReplayOrderDoesNotMatter(t *testing.T) {
	inOrder := New()
	p := newProject(t, inOrder, "A", INR, halfHalf())
	add(t, inOrder, bill(p.ID, "RA-1", "2026-01-10", 100000, 6000))
	add(t, inOrder, bill(p.ID, "RA-2", "2026-02-10", 100000, 5000))
	add(t, inOrder, Input{Kind: KindRelease, Project: p.ID, On: MustParseDate("2026-03-01"), Amount: 4000})

	late := New()
	q := newProject(t, late, "A", INR, halfHalf())
	b := add(t, late, bill(q.ID, "RA-1", "2026-01-10", 100000, 9999))
	add(t, late, Input{Kind: KindRelease, Project: q.ID, On: MustParseDate("2026-03-01"), Amount: 4000})
	add(t, late, bill(q.ID, "RA-2", "2026-02-10", 100000, 5000))
	add(t, late, Input{Kind: KindBill, Project: q.ID, Supersedes: b.Seq, Ref: "RA-1", On: MustParseDate("2026-01-10"), Gross: 100000, Amount: 6000})

	a, c := pos(t, inOrder, p.ID, "2026-12-29"), pos(t, late, q.ID, "2026-12-29")
	if a.Deducted != c.Deducted || a.Held != c.Held || a.Bills[0].Cumulative != c.Bills[0].Cumulative {
		t.Fatalf("in order %d/%d, late %d/%d", a.Deducted, a.Held, c.Deducted, c.Held)
	}
	if c.Bills[0].Ref != "RA-1" || c.Bills[1].Ref != "RA-2" {
		t.Fatal("bills should be listed in bill-date order, not recording order")
	}
}

// Hazard 1: more released than ever held.
func TestReleaseCannotExceedHeld(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	b := add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	if _, err := r.Append(Input{Kind: KindRelease, Project: p.ID, On: today, Amount: 5001}, today, clock); err == nil {
		t.Fatal("a release above what is held should be refused")
	}
	add(t, r, Input{Kind: KindRelease, Project: p.ID, On: today, Amount: 5000})
	// Withdrawing the bill now would leave a release with nothing behind it.
	_, err := r.Append(Input{Kind: KindWithdraw, Project: p.ID, Target: b.Seq, Note: "x"}, today, clock)
	if err == nil || !strings.Contains(err.Error(), "more than the retention deducted") {
		t.Fatalf("withdrawing the only bill should be refused, got %v", err)
	}
}

// Hazard 2: a due date shown when it cannot be known, or the wrong one.
func TestUndatedIsNeverNotDue(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	x := pos(t, r, p.ID, "2026-12-29")
	if x.Undated != 5000 || x.NotYetDue != 0 || x.ClaimableNow != 0 {
		t.Fatalf("undated %d notyet %d", x.Undated, x.NotYetDue)
	}
	for _, tr := range x.Tranches {
		if tr.Status != StatusUndated || !tr.PayBy.Zero() {
			t.Errorf("tranche %+v should be undated", tr)
		}
	}
	if !x.DLPEnd.Zero() || len(x.Warnings) == 0 {
		t.Error("missing completion date must be reported, not left blank")
	}
	ch := r.Chase(today)
	if len(ch.Items) == 0 || !strings.HasPrefix(ch.Items[0].What, "Cannot be dated") {
		t.Fatalf("chase list should name the undated retention: %+v", ch.Items)
	}
}

func TestDLPEndMonthArithmeticAndStatedDate(t *testing.T) {
	r := New()
	terms := halfHalf()
	terms.DLPMonths = 1
	p := newProject(t, r, "A", INR, terms)
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	c := add(t, r, Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2026-01-31")})
	if x := pos(t, r, p.ID, "2026-12-29"); x.DLPEnd != MustParseDate("2026-02-28") {
		t.Fatalf("31 Jan + 1 month = %s, want 28 Feb", x.DLPEnd)
	}
	// A second completion entry must replace the first, never sit beside it.
	if _, err := r.Append(Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2026-02-01")}, today, clock); err == nil {
		t.Fatal("two completion dates should be refused")
	}
	add(t, r, Input{Kind: KindCompletion, Project: p.ID, Supersedes: c.Seq, On: MustParseDate("2026-01-30")})
	add(t, r, Input{Kind: KindDLPEnd, Project: p.ID, On: MustParseDate("2027-06-30"), Note: "Engineer's letter 12 Dec: DLP extended for pump replacement"})
	x := pos(t, r, p.ID, "2026-12-29")
	if x.DLPEnd != MustParseDate("2027-06-30") || !strings.Contains(x.DLPBasis, "stated by the client") {
		t.Fatalf("stated DLP end should win: %s (%s)", x.DLPEnd, x.DLPBasis)
	}
	if x.Tranches[0].Status != StatusOverdue || x.Tranches[1].Status != StatusNotDue {
		t.Fatalf("statuses %s %s", x.Tranches[0].Status, x.Tranches[1].Status)
	}
}

func TestDueBoundaries(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	add(t, r, Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2026-03-01")})
	for asOf, want := range map[string]string{
		"2026-02-28": StatusNotDue, "2026-03-01": StatusDue, "2026-03-31": StatusDue, "2026-04-01": StatusOverdue,
	} {
		if got := pos(t, r, p.ID, asOf).Tranches[0].Status; got != want {
			t.Errorf("as of %s: %s, want %s", asOf, got, want)
		}
	}
}

func TestFutureEventsRefused(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	if _, err := r.Append(bill(p.ID, "RA-1", "2026-12-30", 100, 5), today, clock); err == nil {
		t.Error("a bill dated tomorrow should be refused")
	}
	if _, err := r.Append(Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2027-01-01")}, today, clock); err == nil {
		t.Error("a completion date in the future should be refused")
	}
}

// Hazard 4: over-deduction that nobody notices.
func TestRateAndCapChecks(t *testing.T) {
	r := New()
	terms := halfHalf()
	terms.CapBP, terms.ContractValue = 500, 1000000_00 // cap 5% of 10 lakh = 50,000
	p := newProject(t, r, "A", INR, terms)
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 600000_00, 30000_00)) // exact
	add(t, r, bill(p.ID, "RA-2", "2026-02-10", 300000_00, 30000_00)) // 10%: 15,000 too much
	add(t, r, bill(p.ID, "RA-3", "2026-03-10", 100000_00, 5000_50))  // 50 paise rounding
	x := pos(t, r, p.ID, "2026-12-29")
	if len(x.Bills[0].Flags) != 0 {
		t.Errorf("RA-1 %v", x.Bills[0].Flags)
	}
	b2 := x.Bills[1]
	if b2.Diff != 15000_00 || !strings.Contains(strings.Join(b2.Flags, " "), "more deducted") {
		t.Errorf("RA-2 %+v", b2)
	}
	if b2.OverCap != 10000_00 {
		t.Errorf("RA-2 takes cumulative to 60,000, 10,000 over the cap; got %d", b2.OverCap)
	}
	b3 := x.Bills[2]
	if b3.OverCap != 5000_50 || !strings.Contains(strings.Join(b3.Flags, " "), "probably rounding") {
		t.Errorf("RA-3 %+v", b3)
	}
	// Terms changed later: the old bill says what it was entered under.
	var termsSeq int
	for _, e := range r.Effective(p.ID) {
		if e.Kind == KindTerms {
			termsSeq = e.Seq
		}
	}
	nt := terms
	nt.RateBP = 1000
	add(t, r, Input{Kind: KindTerms, Project: p.ID, Supersedes: termsSeq, Terms: &nt})
	x = pos(t, r, p.ID, "2026-12-29")
	if !strings.Contains(strings.Join(x.Bills[0].Flags, " "), "Recorded when the terms said 5%") {
		t.Errorf("old bill should name the rate it was recorded under: %v", x.Bills[0].Flags)
	}
}

func TestTermsValidation(t *testing.T) {
	bad := []Terms{
		{RateBP: 0, Tranches: []Tranche{{ShareBP: 10000, Trigger: TriggerCompletion}}},
		{RateBP: 500, Tranches: []Tranche{{ShareBP: 5000, Trigger: TriggerCompletion}}},
		{RateBP: 500, Tranches: []Tranche{{ShareBP: 10000, Trigger: TriggerDate}}},
		{RateBP: 500, Tranches: []Tranche{{ShareBP: 10000, Trigger: "handover"}}},
		{RateBP: 500, CapBP: 500, Tranches: []Tranche{{ShareBP: 10000, Trigger: TriggerCompletion}}},
		{RateBP: 500},
	}
	for i, b := range bad {
		if ValidateTerms(b) == nil {
			t.Errorf("terms %d should be refused", i)
		}
	}
	if err := ValidateTerms(halfHalf()); err != nil {
		t.Error(err)
	}
}

// Trap 20: one bill or project typed two ways.
func TestLookAlikesRefused(t *testing.T) {
	r := New()
	p := newProject(t, r, "NH-48 Pkg 2", INR, halfHalf())
	if _, err := r.AddProject(Project{Name: "nh48 pkg2", Client: "client nh-48 pkg 2", Currency: INR}, halfHalf(), today, clock); err == nil {
		t.Error("a look-alike project should be refused")
	}
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100, 5))
	if _, err := r.Append(bill(p.ID, "ra 1", "2026-01-11", 100, 5), today, clock); err == nil {
		t.Error("RA-1 and 'ra 1' are one bill")
	}
}

// Hazard 6: rupees and pesos added together.
func TestTotalsNeverMixCurrencies(t *testing.T) {
	r := New()
	a := newProject(t, r, "Pune", INR, halfHalf())
	b := newProject(t, r, "Cebu", PHP, halfHalf())
	add(t, r, bill(a.ID, "1", "2026-01-10", 100000, 5000))
	add(t, r, bill(b.ID, "1", "2026-01-10", 300000, 15000))
	ch := r.Chase(today)
	if len(ch.Totals) != 2 {
		t.Fatalf("want one total per currency, got %+v", ch.Totals)
	}
	for _, tot := range ch.Totals {
		want := map[Currency]int64{INR: 5000, PHP: 15000}[tot.Currency]
		if tot.Held != want {
			t.Errorf("%s held %d, want %d", tot.Currency, tot.Held, want)
		}
	}
}

func TestEmptyRegisterChaseIsEmptyNotAllClear(t *testing.T) {
	ch := New().Chase(today)
	if ch.Projects != 0 || len(ch.Totals) != 0 {
		t.Fatalf("%+v", ch)
	}
}

func TestCheckRefusesBrokenFile(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100, 5))
	raw, _ := json.Marshal(r)
	broken := strings.Replace(string(raw), `"seq":2`, `"seq":7`, 1)
	var back Register
	if err := json.Unmarshal([]byte(broken), &back); err != nil {
		t.Fatal(err)
	}
	if back.Check() == nil {
		t.Fatal("an out-of-order ledger should be refused")
	}
	var good Register
	_ = json.Unmarshal(raw, &good)
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
}
