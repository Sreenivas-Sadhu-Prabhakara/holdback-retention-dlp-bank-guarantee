package holdback

import (
	"strings"
	"testing"
)

func bg(p, number, purpose, issued, expires string) Input {
	in := Input{Kind: KindBG, Project: p, Ref: number, On: MustParseDate(issued), Amount: 100000_00,
		BG: &BGDetail{Purpose: purpose, Bank: "State Bank"}}
	if expires != "" {
		in.BG.Expires = MustParseDate(expires)
	}
	return in
}

func onlyBG(t *testing.T, r *Register, p, asOf string) Guarantee {
	t.Helper()
	gs, err := r.Guarantees(p, MustParseDate(asOf))
	if err != nil || len(gs) != 1 {
		t.Fatalf("%v %v", gs, err)
	}
	return gs[0]
}

func flagText(g Guarantee) string {
	var s []string
	for _, f := range g.Flags {
		s = append(s, f.Level+": "+f.Text)
	}
	return strings.Join(s, " | ")
}

// Hazard 5: a guarantee shown as fine when it is not.
func TestNoExpiryIsNeverGreen(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bg(p.ID, "BG-1", PurposeOther, "2026-01-01", ""))
	if g := onlyBG(t, r, p.ID, "2026-12-29"); g.Level != LevelWarn || !strings.Contains(flagText(g), "No expiry date") {
		t.Fatalf("%s %s", g.Level, flagText(g))
	}
}

func TestExpiredAndExpiringFlags(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bg(p.ID, "BG-1", PurposeOther, "2026-01-01", "2027-01-20"))
	if g := onlyBG(t, r, p.ID, "2026-12-29"); g.Level != LevelWarn || !strings.Contains(flagText(g), "Expires in 22 days") {
		t.Fatalf("%s", flagText(g))
	}
	if g := onlyBG(t, r, p.ID, "2026-11-01"); g.Level != LevelOK {
		t.Fatalf("well before expiry: %s", flagText(g))
	}
	if g := onlyBG(t, r, p.ID, "2027-01-20"); !strings.Contains(flagText(g), "Expires in 0 days") {
		t.Fatalf("valid through its expiry day: %s", flagText(g))
	}
	if g := onlyBG(t, r, p.ID, "2027-01-21"); g.Level != LevelBad || !strings.Contains(flagText(g), "Expired on 2027-01-20") {
		t.Fatalf("%s", flagText(g))
	}
}

func TestPerformanceBGTiedToDLP(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	add(t, r, bill(p.ID, "RA-1", "2026-01-10", 100000, 5000))
	root := add(t, r, bg(p.ID, "PBG-7", PurposePerformance, "2025-06-01", "2026-12-31"))
	// No completion yet: the DLP end is unknown, so it says so.
	if g := onlyBG(t, r, p.ID, "2026-06-01"); !strings.Contains(g.NeededBasis, "cannot be dated") {
		t.Fatalf("%+v", g)
	}
	add(t, r, Input{Kind: KindCompletion, Project: p.ID, On: MustParseDate("2026-06-30")})
	// DLP ends 2027-06-30; the BG runs out first.
	g := onlyBG(t, r, p.ID, "2026-09-01")
	if g.NeededUntil != MustParseDate("2027-06-30") || !strings.Contains(flagText(g), "before the cover is needed until 2027-06-30") {
		t.Fatalf("%s", flagText(g))
	}
	// Extended to after the DLP; after the DLP ends it should come back.
	add(t, r, Input{Kind: KindBGExtend, Project: p.ID, Target: root.Seq, On: MustParseDate("2026-12-01"), BG: &BGDetail{Expires: MustParseDate("2027-09-30")}})
	g = onlyBG(t, r, p.ID, "2027-07-01")
	if g.Extensions != 1 || g.Expires != MustParseDate("2027-09-30") || g.Level != LevelBad || !strings.Contains(flagText(g), "purpose ended") {
		t.Fatalf("%+v %s", g, flagText(g))
	}
	// Returned: closed, and an extension after that is refused.
	add(t, r, Input{Kind: KindBGClose, Project: p.ID, Target: root.Seq, On: MustParseDate("2026-12-29"), BG: &BGDetail{Outcome: OutcomeReturned}})
	if g := onlyBG(t, r, p.ID, "2027-07-01"); !g.Closed || g.Level != LevelOK {
		t.Fatalf("%+v", g)
	}
	if _, err := r.Append(Input{Kind: KindBGExtend, Project: p.ID, Target: root.Seq, On: today, BG: &BGDetail{Expires: MustParseDate("2028-01-01")}}, today, clock); err == nil {
		t.Fatal("extending a returned guarantee should be refused")
	}
}

func TestBGCorrectionKeepsIdentityAndExtensionsMustMoveForward(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", PHP, halfHalf())
	root := add(t, r, bg(p.ID, "BG-1", PurposeMobilisation, "2026-01-01", "2027-06-30"))
	fixed := bg(p.ID, "BG-01", PurposeMobilisation, "2026-01-01", "2027-06-30")
	fixed.Supersedes = root.Seq
	add(t, r, fixed)
	if _, err := r.Append(Input{Kind: KindBGExtend, Project: p.ID, Target: root.Seq, On: today, BG: &BGDetail{Expires: MustParseDate("2027-06-30")}}, today, clock); err == nil {
		t.Fatal("an extension to the same date should be refused")
	}
	add(t, r, Input{Kind: KindBGExtend, Project: p.ID, Target: root.Seq, On: today, BG: &BGDetail{Expires: MustParseDate("2027-12-31")}})
	g := onlyBG(t, r, p.ID, "2026-12-29")
	if g.ID != root.Seq || g.Number != "BG-01" || g.Expires != MustParseDate("2027-12-31") {
		t.Fatalf("%+v", g)
	}
	if !strings.Contains(g.NeededBasis, "advance is fully recovered") {
		t.Fatalf("mobilisation BG should ask for the recovery date: %s", g.NeededBasis)
	}
}

func TestInvokedBGAndChaseList(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	root := add(t, r, bg(p.ID, "BG-9", PurposeOther, "2026-01-01", "2026-12-01"))
	ch := r.Chase(today)
	if len(ch.Items) != 1 || ch.Items[0].Level != LevelBad || ch.Totals[0].BGOpenCount != 1 {
		t.Fatalf("expired BG should head the chase list: %+v", ch)
	}
	if _, err := r.Append(Input{Kind: KindBGClose, Project: p.ID, Target: root.Seq, On: today, Amount: 100000_01, BG: &BGDetail{Outcome: OutcomeInvoked}}, today, clock); err == nil {
		t.Fatal("invoking more than the face value should be refused")
	}
	add(t, r, Input{Kind: KindBGClose, Project: p.ID, Target: root.Seq, On: today, Amount: 40000_00, BG: &BGDetail{Outcome: OutcomeInvoked}})
	g := onlyBG(t, r, p.ID, "2026-12-29")
	if g.Level != LevelBad || g.Invoked != 40000_00 {
		t.Fatalf("%+v", g)
	}
	if ch := r.Chase(today); len(ch.Items) != 0 || ch.Totals[0].BGOpenCount != 0 {
		t.Fatalf("a closed BG has nothing left to chase: %+v", ch.Items)
	}
}

func TestClaimPeriodAfterExpiry(t *testing.T) {
	r := New()
	p := newProject(t, r, "A", INR, halfHalf())
	in := bg(p.ID, "BG-2", PurposeOther, "2026-01-01", "2026-12-01")
	in.BG.ClaimUntil = MustParseDate("2027-03-01")
	add(t, r, in)
	if g := onlyBG(t, r, p.ID, "2026-12-29"); !strings.Contains(flagText(g), "claim can still be lodged until 2027-03-01") {
		t.Fatalf("%s", flagText(g))
	}
	bad := bg(p.ID, "BG-3", PurposeOther, "2026-01-01", "2026-12-01")
	bad.BG.ClaimUntil = MustParseDate("2026-11-01")
	if _, err := r.Append(bad, today, clock); err == nil {
		t.Fatal("a claim period ending before expiry should be refused")
	}
}
