package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/holdback-retention-dlp-bank-guarantee/internal/holdback"
)

// maxBodyBytes caps every request body; nothing the interface sends is large.
const maxBodyBytes = 1 << 20

// Server wires the local web interface and the JSON API over one Store. Every
// amount arrives as the text the person typed and is parsed here, by the one
// tested parser, never in the page.
type Server struct {
	store *Store
	ui    fs.FS
	mux   *http.ServeMux
	now   func() time.Time
}

// NewServer builds the router.
func NewServer(store *Store, ui fs.FS) *Server {
	s := &Server{store: store, ui: ui, mux: http.NewServeMux(), now: time.Now}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	// Only a loopback name may reach the ledger, so a page on another site
	// that rebinds its own domain to 127.0.0.1 cannot read it.
	host := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		host = h
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" && host != "[::1]" {
		writeError(w, http.StatusForbidden, errors.New("this tool answers only on its loopback address"))
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, errors.New("send JSON"))
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			writeError(w, http.StatusForbidden, errors.New("a write from another origin was refused"))
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /", http.FileServerFS(s.ui))
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("GET /api/project", s.handleProject)
	s.mux.HandleFunc("GET /api/chase", s.handleChase)
	s.mux.HandleFunc("GET /api/guarantees", s.handleGuarantees)
	s.mux.HandleFunc("GET /api/statement", s.handleStatement)
	s.mux.HandleFunc("GET /api/backup.json", s.handleBackup)
	s.mux.HandleFunc("POST /api/project", s.handleAddProject)
	s.mux.HandleFunc("PUT /api/project", s.handleRenameProject)
	s.mux.HandleFunc("POST /api/entry", s.handleAddEntry)
	s.mux.HandleFunc("PUT /api/settings", s.handleSettings)
}

func (s *Server) today() holdback.Date {
	n := s.now()
	return holdback.NewDate(n.Year(), n.Month(), n.Day())
}

// asOf is the date a view is worked out for: today unless one is asked for.
// "Today" is taken now, on every request, so a page left open overnight does
// not keep working from yesterday.
func (s *Server) asOf(r *http.Request) (holdback.Date, error) {
	d, err := holdback.ParseDate(r.URL.Query().Get("asOf"))
	if err != nil {
		return d, err
	}
	today := s.today()
	if d.Zero() {
		return today, nil
	}
	// Entries are not filtered by their dates, so a past "as of" would count
	// bills and releases that came later and print wrong held and due figures.
	if d.Before(today) {
		return d, fmt.Errorf("as of %s is before today (%s): only today or a later date can be shown, because bills and releases recorded since would still be counted", d, today)
	}
	return d, nil
}

// ---------- reads ----------

type option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"today":    s.today(),
		"dataFile": s.store.Path(),
		"purposes": []option{
			{holdback.PurposePerformance, holdback.PurposeLabel(holdback.PurposePerformance)},
			{holdback.PurposeRetention, holdback.PurposeLabel(holdback.PurposeRetention)},
			{holdback.PurposeMobilisation, holdback.PurposeLabel(holdback.PurposeMobilisation)},
			{holdback.PurposeOther, holdback.PurposeLabel(holdback.PurposeOther)},
		},
	}
	s.store.Read(func(reg *holdback.Register) {
		out["contractor"] = reg.Contractor
		out["alertDays"] = reg.AlertDays
		out["projects"] = append([]holdback.Project{}, reg.Projects...)
	})
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleProject(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	id := r.URL.Query().Get("id")
	var out map[string]any
	s.store.Read(func(reg *holdback.Register) {
		var pos holdback.Position
		var gs []holdback.Guarantee
		if pos, err = reg.Position(id, asOf); err != nil {
			return
		}
		if gs, err = reg.Guarantees(id, asOf); err != nil {
			return
		}
		out = map[string]any{"position": pos, "guarantees": gs, "ledger": reg.Ledger(id)}
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleChase(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out holdback.Chase
	s.store.Read(func(reg *holdback.Register) { out = reg.Chase(asOf) })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGuarantees(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out := []holdback.Guarantee{}
	s.store.Read(func(reg *holdback.Register) {
		for _, p := range reg.Projects {
			gs, _ := reg.Guarantees(p.ID, asOf)
			out = append(out, gs...)
		}
	})
	rank := map[string]int{holdback.LevelBad: 0, holdback.LevelWarn: 1, holdback.LevelOK: 2}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Closed != out[j].Closed {
			return !out[i].Closed
		}
		return rank[out[i].Level] < rank[out[j].Level]
	})
	writeJSON(w, http.StatusOK, map[string]any{"asOf": asOf, "guarantees": out})
}

func (s *Server) handleStatement(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.asOf(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var out holdback.Statement
	s.store.Read(func(reg *holdback.Register) { out, err = reg.Statement(r.URL.Query().Get("project"), asOf, s.today()) })
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"statement": out, "generatedAt": s.now().UTC().Format(time.RFC3339)})
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	var raw []byte
	var err error
	s.store.Read(func(reg *holdback.Register) { raw, err = json.MarshalIndent(reg, "", "  ") })
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// The file name carries the date only: no project, client or bank name.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="holdback-backup-%s.json"`, s.today()))
	_, _ = w.Write(append(raw, '\n'))
}

// ---------- writes ----------

type trancheIn struct {
	Share   string `json:"share"`
	Trigger string `json:"trigger"`
	On      string `json:"on"`
	Label   string `json:"label"`
}

type termsIn struct {
	Rate          string      `json:"rate"`
	Cap           string      `json:"cap"`
	ContractValue string      `json:"contractValue"`
	DLPMonths     string      `json:"dlpMonths"`
	PayDays       string      `json:"payDays"`
	ClauseRef     string      `json:"clauseRef"`
	Tranches      []trancheIn `json:"tranches"`
}

func (t termsIn) parse() (holdback.Terms, error) {
	var out holdback.Terms
	var err error
	if out.RateBP, err = holdback.ParsePercent(t.Rate); err != nil {
		return out, fmt.Errorf("retention rate: %w", err)
	}
	if strings.TrimSpace(t.Cap) != "" {
		if out.CapBP, err = holdback.ParsePercent(t.Cap); err != nil {
			return out, fmt.Errorf("cap: %w", err)
		}
	}
	if strings.TrimSpace(t.ContractValue) != "" {
		if out.ContractValue, err = holdback.ParseAmount(t.ContractValue); err != nil {
			return out, fmt.Errorf("contract value: %w", err)
		}
	}
	if out.DLPMonths, err = wholeNumber(t.DLPMonths, "DLP months"); err != nil {
		return out, err
	}
	if out.PayDays, err = wholeNumber(t.PayDays, "payment period"); err != nil {
		return out, err
	}
	out.ClauseRef = strings.TrimSpace(t.ClauseRef)
	for i, tr := range t.Tranches {
		share, err := holdback.ParsePercent(tr.Share)
		if err != nil {
			return out, fmt.Errorf("tranche %d share: %w", i+1, err)
		}
		on, err := holdback.ParseDate(tr.On)
		if err != nil {
			return out, fmt.Errorf("tranche %d: %w", i+1, err)
		}
		if tr.Trigger != holdback.TriggerDate {
			on = holdback.Date{} // a date left in a hidden field must not ride along
		}
		out.Tranches = append(out.Tranches, holdback.Tranche{ShareBP: share, Trigger: tr.Trigger, On: on, Label: strings.TrimSpace(tr.Label)})
	}
	return out, nil
}

func wholeNumber(raw, what string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a whole number", what, raw)
	}
	return n, nil
}

type projectIn struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Client      string  `json:"client"`
	ContractRef string  `json:"contractRef"`
	Currency    string  `json:"currency"`
	Terms       termsIn `json:"terms"`
}

func (s *Server) handleAddProject(w http.ResponseWriter, r *http.Request) {
	var in projectIn
	if !readJSON(w, r, &in) {
		return
	}
	terms, err := in.Terms.parse()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved holdback.Project
	err = s.store.Write(func(reg *holdback.Register) error {
		var err error
		saved, err = reg.AddProject(holdback.Project{Name: in.Name, Client: in.Client, ContractRef: in.ContractRef, Currency: holdback.Currency(in.Currency)}, terms, s.today(), s.now())
		return err
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleRenameProject(w http.ResponseWriter, r *http.Request) {
	var in projectIn
	if !readJSON(w, r, &in) {
		return
	}
	var saved holdback.Project
	err := s.store.Write(func(reg *holdback.Register) error {
		var err error
		saved, err = reg.RenameProject(in.ID, in.Name, in.Client, in.ContractRef)
		return err
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

type entryIn struct {
	Kind       string   `json:"kind"`
	Project    string   `json:"project"`
	Supersedes int      `json:"supersedes"`
	Target     int      `json:"target"`
	On         string   `json:"on"`
	Ref        string   `json:"ref"`
	Gross      string   `json:"gross"`
	Amount     string   `json:"amount"`
	Note       string   `json:"note"`
	Terms      *termsIn `json:"terms"`
	BG         *struct {
		Purpose     string `json:"purpose"`
		Bank        string `json:"bank"`
		Expires     string `json:"expires"`
		ClaimUntil  string `json:"claimUntil"`
		NeededUntil string `json:"neededUntil"`
		Outcome     string `json:"outcome"`
	} `json:"bg"`
}

func (in entryIn) parse() (holdback.Input, error) {
	out := holdback.Input{Kind: holdback.Kind(in.Kind), Project: in.Project, Supersedes: in.Supersedes, Target: in.Target, Ref: in.Ref, Note: in.Note}
	var err error
	if out.On, err = holdback.ParseDate(in.On); err != nil {
		return out, err
	}
	if strings.TrimSpace(in.Gross) != "" {
		if out.Gross, err = holdback.ParseAmount(in.Gross); err != nil {
			return out, fmt.Errorf("work value: %w", err)
		}
	}
	if strings.TrimSpace(in.Amount) != "" {
		if out.Amount, err = holdback.ParseAmount(in.Amount); err != nil {
			return out, fmt.Errorf("amount: %w", err)
		}
	}
	if in.Terms != nil {
		t, err := in.Terms.parse()
		if err != nil {
			return out, err
		}
		out.Terms = &t
	}
	if in.BG != nil {
		bg := holdback.BGDetail{Purpose: in.BG.Purpose, Bank: in.BG.Bank, Outcome: in.BG.Outcome}
		for _, f := range []struct {
			raw  string
			into *holdback.Date
		}{{in.BG.Expires, &bg.Expires}, {in.BG.ClaimUntil, &bg.ClaimUntil}, {in.BG.NeededUntil, &bg.NeededUntil}} {
			if *f.into, err = holdback.ParseDate(f.raw); err != nil {
				return out, err
			}
		}
		out.BG = &bg
	}
	return out, nil
}

func (s *Server) handleAddEntry(w http.ResponseWriter, r *http.Request) {
	var in entryIn
	if !readJSON(w, r, &in) {
		return
	}
	input, err := in.parse()
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved holdback.Entry
	err = s.store.Write(func(reg *holdback.Register) error {
		var err error
		saved, err = reg.Append(input, s.today(), s.now())
		return err
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		Address   string `json:"address"`
		AlertDays string `json:"alertDays"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	days, err := wholeNumber(in.AlertDays, "alert window")
	if err == nil && (days < 1 || days > 365) {
		err = errors.New("the alert window must be between 1 and 365 days")
	}
	if err == nil && (len(in.Name) > 300 || len(in.Address) > 600) {
		err = errors.New("a name or address is too long")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	err = s.store.Write(func(reg *holdback.Register) error {
		reg.Contractor = holdback.Contractor{Name: strings.TrimSpace(in.Name), Address: strings.TrimSpace(in.Address)}
		reg.AlertDays = days
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alertDays": days})
}

// ---------- helpers ----------

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("the request could not be read: %w", err))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
