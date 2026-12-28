package holdback

import (
	"fmt"
	"sort"
)

// BillLine is one effective bill with the checks worked against the terms.
type BillLine struct {
	Entry
	Expected   int64    `json:"expected"`   // the terms' rate on this bill's work value, half up
	Diff       int64    `json:"diff"`       // deducted − expected
	Cumulative int64    `json:"cumulative"` // retention deducted to date, this bill included, in bill-date order
	OverCap    int64    `json:"overCap"`    // the part of this bill's retention above the cap
	Flags      []string `json:"flags"`
}

// Tranche statuses.
const (
	StatusUndated = "undated" // its trigger date is not known yet
	StatusNotDue  = "not_due" // the trigger date is still ahead
	StatusDue     = "due"     // triggered, inside the client's payment period
	StatusOverdue = "overdue" // past the payment period and not paid
	StatusSettled = "settled" // paid in full
	StatusNothing = "nothing" // no retention held for it
)

// TrancheLine is one release tranche worked out as of a date.
type TrancheLine struct {
	Index       int    `json:"index"`
	Label       string `json:"label"`
	ShareBP     int    `json:"shareBP"`
	Trigger     string `json:"trigger"`
	TriggerOn   Date   `json:"triggerOn"`
	PayBy       Date   `json:"payBy"`
	Amount      int64  `json:"amount"`      // its share of all retention deducted
	Covered     int64  `json:"covered"`     // releases applied to it, oldest tranche first
	Outstanding int64  `json:"outstanding"` // amount − covered
	Status      string `json:"status"`
	Days        int    `json:"days"` // not_due: days until it falls due; overdue: days past the pay-by date
	Why         string `json:"why"`
}

// Position is a project's retention worked out from its ledger as of a date.
type Position struct {
	Project      Project       `json:"project"`
	AsOf         Date          `json:"asOf"`
	Terms        Terms         `json:"terms"`
	TermsSeq     int           `json:"termsSeq"`
	Bills        []BillLine    `json:"bills"`
	Releases     []Entry       `json:"releases"`
	Deducted     int64         `json:"deducted"`
	Released     int64         `json:"released"`
	Held         int64         `json:"held"` // deducted − released; negative means a recording error
	CapAmount    int64         `json:"capAmount"`
	Completion   Date          `json:"completion"`
	DLPEnd       Date          `json:"dlpEnd"`
	DLPBasis     string        `json:"dlpBasis"`
	Tranches     []TrancheLine `json:"tranches"`
	ClaimableNow int64         `json:"claimableNow"` // due + overdue
	Overdue      int64         `json:"overdue"`
	NotYetDue    int64         `json:"notYetDue"`
	Undated      int64         `json:"undated"`
	Warnings     []string      `json:"warnings"`
}

// Position replays one project's ledger. It never fails: whatever cannot be
// worked out is reported in Warnings rather than left blank.
func (r *Register) Position(projectID string, asOf Date) (Position, error) {
	project, ok := r.Project(projectID)
	if !ok {
		return Position{}, fmt.Errorf("there is no project %q", projectID)
	}
	cur := project.Currency
	p := Position{Project: project, AsOf: asOf, Bills: []BillLine{}, Releases: []Entry{}, Tranches: []TrancheLine{}, Warnings: []string{}}
	entries := r.Effective(projectID)

	var dlpStated *Entry
	for i := range entries {
		e := entries[i]
		switch e.Kind {
		case KindTerms:
			p.Terms, p.TermsSeq = *e.Terms, e.Seq
		case KindRelease:
			p.Releases = append(p.Releases, e)
			p.Released += e.Amount
		case KindCompletion:
			p.Completion = e.On
		case KindDLPEnd:
			dlpStated = &entries[i]
		}
	}
	if p.TermsSeq == 0 {
		p.Warnings = append(p.Warnings, "No retention terms are recorded for this project, so nothing can be dated or checked.")
	}
	if p.Terms.CapBP > 0 && p.Terms.ContractValue > 0 {
		p.CapAmount = PercentOf(p.Terms.ContractValue, p.Terms.CapBP)
	}

	for _, e := range sortedBills(entries) {
		line := BillLine{Entry: e, Flags: []string{}}
		p.Deducted += e.Amount
		line.Cumulative = p.Deducted
		if p.TermsSeq > 0 {
			line.Expected = PercentOf(e.Gross, p.Terms.RateBP)
			line.Diff = e.Amount - line.Expected
			rate := FormatPercent(p.Terms.RateBP)
			switch {
			case line.Diff == 0:
			case abs(line.Diff) <= 100:
				line.Flags = append(line.Flags, fmt.Sprintf("Differs from %s of the work value by %s: within one %s, probably rounding.", rate, FormatAmount(abs(line.Diff), cur), unitName(cur)))
			case line.Diff > 0:
				line.Flags = append(line.Flags, fmt.Sprintf("%s more deducted than %s of the work value (%s). Check the bill against the contract.", FormatAmount(line.Diff, cur), rate, FormatAmount(line.Expected, cur)))
			default:
				line.Flags = append(line.Flags, fmt.Sprintf("%s less deducted than %s of the work value (%s).", FormatAmount(-line.Diff, cur), rate, FormatAmount(line.Expected, cur)))
			}
			if e.RateAtBP != 0 && e.RateAtBP != p.Terms.RateBP {
				line.Flags = append(line.Flags, fmt.Sprintf("Recorded when the terms said %s; they now say %s, and this check uses %s.", FormatPercent(e.RateAtBP), rate, rate))
			}
		}
		if p.CapAmount > 0 && line.Cumulative > p.CapAmount {
			line.OverCap = min(e.Amount, line.Cumulative-p.CapAmount)
			if line.OverCap > 0 {
				line.Flags = append(line.Flags, fmt.Sprintf("Takes retention %s over the cap of %s (%s of the contract value).", FormatAmount(line.OverCap, cur), FormatAmount(p.CapAmount, cur), FormatPercent(p.Terms.CapBP)))
			}
		}
		p.Bills = append(p.Bills, line)
	}
	p.Held = p.Deducted - p.Released
	if p.Held < 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Releases recorded (%s) are more than the retention deducted (%s) by %s. A bill is missing or a release is wrong; the figures below cannot be trusted until it is fixed.",
			FormatAmount(p.Released, cur), FormatAmount(p.Deducted, cur), FormatAmount(-p.Held, cur)))
	}

	switch {
	case dlpStated != nil:
		p.DLPEnd = dlpStated.On
		p.DLPBasis = fmt.Sprintf("stated by the client (entry #%d): %s", dlpStated.Seq, dlpStated.Note)
	case !p.Completion.Zero() && p.TermsSeq > 0:
		p.DLPEnd = AddMonths(p.Completion, p.Terms.DLPMonths)
		p.DLPBasis = fmt.Sprintf("completion %s plus %d months, read as the same day of the month (the contract or the client's certificate decides; record the stated date if it differs)", p.Completion, p.Terms.DLPMonths)
	default:
		p.DLPBasis = "cannot be dated: no completion date is recorded"
	}

	p.Tranches = tranches(p, cur)
	for _, t := range p.Tranches {
		switch t.Status {
		case StatusDue:
			p.ClaimableNow += t.Outstanding
		case StatusOverdue:
			p.ClaimableNow += t.Outstanding
			p.Overdue += t.Outstanding
		case StatusNotDue:
			p.NotYetDue += t.Outstanding
		case StatusUndated:
			p.Undated += t.Outstanding
		}
	}
	if p.Undated > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s of retention cannot be dated yet: record the completion date (and the DLP end, if the client has stated one) to see when it falls due.", FormatAmount(p.Undated, cur)))
	}
	return p, nil
}

func tranches(p Position, cur Currency) []TrancheLine {
	ts := p.Terms.Tranches
	shares := make([]int, len(ts))
	for i, t := range ts {
		shares[i] = t.ShareBP
	}
	base := max(p.Deducted, 0)
	amounts := Split(base, shares)
	lines := make([]TrancheLine, len(ts))
	for i, t := range ts {
		l := TrancheLine{Index: i + 1, Label: t.Label, ShareBP: t.ShareBP, Trigger: t.Trigger, Amount: amounts[i]}
		switch t.Trigger {
		case TriggerCompletion:
			l.TriggerOn = p.Completion
		case TriggerDLPEnd:
			l.TriggerOn = p.DLPEnd
		case TriggerDate:
			l.TriggerOn = t.On
		}
		if l.Label == "" {
			l.Label = map[string]string{TriggerCompletion: "On completion", TriggerDLPEnd: "At the end of the DLP", TriggerDate: "On a fixed date"}[t.Trigger]
		}
		if !l.TriggerOn.Zero() {
			l.PayBy = AddDays(l.TriggerOn, p.Terms.PayDays)
		}
		lines[i] = l
	}

	// Releases are money, not tied to a tranche: apply them to the tranche
	// that falls due first, undated ones last in the contract's order.
	order := make([]int, len(lines))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := lines[order[a]].TriggerOn, lines[order[b]].TriggerOn
		if x.Zero() || y.Zero() {
			return !x.Zero() && y.Zero()
		}
		return x.Before(y)
	})
	left := max(p.Released, 0)
	for _, i := range order {
		l := &lines[i]
		l.Covered = min(left, l.Amount)
		left -= l.Covered
		l.Outstanding = l.Amount - l.Covered
	}

	for i := range lines {
		l := &lines[i]
		trig := map[string]string{TriggerCompletion: "completion", TriggerDLPEnd: "the end of the DLP", TriggerDate: "a fixed date"}[l.Trigger]
		l.Why = fmt.Sprintf("%s of the %s retention deducted, released on %s", FormatPercent(l.ShareBP), FormatAmount(base, cur), trig)
		switch {
		case l.Amount == 0:
			l.Status = StatusNothing
		case l.Outstanding == 0:
			l.Status = StatusSettled
		case l.TriggerOn.Zero():
			l.Status = StatusUndated
			l.Why += ", which is not recorded yet"
		case p.AsOf.Before(l.TriggerOn):
			l.Status = StatusNotDue
			l.Days = DaysBetween(p.AsOf, l.TriggerOn)
		case !p.AsOf.After(l.PayBy):
			l.Status = StatusDue
		default:
			l.Status = StatusOverdue
			l.Days = DaysBetween(l.PayBy, p.AsOf)
		}
		if !l.TriggerOn.Zero() {
			l.Why += fmt.Sprintf(" (%s), payable within %d days, by %s", l.TriggerOn, p.Terms.PayDays, l.PayBy)
		}
		l.Why += "."
	}
	return lines
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func unitName(c Currency) string {
	if c == PHP {
		return "peso"
	}
	return "rupee"
}
