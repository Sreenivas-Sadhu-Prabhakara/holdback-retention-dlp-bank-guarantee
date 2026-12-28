package holdback

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

// The register is two things: a short list of projects (names only), and one
// append-only ledger of entries. Every figure the tool shows — retention held,
// what is due, when a guarantee should come back — is worked out by replaying
// the ledger. Nothing is stored as a running total, and no entry is ever edited
// or deleted: a correction is a new entry that supersedes an old one, and a
// mistake is withdrawn by a new entry that says why. Both stay visible.

// Kind says what an entry records.
type Kind string

const (
	KindTerms      Kind = "terms"      // the contract's retention terms
	KindBill       Kind = "bill"       // retention deducted on one bill
	KindRelease    Kind = "release"    // retention paid back to the contractor
	KindCompletion Kind = "completion" // the completion / taking-over date that starts the DLP
	KindDLPEnd     Kind = "dlp_end"    // a DLP end date stated by the client, replacing the computed one
	KindBG         Kind = "bg"         // a bank guarantee given to the client
	KindBGExtend   Kind = "bg_extend"  // a guarantee's expiry extended by amendment
	KindBGClose    Kind = "bg_close"   // a guarantee returned, or invoked by the client
	KindWithdraw   Kind = "withdraw"   // an entry withdrawn as a mistake
)

// Triggers a release tranche can hang on.
const (
	TriggerCompletion = "completion"
	TriggerDLPEnd     = "dlp_end"
	TriggerDate       = "date"
)

// BG purposes, and BG close outcomes.
const (
	PurposePerformance  = "performance"
	PurposeRetention    = "retention"
	PurposeMobilisation = "mobilisation"
	PurposeOther        = "other"

	OutcomeReturned = "returned"
	OutcomeInvoked  = "invoked"
)

// Tranche is one part of the retention the contract releases on one event.
type Tranche struct {
	ShareBP int    `json:"shareBP"` // basis points of all retention deducted
	Trigger string `json:"trigger"` // completion | dlp_end | date
	On      Date   `json:"on"`      // only for a fixed-date trigger
	Label   string `json:"label,omitempty"`
}

// Terms are the project's retention terms, copied from the contract.
type Terms struct {
	RateBP        int       `json:"rateBP"`        // retention per bill, basis points of the bill's work value
	CapBP         int       `json:"capBP"`         // 0 = no cap; else a ceiling as basis points of ContractValue
	ContractValue int64     `json:"contractValue"` // minor units; 0 = not recorded
	DLPMonths     int       `json:"dlpMonths"`
	PayDays       int       `json:"payDays"` // days the client has to pay after a release falls due
	ClauseRef     string    `json:"clauseRef,omitempty"`
	Tranches      []Tranche `json:"tranches"`
}

// BGDetail is what a bank guarantee entry carries.
type BGDetail struct {
	Purpose     string `json:"purpose"`
	Bank        string `json:"bank"`
	Expires     Date   `json:"expires"`     // zero = not recorded, which is never read as fine
	ClaimUntil  Date   `json:"claimUntil"`  // the last day a claim may be lodged, if the BG states one
	NeededUntil Date   `json:"neededUntil"` // for mobilisation/other: the date the purpose ended or ends
	Outcome     string `json:"outcome,omitempty"`
}

// Entry is one line of the ledger. RecordedAt is when it was typed, taken
// from this machine's clock; On is the date the user says the event happened.
// The two are different fields on purpose and are shown separately.
type Entry struct {
	Seq        int       `json:"seq"`
	RecordedAt time.Time `json:"recordedAt"`
	Project    string    `json:"project"`
	Kind       Kind      `json:"kind"`
	Supersedes int       `json:"supersedes,omitempty"` // seq of the entry this one corrects
	Target     int       `json:"target,omitempty"`     // withdraw: seq withdrawn; bg_extend/bg_close: the guarantee's first seq
	On         Date      `json:"on"`
	Ref        string    `json:"ref,omitempty"`
	Gross      int64     `json:"gross,omitempty"`  // bill: work value retention is worked on
	Amount     int64     `json:"amount,omitempty"` // bill: retention deducted; release: paid back; bg: face value; bg_close invoked: encashed
	Terms      *Terms    `json:"terms,omitempty"`
	RateAtBP   int       `json:"rateAtBP,omitempty"` // bill: the rate in force when it was entered
	BG         *BGDetail `json:"bg,omitempty"`
	Note       string    `json:"note,omitempty"`
}

// Project is the master record. Only its names are editable; its currency is
// fixed once created, because every amount on its ledger is in that currency.
type Project struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Client      string    `json:"client"`
	ContractRef string    `json:"contractRef"`
	Currency    Currency  `json:"currency"`
	CreatedAt   time.Time `json:"createdAt"`
}

// Contractor is printed at the head of a release-claim statement.
type Contractor struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Register is the whole data file.
type Register struct {
	Contractor Contractor `json:"contractor"`
	AlertDays  int        `json:"alertDays"`
	Projects   []Project  `json:"projects"`
	Entries    []Entry    `json:"entries"`
}

// DefaultAlertDays is how far ahead the chase list looks. It is this tool's
// own convention, not a rule, and is editable.
const DefaultAlertDays = 30

// New is an empty register.
func New() *Register {
	return &Register{AlertDays: DefaultAlertDays, Projects: []Project{}, Entries: []Entry{}}
}

// Normalise fills nil slices and a missing alert window after loading.
func (r *Register) Normalise() {
	if r.Projects == nil {
		r.Projects = []Project{}
	}
	if r.Entries == nil {
		r.Entries = []Entry{}
	}
	if r.AlertDays <= 0 {
		r.AlertDays = DefaultAlertDays
	}
}

// Check re-validates a loaded file's structure: sequence numbers in order and
// unique, every entry on a known project, references pointing backwards. A
// file that fails is refused at startup rather than opened half-understood.
func (r *Register) Check() error {
	projects := map[string]bool{}
	for _, p := range r.Projects {
		if p.ID == "" || projects[p.ID] {
			return fmt.Errorf("project id %q is missing or repeated", p.ID)
		}
		if !p.Currency.Valid() {
			return fmt.Errorf("project %s has currency %q, which this tool does not know", p.ID, p.Currency)
		}
		projects[p.ID] = true
	}
	for i, e := range r.Entries {
		if e.Seq != i+1 {
			return fmt.Errorf("entry %d carries number %d: the ledger is out of order or has a gap", i+1, e.Seq)
		}
		if !projects[e.Project] {
			return fmt.Errorf("entry %d is on project %q, which is not in the file", e.Seq, e.Project)
		}
		if e.Supersedes >= e.Seq || e.Target >= e.Seq {
			return fmt.Errorf("entry %d refers forward to an entry that did not exist yet", e.Seq)
		}
		if (e.Kind == KindTerms) != (e.Terms != nil) {
			return fmt.Errorf("entry %d: terms are missing or misplaced", e.Seq)
		}
		if isBGKind(e.Kind) != (e.BG != nil) {
			return fmt.Errorf("entry %d: guarantee details are missing or misplaced", e.Seq)
		}
	}
	return nil
}

func isBGKind(k Kind) bool { return k == KindBG || k == KindBGExtend || k == KindBGClose }

// Project looks a project up by id.
func (r *Register) Project(id string) (Project, bool) {
	for _, p := range r.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

// Fold reduces a name to letters and digits in lower case, so "Room 1",
// "room-1" and "ROOM1" are one name.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Status of each entry after replay.
type entryState struct {
	supersededBy int
	withdrawnBy  int
}

// states works out, for every entry, whether a later one supersedes or
// withdraws it.
func (r *Register) states() map[int]entryState {
	out := map[int]entryState{}
	for _, e := range r.Entries {
		if e.Supersedes > 0 {
			st := out[e.Supersedes]
			st.supersededBy = e.Seq
			out[e.Supersedes] = st
		}
		if e.Kind == KindWithdraw && e.Target > 0 {
			st := out[e.Target]
			st.withdrawnBy = e.Seq
			out[e.Target] = st
		}
	}
	return out
}

// Effective is every entry still counted: not superseded, not withdrawn, and
// not itself a withdrawal. The order is the ledger's own.
func (r *Register) Effective(project string) []Entry {
	st := r.states()
	var out []Entry
	for _, e := range r.Entries {
		if e.Project != project || e.Kind == KindWithdraw {
			continue
		}
		s := st[e.Seq]
		if s.supersededBy == 0 && s.withdrawnBy == 0 {
			out = append(out, e)
		}
	}
	return out
}

// root follows a correction chain back to the first entry, which is the
// identity a guarantee keeps for life.
func (r *Register) root(seq int) int {
	for seq > 0 && seq <= len(r.Entries) && r.Entries[seq-1].Supersedes > 0 {
		seq = r.Entries[seq-1].Supersedes
	}
	return seq
}

// LedgerLine is an entry as the interface lists it, with what became of it.
type LedgerLine struct {
	Entry
	SupersededBy int  `json:"supersededBy,omitempty"`
	WithdrawnBy  int  `json:"withdrawnBy,omitempty"`
	Counted      bool `json:"counted"`
}

// Ledger is a project's full history, newest first, every entry included.
func (r *Register) Ledger(project string) []LedgerLine {
	st := r.states()
	out := []LedgerLine{}
	for i := len(r.Entries) - 1; i >= 0; i-- {
		e := r.Entries[i]
		if e.Project != project {
			continue
		}
		s := st[e.Seq]
		out = append(out, LedgerLine{Entry: e, SupersededBy: s.supersededBy, WithdrawnBy: s.withdrawnBy,
			Counted: e.Kind != KindWithdraw && s.supersededBy == 0 && s.withdrawnBy == 0})
	}
	return out
}

// sortedBills orders bills by their own date, then by entry number.
func sortedBills(entries []Entry) []Entry {
	var bills []Entry
	for _, e := range entries {
		if e.Kind == KindBill {
			bills = append(bills, e)
		}
	}
	sort.SliceStable(bills, func(i, j int) bool {
		if !bills[i].On.Equal(bills[j].On) {
			return bills[i].On.Before(bills[j].On)
		}
		return bills[i].Seq < bills[j].Seq
	})
	return bills
}
