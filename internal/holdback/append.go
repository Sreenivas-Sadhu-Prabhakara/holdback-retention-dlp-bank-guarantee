package holdback

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Input is a new entry before it is checked and numbered.
type Input struct {
	Kind       Kind
	Project    string
	Supersedes int
	Target     int
	On         Date
	Ref        string
	Gross      int64
	Amount     int64
	Terms      *Terms
	BG         *BGDetail
	Note       string
}

const maxText = 300

// ValidateTerms checks a set of retention terms on their own.
func ValidateTerms(t Terms) error {
	if t.RateBP <= 0 {
		return errors.New("the retention rate must be more than 0%")
	}
	if t.CapBP < 0 || t.CapBP > 10000 {
		return errors.New("the cap must be between 0% and 100%")
	}
	if t.CapBP > 0 && t.ContractValue <= 0 {
		return errors.New("a cap is a share of the contract value, so record the contract value too")
	}
	if t.ContractValue < 0 || t.ContractValue > MaxAmount {
		return errors.New("the contract value is out of range")
	}
	if t.DLPMonths < 0 || t.DLPMonths > 120 {
		return errors.New("the DLP must be between 0 and 120 months")
	}
	if t.PayDays < 0 || t.PayDays > 365 {
		return errors.New("the payment period must be between 0 and 365 days")
	}
	if len(t.ClauseRef) > maxText {
		return errors.New("the clause reference is too long")
	}
	if len(t.Tranches) == 0 || len(t.Tranches) > 6 {
		return errors.New("give between one and six release tranches")
	}
	sum := 0
	for i, tr := range t.Tranches {
		if tr.ShareBP <= 0 {
			return fmt.Errorf("tranche %d has no share", i+1)
		}
		sum += tr.ShareBP
		switch tr.Trigger {
		case TriggerCompletion, TriggerDLPEnd:
			if !tr.On.Zero() {
				return fmt.Errorf("tranche %d falls due on an event, so it takes no date", i+1)
			}
		case TriggerDate:
			if tr.On.Zero() {
				return fmt.Errorf("tranche %d falls due on a fixed date: give the date", i+1)
			}
		default:
			return fmt.Errorf("tranche %d: %q is not a release trigger", i+1, tr.Trigger)
		}
		if len(tr.Label) > maxText {
			return fmt.Errorf("tranche %d: the label is too long", i+1)
		}
	}
	if sum != 10000 {
		return fmt.Errorf("the tranches add up to %s of the retention, not 100%%", FormatPercent(sum))
	}
	return nil
}

// Append checks a new entry against the ledger as it stands and adds it.
// today is the contractor's day, used to refuse an event dated in the future;
// now is the recording time stamped on the entry.
func (r *Register) Append(in Input, today Date, now time.Time) (Entry, error) {
	project, ok := r.Project(in.Project)
	if !ok {
		return Entry{}, fmt.Errorf("there is no project %q", in.Project)
	}
	in.Ref, in.Note = strings.TrimSpace(in.Ref), strings.TrimSpace(in.Note)
	if len(in.Ref) > maxText || len(in.Note) > maxText {
		return Entry{}, errors.New("a reference or note is too long")
	}
	if in.Amount < 0 || in.Gross < 0 || in.Amount > MaxAmount || in.Gross > MaxAmount {
		return Entry{}, errors.New("an amount is out of range")
	}
	effective := r.Effective(in.Project)
	find := func(seq int) (Entry, bool) {
		for _, e := range effective {
			if e.Seq == seq {
				return e, true
			}
		}
		return Entry{}, false
	}

	if in.Kind == KindWithdraw {
		if in.Supersedes != 0 {
			return Entry{}, errors.New("a withdrawal cannot itself be corrected")
		}
	} else if in.Supersedes != 0 {
		old, ok := find(in.Supersedes)
		if !ok {
			return Entry{}, fmt.Errorf("entry #%d is not a counted entry of this project: correct the latest version of it", in.Supersedes)
		}
		if old.Kind != in.Kind {
			return Entry{}, fmt.Errorf("entry #%d is a %s, not a %s", in.Supersedes, old.Kind, in.Kind)
		}
		if in.Kind == KindBGExtend || in.Kind == KindBGClose {
			in.Target = old.Target
		}
	}

	// The terms, the completion date and a stated DLP end each have exactly
	// one current version: a second one must say which it replaces.
	if in.Kind == KindTerms || in.Kind == KindCompletion || in.Kind == KindDLPEnd {
		for _, e := range effective {
			if e.Kind == in.Kind && e.Seq != in.Supersedes {
				return Entry{}, fmt.Errorf("entry #%d already records this; a new one must replace it as a correction", e.Seq)
			}
		}
	}

	notFuture := func(what string) error {
		if in.On.Zero() {
			return fmt.Errorf("give the %s", what)
		}
		if in.On.After(today) {
			return fmt.Errorf("the %s %s is after today (%s): record an event once it has happened", what, in.On, today)
		}
		return nil
	}

	entry := Entry{Seq: len(r.Entries) + 1, RecordedAt: now.UTC().Truncate(time.Second), Project: in.Project, Kind: in.Kind,
		Supersedes: in.Supersedes, Target: in.Target, On: in.On, Ref: in.Ref, Note: in.Note}

	switch in.Kind {
	case KindTerms:
		if in.Terms == nil {
			return Entry{}, errors.New("no terms were given")
		}
		if err := ValidateTerms(*in.Terms); err != nil {
			return Entry{}, err
		}
		t := *in.Terms
		t.Tranches = append([]Tranche(nil), t.Tranches...)
		entry.Terms, entry.On, entry.Ref = &t, today, ""

	case KindBill:
		if in.Ref == "" {
			return Entry{}, errors.New("give the bill number")
		}
		if err := notFuture("bill date"); err != nil {
			return Entry{}, err
		}
		if in.Gross <= 0 {
			return Entry{}, errors.New("give the value of work the retention was worked on")
		}
		if in.Amount > in.Gross {
			return Entry{}, errors.New("the retention deducted is more than the work value of the bill")
		}
		for _, e := range effective {
			if e.Kind == KindBill && e.Seq != in.Supersedes && Fold(e.Ref) == Fold(in.Ref) {
				return Entry{}, fmt.Errorf("bill %q is already recorded as %q (entry #%d): correct that entry instead of adding it twice", in.Ref, e.Ref, e.Seq)
			}
		}
		entry.Gross, entry.Amount = in.Gross, in.Amount
		for _, e := range effective {
			if e.Kind == KindTerms {
				entry.RateAtBP = e.Terms.RateBP
			}
		}

	case KindRelease:
		if err := notFuture("release date"); err != nil {
			return Entry{}, err
		}
		if in.Amount <= 0 {
			return Entry{}, errors.New("give the amount released")
		}
		entry.Amount = in.Amount

	case KindCompletion:
		if err := notFuture("completion date"); err != nil {
			return Entry{}, err
		}

	case KindDLPEnd:
		if in.On.Zero() {
			return Entry{}, errors.New("give the DLP end date the client stated")
		}
		if in.Note == "" {
			return Entry{}, errors.New("say where this date comes from (the client's letter or certificate)")
		}
		var completion Date
		for _, e := range effective {
			if e.Kind == KindCompletion {
				completion = e.On
			}
		}
		if completion.Zero() {
			return Entry{}, errors.New("record the completion date first: a DLP end needs a start")
		}
		if in.On.Before(completion) {
			return Entry{}, fmt.Errorf("the DLP cannot end on %s, before completion on %s", in.On, completion)
		}

	case KindBG:
		if in.BG == nil {
			return Entry{}, errors.New("no guarantee details were given")
		}
		bg := *in.BG
		bg.Bank, bg.Outcome = strings.TrimSpace(bg.Bank), ""
		if PurposeLabel(bg.Purpose) == "" {
			return Entry{}, fmt.Errorf("%q is not a guarantee purpose", bg.Purpose)
		}
		if in.Ref == "" || bg.Bank == "" {
			return Entry{}, errors.New("give the guarantee number and the issuing bank")
		}
		if len(bg.Bank) > maxText {
			return Entry{}, errors.New("the bank name is too long")
		}
		if err := notFuture("issue date"); err != nil {
			return Entry{}, err
		}
		if in.Amount <= 0 {
			return Entry{}, errors.New("give the guarantee amount")
		}
		if !bg.Expires.Zero() && bg.Expires.Before(in.On) {
			return Entry{}, errors.New("the guarantee cannot expire before it was issued")
		}
		if !bg.ClaimUntil.Zero() && (bg.Expires.Zero() || bg.ClaimUntil.Before(bg.Expires)) {
			return Entry{}, errors.New("the claim period ends on or after the expiry date: give the expiry first")
		}
		entry.Amount, entry.BG, entry.Target = in.Amount, &bg, 0
		if in.Supersedes != 0 {
			for _, e := range effective {
				if (e.Kind == KindBGClose) && e.Target == r.root(in.Supersedes) {
					return Entry{}, errors.New("this guarantee is closed: withdraw the close first if it was a mistake")
				}
			}
		}

	case KindBGExtend, KindBGClose:
		if in.BG == nil {
			return Entry{}, errors.New("no guarantee details were given")
		}
		gs, err := r.Guarantees(in.Project, today)
		if err != nil {
			return Entry{}, err
		}
		var g *Guarantee
		for i := range gs {
			if gs[i].ID == in.Target {
				g = &gs[i]
			}
		}
		if g == nil {
			return Entry{}, fmt.Errorf("there is no counted guarantee #%d on this project", in.Target)
		}
		if g.Closed && in.Supersedes == 0 {
			return Entry{}, fmt.Errorf("guarantee %s is already closed", g.Number)
		}
		if err := notFuture("date"); err != nil {
			return Entry{}, err
		}
		if in.Kind == KindBGExtend {
			if in.BG.Expires.Zero() {
				return Entry{}, errors.New("give the new expiry date")
			}
			if in.Supersedes == 0 && !g.Expires.Zero() && !in.BG.Expires.After(g.Expires) {
				return Entry{}, fmt.Errorf("the new expiry %s is not after the current one, %s", in.BG.Expires, g.Expires)
			}
			if !in.BG.ClaimUntil.Zero() && in.BG.ClaimUntil.Before(in.BG.Expires) {
				return Entry{}, errors.New("the claim period ends on or after the expiry date")
			}
			entry.BG = &BGDetail{Expires: in.BG.Expires, ClaimUntil: in.BG.ClaimUntil}
		} else {
			switch in.BG.Outcome {
			case OutcomeReturned:
			case OutcomeInvoked:
				if in.Amount <= 0 || in.Amount > g.Amount {
					return Entry{}, fmt.Errorf("give the amount invoked, at most the guarantee's %s", FormatAmount(g.Amount, project.Currency))
				}
				entry.Amount = in.Amount
			default:
				return Entry{}, errors.New("say whether it was returned or invoked")
			}
			entry.BG = &BGDetail{Outcome: in.BG.Outcome}
		}

	case KindWithdraw:
		old, ok := find(in.Target)
		if !ok {
			return Entry{}, fmt.Errorf("entry #%d is not a counted entry of this project", in.Target)
		}
		if old.Kind == KindTerms {
			return Entry{}, errors.New("the terms cannot be withdrawn, only corrected")
		}
		if in.Note == "" {
			return Entry{}, errors.New("say why the entry is withdrawn")
		}
		entry.On = today

	default:
		return Entry{}, fmt.Errorf("%q is not something this ledger records", in.Kind)
	}

	// Try it on a copy, and refuse anything that would leave the ledger
	// claiming more money came back than was ever held.
	trial := &Register{Projects: r.Projects, Entries: append(append([]Entry(nil), r.Entries...), entry), AlertDays: r.AlertDays}
	before, _ := r.Position(in.Project, today)
	after, _ := trial.Position(in.Project, today)
	if after.Held < 0 && after.Held < before.Held {
		return Entry{}, fmt.Errorf("this would make the releases (%s) more than the retention deducted (%s): check the amounts, or record the missing bill first",
			FormatAmount(after.Released, project.Currency), FormatAmount(after.Deducted, project.Currency))
	}
	r.Entries = append(r.Entries, entry)
	return entry, nil
}
