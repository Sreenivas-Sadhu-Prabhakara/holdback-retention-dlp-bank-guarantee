package holdback

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AddProject creates a project together with its first set of terms, so no
// project ever exists without them.
func (r *Register) AddProject(p Project, terms Terms, today Date, now time.Time) (Project, error) {
	p.Name, p.Client, p.ContractRef = strings.TrimSpace(p.Name), strings.TrimSpace(p.Client), strings.TrimSpace(p.ContractRef)
	if err := checkNames(p); err != nil {
		return Project{}, err
	}
	if !p.Currency.Valid() {
		return Project{}, fmt.Errorf("%q is not a currency this tool handles: choose INR or PHP", p.Currency)
	}
	if err := r.nameFree(p, ""); err != nil {
		return Project{}, err
	}
	if err := ValidateTerms(terms); err != nil {
		return Project{}, err
	}
	p.ID = fmt.Sprintf("p%d", len(r.Projects)+1)
	p.CreatedAt = now.UTC().Truncate(time.Second)
	next := *r
	next.Projects = append(append([]Project(nil), r.Projects...), p)
	if _, err := next.Append(Input{Kind: KindTerms, Project: p.ID, Terms: &terms}, today, now); err != nil {
		return Project{}, err
	}
	*r = next
	return p, nil
}

// RenameProject changes a project's names. Nothing on the ledger is read
// against them, so editing them rewrites no history.
func (r *Register) RenameProject(id, name, client, contractRef string) (Project, error) {
	for i := range r.Projects {
		if r.Projects[i].ID != id {
			continue
		}
		p := r.Projects[i]
		p.Name, p.Client, p.ContractRef = strings.TrimSpace(name), strings.TrimSpace(client), strings.TrimSpace(contractRef)
		if err := checkNames(p); err != nil {
			return Project{}, err
		}
		if err := r.nameFree(p, id); err != nil {
			return Project{}, err
		}
		r.Projects[i] = p
		return p, nil
	}
	return Project{}, fmt.Errorf("there is no project %q", id)
}

func checkNames(p Project) error {
	if p.Name == "" || p.Client == "" {
		return errors.New("give the project name and the client")
	}
	if len(p.Name) > maxText || len(p.Client) > maxText || len(p.ContractRef) > maxText {
		return errors.New("a name is too long")
	}
	return nil
}

// nameFree refuses a second project whose name, folded, matches one already
// there for the same client: "NH-48 Pkg 2" and "nh48 pkg2" are one project.
func (r *Register) nameFree(p Project, except string) error {
	for _, o := range r.Projects {
		if o.ID != except && Fold(o.Name) == Fold(p.Name) && Fold(o.Client) == Fold(p.Client) {
			return fmt.Errorf("%q for %q looks like the project already recorded as %q for %q", p.Name, p.Client, o.Name, o.Client)
		}
	}
	return nil
}

// Totals are per currency; rupees and pesos are never added together.
type Totals struct {
	Currency     Currency `json:"currency"`
	Projects     int      `json:"projects"`
	Held         int64    `json:"held"`
	ClaimableNow int64    `json:"claimableNow"`
	Overdue      int64    `json:"overdue"`
	NotYetDue    int64    `json:"notYetDue"`
	Undated      int64    `json:"undated"`
	BGOpen       int64    `json:"bgOpen"`
	BGOpenCount  int      `json:"bgOpenCount"`
}

// ChaseItem is one line of the chase list.
type ChaseItem struct {
	Level       string   `json:"level"`
	Project     string   `json:"project"`
	ProjectName string   `json:"projectName"`
	Client      string   `json:"client"`
	Currency    Currency `json:"currency"`
	What        string   `json:"what"`
	Amount      int64    `json:"amount"`
	On          Date     `json:"on"`
	Text        string   `json:"text"`
}

// Chase is the whole picture across projects as of a date.
type Chase struct {
	AsOf      Date        `json:"asOf"`
	AlertDays int         `json:"alertDays"`
	Totals    []Totals    `json:"totals"`
	Items     []ChaseItem `json:"items"`
	Projects  int         `json:"projects"`
}

// Chase works through every project and guarantee and lists what needs doing.
func (r *Register) Chase(asOf Date) Chase {
	out := Chase{AsOf: asOf, AlertDays: r.AlertDays, Totals: []Totals{}, Items: []ChaseItem{}, Projects: len(r.Projects)}
	totals := map[Currency]*Totals{}
	for _, c := range Currencies() {
		totals[c] = &Totals{Currency: c}
	}
	for _, p := range r.Projects {
		pos, err := r.Position(p.ID, asOf)
		if err != nil {
			continue
		}
		t := totals[p.Currency]
		t.Projects++
		t.Held += max(pos.Held, 0)
		t.ClaimableNow += pos.ClaimableNow
		t.Overdue += pos.Overdue
		t.NotYetDue += pos.NotYetDue
		t.Undated += pos.Undated
		item := func(level, what string, amount int64, on Date, text string) {
			out.Items = append(out.Items, ChaseItem{level, p.ID, p.Name, p.Client, p.Currency, what, amount, on, text})
		}
		if pos.Held < 0 {
			item(LevelBad, "Ledger error", -pos.Held, Date{}, pos.Warnings[0])
		}
		for _, tr := range pos.Tranches {
			switch tr.Status {
			case StatusOverdue:
				item(LevelBad, "Overdue release: "+tr.Label, tr.Outstanding, tr.PayBy,
					fmt.Sprintf("Should have been paid by %s, %d days ago. %s Demand it now.", tr.PayBy, tr.Days, tr.Why))
			case StatusDue:
				item(LevelWarn, "Release due: "+tr.Label, tr.Outstanding, tr.TriggerOn,
					fmt.Sprintf("Fell due on %s; the client has until %s to pay. %s Send the claim.", tr.TriggerOn, tr.PayBy, tr.Why))
			case StatusNotDue:
				if tr.Days <= r.AlertDays {
					item(LevelInfo, "Coming up: "+tr.Label, tr.Outstanding, tr.TriggerOn,
						fmt.Sprintf("Falls due in %d days, on %s. %s Prepare the claim.", tr.Days, tr.TriggerOn, tr.Why))
				}
			case StatusUndated:
				item(LevelWarn, "Cannot be dated: "+tr.Label, tr.Outstanding, Date{}, tr.Why+" Record the completion date to date it.")
			}
		}
		gs, _ := r.Guarantees(p.ID, asOf)
		for _, g := range gs {
			if g.Closed {
				continue
			}
			t.BGOpen += g.Amount
			t.BGOpenCount++
			for _, f := range g.Flags {
				if f.Level == LevelBad || f.Level == LevelWarn {
					item(f.Level, "Guarantee "+g.Number+" ("+g.Bank+")", g.Amount, g.Expires, f.Text)
				}
			}
		}
	}
	for _, c := range Currencies() {
		if totals[c].Projects > 0 {
			out.Totals = append(out.Totals, *totals[c])
		}
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if levelRank[a.Level] != levelRank[b.Level] {
			return levelRank[a.Level] < levelRank[b.Level]
		}
		if a.On.Zero() != b.On.Zero() {
			return !a.On.Zero()
		}
		return a.On.Before(b.On)
	})
	return out
}

// Statement is everything a release-claim statement prints for one project.
type Statement struct {
	Contractor Contractor  `json:"contractor"`
	Position   Position    `json:"position"`
	Guarantees []Guarantee `json:"guarantees"`
	Ready      bool        `json:"ready"` // false while a ledger warning stands; the page stamps it DRAFT
}

// Statement gathers one project's statement as of a date. One worked out for a
// date after today is a look-ahead: it is stamped DRAFT, because sent today it
// would claim as due or overdue money that is not yet.
func (r *Register) Statement(projectID string, asOf, today Date) (Statement, error) {
	pos, err := r.Position(projectID, asOf)
	if err != nil {
		return Statement{}, err
	}
	gs, err := r.Guarantees(projectID, asOf)
	if err != nil {
		return Statement{}, err
	}
	ready := pos.Held >= 0 && pos.TermsSeq > 0
	if asOf.After(today) {
		ready = false
		pos.Warnings = append(pos.Warnings, fmt.Sprintf("Worked out for %s, which is after today (%s): a look-ahead, not a claim to send now. Clear the As of date to prepare the letter.", asOf, today))
	}
	return Statement{Contractor: r.Contractor, Position: pos, Guarantees: gs, Ready: ready}, nil
}
