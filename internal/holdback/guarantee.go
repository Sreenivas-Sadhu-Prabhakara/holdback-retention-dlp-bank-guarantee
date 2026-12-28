package holdback

import (
	"fmt"
	"sort"
)

// Alert levels, worst first.
const (
	LevelBad  = "bad"
	LevelWarn = "warn"
	LevelInfo = "info"
	LevelOK   = "ok"
)

var levelRank = map[string]int{LevelBad: 0, LevelWarn: 1, LevelInfo: 2, LevelOK: 3}

// Flag is one thing to say about a guarantee.
type Flag struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

// Guarantee is a bank guarantee as it stands on a date, rebuilt from its
// entries: the first one, any correction of it, its extensions and its close.
type Guarantee struct {
	ID          int      `json:"id"`  // the first entry's number, kept for life
	Seq         int      `json:"seq"` // the entry holding its current details
	Project     string   `json:"project"`
	ProjectName string   `json:"projectName"`
	Currency    Currency `json:"currency"`
	Purpose     string   `json:"purpose"`
	Bank        string   `json:"bank"`
	Number      string   `json:"number"`
	Amount      int64    `json:"amount"`
	Issued      Date     `json:"issued"`
	Expires     Date     `json:"expires"`
	ClaimUntil  Date     `json:"claimUntil"`
	NeededUntil Date     `json:"neededUntil"`
	NeededBasis string   `json:"neededBasis"`
	Extensions  int      `json:"extensions"`
	Closed      bool     `json:"closed"`
	Outcome     string   `json:"outcome,omitempty"`
	ClosedOn    Date     `json:"closedOn"`
	Invoked     int64    `json:"invoked"`
	ReturnDue   bool     `json:"returnDue"` // open, and the date it was needed until has come
	Level       string   `json:"level"`
	Flags       []Flag   `json:"flags"`
}

// PurposeLabel is the plain name of a purpose.
func PurposeLabel(p string) string {
	return map[string]string{
		PurposePerformance:  "Performance guarantee",
		PurposeRetention:    "Retention guarantee (in place of cash retention)",
		PurposeMobilisation: "Mobilisation-advance guarantee",
		PurposeOther:        "Other guarantee",
	}[p]
}

// Guarantees lists every guarantee on one project, worst first.
func (r *Register) Guarantees(projectID string, asOf Date) ([]Guarantee, error) {
	pos, err := r.Position(projectID, asOf)
	if err != nil {
		return nil, err
	}
	entries := r.Effective(projectID)
	byID := map[int]*Guarantee{}
	var ids []int
	for _, e := range entries {
		if e.Kind != KindBG {
			continue
		}
		id := r.root(e.Seq)
		g := &Guarantee{ID: id, Seq: e.Seq, Project: projectID, ProjectName: pos.Project.Name, Currency: pos.Project.Currency,
			Purpose: e.BG.Purpose, Bank: e.BG.Bank, Number: e.Ref, Amount: e.Amount, Issued: e.On,
			Expires: e.BG.Expires, ClaimUntil: e.BG.ClaimUntil, NeededUntil: e.BG.NeededUntil, Flags: []Flag{}}
		byID[id] = g
		ids = append(ids, id)
	}
	for _, e := range entries {
		g := byID[e.Target]
		if g == nil {
			continue // its guarantee was withdrawn
		}
		switch e.Kind {
		case KindBGExtend:
			g.Extensions++
			if e.BG.Expires.After(g.Expires) {
				g.Expires, g.ClaimUntil = e.BG.Expires, e.BG.ClaimUntil
			}
		case KindBGClose:
			g.Closed, g.Outcome, g.ClosedOn = true, e.BG.Outcome, e.On
			if e.BG.Outcome == OutcomeInvoked {
				g.Invoked = e.Amount
			}
		}
	}

	out := make([]Guarantee, 0, len(ids))
	for _, id := range ids {
		g := byID[id]
		judge(g, pos, asOf, r.AlertDays)
		out = append(out, *g)
	}
	sort.SliceStable(out, func(i, j int) bool { return levelRank[out[i].Level] < levelRank[out[j].Level] })
	return out, nil
}

// judge decides what to say about one guarantee. It never says "fine" about a
// guarantee whose expiry nobody recorded.
func judge(g *Guarantee, pos Position, asOf Date, alertDays int) {
	cur := g.Currency
	add := func(level, text string, args ...any) {
		g.Flags = append(g.Flags, Flag{level, fmt.Sprintf(text, args...)})
	}

	switch {
	case !g.NeededUntil.Zero():
		g.NeededBasis = "as you recorded it"
	case g.Purpose == PurposeRetention || g.Purpose == PurposePerformance:
		g.NeededUntil = pos.DLPEnd
		if pos.DLPEnd.Zero() {
			g.NeededBasis = "the end of the DLP, which cannot be dated yet (no completion date recorded)"
		} else {
			g.NeededBasis = "the end of the DLP (" + pos.DLPBasis + ")"
		}
	case g.Purpose == PurposeMobilisation:
		g.NeededBasis = "until the advance is fully recovered from your bills: record that date when it happens"
	default:
		g.NeededBasis = "not recorded"
	}

	if g.Closed {
		if g.Outcome == OutcomeInvoked {
			add(LevelBad, "Invoked by the client on %s for %s.", g.ClosedOn, FormatAmount(g.Invoked, cur))
		} else {
			add(LevelOK, "Returned or discharged on %s.", g.ClosedOn)
		}
		g.Level = g.Flags[0].Level
		return
	}

	purposeOver := !g.NeededUntil.Zero() && !asOf.Before(g.NeededUntil)
	g.ReturnDue = purposeOver
	if purposeOver {
		add(LevelBad, "Its purpose ended on %s (%s). Ask the client to return it: until it is back or discharged in writing it still counts against your bank limit.", g.NeededUntil, g.NeededBasis)
	}
	switch {
	case g.Expires.Zero():
		add(LevelWarn, "No expiry date recorded. It cannot be watched until you add the date printed on the guarantee.")
	case asOf.After(g.Expires):
		if !g.ClaimUntil.Zero() && !asOf.After(g.ClaimUntil) {
			add(LevelBad, "Expired on %s, but a claim can still be lodged until %s. Get the original back or a written discharge.", g.Expires, g.ClaimUntil)
		} else {
			add(LevelBad, "Expired on %s and not marked returned. Get the original back or a written discharge, then record it here.", g.Expires)
		}
	default:
		days := DaysBetween(asOf, g.Expires)
		if days <= alertDays && !purposeOver {
			add(LevelWarn, "Expires in %d days, on %s. Arrange the renewal with your bank, or get it returned if it is no longer needed; a client facing an expiring guarantee may ask to extend it or invoke it.", days, g.Expires)
		}
		if !g.NeededUntil.Zero() && g.Expires.Before(g.NeededUntil) {
			add(LevelWarn, "Expires on %s, before the cover is needed until %s. Expect the client to ask for an extension.", g.Expires, g.NeededUntil)
		}
	}
	if g.NeededUntil.Zero() {
		add(LevelInfo, "Needed until: %s.", g.NeededBasis)
	}
	if len(g.Flags) == 0 || allInfo(g.Flags) {
		add(LevelOK, "In force until %s.", g.Expires)
	}
	sort.SliceStable(g.Flags, func(i, j int) bool { return levelRank[g.Flags[i].Level] < levelRank[g.Flags[j].Level] })
	g.Level = g.Flags[0].Level
	if g.Level == LevelInfo {
		g.Level = LevelOK
	}
}

func allInfo(fs []Flag) bool {
	for _, f := range fs {
		if f.Level != LevelInfo {
			return false
		}
	}
	return true
}
