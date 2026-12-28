package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/sreenivas-sadhu-prabhakara/holdback-retention-dlp-bank-guarantee/internal/holdback"
)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(store, fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html>")}})
	s.now = func() time.Time { return time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local) }
	return s, path
}

func call(t *testing.T, s *Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:20727"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

const projectBody = `{"name":"Ward 12 drain","client":"City Corp","currency":"INR","terms":{"rate":"5","dlpMonths":"12","payDays":"30","tranches":[{"share":"50","trigger":"completion"},{"share":"50","trigger":"dlp_end","on":"2030-01-01"}]}}`

func TestEndToEndThroughTheAPI(t *testing.T) {
	s, path := newTestServer(t)
	code, p := call(t, s, "POST", "/api/project", projectBody)
	if code != 200 {
		t.Fatalf("%d %v", code, p)
	}
	id := p["id"].(string)
	// Amounts are parsed on the server: a decimal comma is refused, not read as 15.
	code, out := call(t, s, "POST", "/api/entry", `{"kind":"bill","project":"`+id+`","ref":"RA-1","on":"2026-03-31","gross":"10,00,000","amount":"1,5"}`)
	if code != 400 || !strings.Contains(out["error"].(string), `"1,5"`) {
		t.Fatalf("%d %v", code, out)
	}
	if code, out = call(t, s, "POST", "/api/entry", `{"kind":"bill","project":"`+id+`","ref":"RA-1","on":"2026-03-31","gross":"10,00,000","amount":"50,000"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if code, out = call(t, s, "POST", "/api/entry", `{"kind":"completion","project":"`+id+`","on":"2026-06-30"}`); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	code, out = call(t, s, "GET", "/api/statement?project="+id, "")
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	pos := out["statement"].(map[string]any)["position"].(map[string]any)
	if pos["claimableNow"].(float64) != 2500000 || pos["notYetDue"].(float64) != 2500000 {
		t.Fatalf("claimable %v not yet due %v", pos["claimableNow"], pos["notYetDue"])
	}
	// The hidden date on a DLP-end tranche did not ride along.
	if tr := pos["terms"].(map[string]any)["tranches"].([]any)[1].(map[string]any); tr["on"] != "" {
		t.Fatalf("tranche date leaked: %v", tr)
	}
	// It is on disk, and reopens with the same figures.
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	var held int64
	store.Read(func(r *holdback.Register) {
		x, _ := r.Position(id, holdback.MustParseDate("2026-12-29"))
		held = x.Held
	})
	if held != 5000000 {
		t.Fatalf("reopened held %d", held)
	}
}

func TestForeignHostAndOriginRefused(t *testing.T) {
	s, _ := newTestServer(t)
	req := httptest.NewRequest("GET", "http://evil.example:20727/api/state", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a rebinding host got %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "http://127.0.0.1:20727/api/project", strings.NewReader(projectBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a cross-origin write got %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "http://127.0.0.1:20727/api/project", strings.NewReader(projectBody))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("a form-style write got %d", rec.Code)
	}
}

func TestBadAsOfAndUnknownProject(t *testing.T) {
	s, _ := newTestServer(t)
	if code, _ := call(t, s, "GET", "/api/chase?asOf=2026-02-30", ""); code != 400 {
		t.Fatalf("an impossible date got %d", code)
	}
	if code, _ := call(t, s, "GET", "/api/project?id=p9", ""); code != 404 {
		t.Fatalf("an unknown project got %d", code)
	}
	if code, _ := call(t, s, "POST", "/api/entry", `{"kind":"bill","project":"p9","ref":"1","on":"2026-01-01","gross":"1","amount":"0"}`); code != 400 {
		t.Fatalf("an entry on an unknown project got %d", code)
	}
}

// Review: a past "as of" counted a release made after that date, so a claim
// dated 15 July said ₹0 was due when ₹25,000 was. A future one printed as a
// letter ready to send, calling money overdue that is not due yet.
func TestAsOfPastRefusedAndFutureStatementIsDraft(t *testing.T) {
	s, _ := newTestServer(t)
	_, p := call(t, s, "POST", "/api/project", projectBody)
	id := p["id"].(string)
	for _, body := range []string{
		`{"kind":"bill","project":"` + id + `","ref":"RA-1","on":"2026-03-31","gross":"10,00,000","amount":"50,000"}`,
		`{"kind":"completion","project":"` + id + `","on":"2026-06-30"}`,
		`{"kind":"release","project":"` + id + `","on":"2026-08-01","amount":"25,000"}`,
	} {
		if code, out := call(t, s, "POST", "/api/entry", body); code != 200 {
			t.Fatalf("%d %v", code, out)
		}
	}
	for _, path := range []string{"/api/statement?project=" + id + "&asOf=2026-07-15", "/api/chase?asOf=2026-12-28", "/api/project?id=" + id + "&asOf=2025-01-01", "/api/guarantees?asOf=2026-01-01"} {
		if code, out := call(t, s, "GET", path, ""); code != 400 || !strings.Contains(out["error"].(string), "before today") {
			t.Errorf("%s: %d %v", path, code, out)
		}
	}
	ready := func(path string) (bool, string) {
		code, out := call(t, s, "GET", path, "")
		if code != 200 {
			t.Fatalf("%s: %d %v", path, code, out)
		}
		st := out["statement"].(map[string]any)
		ws, _ := json.Marshal(st["position"].(map[string]any)["warnings"])
		return st["ready"].(bool), string(ws)
	}
	if ok, ws := ready("/api/statement?project=" + id); !ok {
		t.Fatalf("today's statement is a draft: %s", ws)
	}
	if ok, ws := ready("/api/statement?project=" + id + "&asOf=2026-12-29"); !ok {
		t.Fatalf("a statement as of today is a draft: %s", ws)
	}
	if ok, ws := ready("/api/statement?project=" + id + "&asOf=2027-08-15"); ok || !strings.Contains(ws, "after today") {
		t.Fatalf("a look-ahead statement is ready to send: %v %s", ok, ws)
	}
}

func TestBackupFileNameCarriesNoIdentifiers(t *testing.T) {
	s, _ := newTestServer(t)
	call(t, s, "POST", "/api/project", projectBody)
	req := httptest.NewRequest("GET", "http://127.0.0.1:20727/api/backup.json", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	cd := rec.Header().Get("Content-Disposition")
	if cd != `attachment; filename="holdback-backup-2026-12-29.json"` || !strings.Contains(rec.Body.String(), "Ward 12 drain") {
		t.Fatalf("%q", cd)
	}
}

// Trap 23: a damaged file never opens as an empty ledger.
func TestDamagedFilesRefused(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"empty.json":   "",
		"cut.json":     `{"projects":[{"id":"p1","name":"A","client":"B","currency":"INR"}],"entries":[{"seq":1,`,
		"rubbish.json": "not json",
		"orphan.json":  `{"projects":[],"entries":[{"seq":1,"project":"p1","kind":"bill"}]}`,
		"null.json":    "null",
		"object.json":  "{}",
		"nolists.json": `{"alertDays":30,"projects":null,"entries":null}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s opened (err %v)", name, err)
		}
	}
}

// Memory changes only after the file is saved.
func TestFailedWriteChangesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s, err := OpenStore(filepath.Join(dir, "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	name := func() (n string) { s.Read(func(r *holdback.Register) { n = r.Contractor.Name }); return }
	rename := func(to string, fail error) error {
		return s.Write(func(r *holdback.Register) error { r.Contractor.Name = to; return fail })
	}
	if err := rename("Good", nil); err != nil {
		t.Fatal(err)
	}
	if err := rename("Rejected", errors.New("no")); err == nil || name() != "Good" {
		t.Fatalf("a rejected edit left %q in memory", name())
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rename("Unsaved", nil); err == nil || name() != "Good" {
		t.Fatalf("a failed save left %q in memory", name())
	}
}

func TestDataFileIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.json")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(func(r *holdback.Register) error { r.Contractor.Name = "X"; return nil }); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v", info.Mode().Perm(), err)
	}
}
