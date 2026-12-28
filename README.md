# HoldBack — Retention, DLP & Bank-Guarantee Release Tracker

Part of **Open MSME**, a set of free, open-source tools for micro and small businesses in India and the
Philippines: <https://sreenivas-sadhu-prabhakara.github.io/openmsme/>

## What it does

- Records the **retention deducted on every bill**, per project, in an append-only ledger. Each bill is
  checked against your contract's rate and any cap, and a difference is flagged in money. A difference
  of up to one rupee or peso is labelled as probable rounding.
- Tracks the **DLP clock**: you record the completion date, and the DLP end is completion plus the DLP
  months, or a date the client stated. Each **release tranche** gets a falls-due date, a pay-by date and
  a status: not yet due, due, overdue, released, or **cannot be dated** when its trigger is not recorded.
- Holds **bank guarantees** (performance, retention-in-lieu, mobilisation advance, other): issue,
  expiry, claim period, extensions, and whether each was returned or invoked. It warns when a guarantee
  is expiring, expires before the cover is needed, has expired and is still not back, or has outlived
  its purpose and should come back.
- Produces a printable **release-claim statement** for each project, and a **chase list** across all
  projects, with rupee and peso totals kept apart.

## Who it's for

Contractors and sub-contractors with money retained across projects. Related Open MSME tools:
RAbill (MSME-044) builds the running-account bills that deduct retention, and SubLedger (MSME-302)
tracks the retention you hold back from your own sub-contractors.

## The rules it implements

The tool encodes **no statutory rate, threshold or deadline**. Every term comes from the user's own
contract and is typed in. It ships no default.

| Rule or figure | Where it is used | Source | Checked |
|---|---|---|---|
| Retention rate, cap, DLP months, tranche shares, payment period | every check and date | **the user's contract**, typed in | n/a |
| "Half on completion, half after the DLP" quick-fill (an example shape only, not a default) | the terms form | FIDIC Conditions of Contract for Construction, MDB Harmonised Edition (June 2010), General Conditions, Sub-Clause 14.9 *Payment of Retention Money*. Read in the JICA-hosted copy: <https://www.jica.go.jp/activities/schemes/finance_co/procedure/guideline/tender/ku57pq00000v0qfy-att/SBDW_GC.pdf> | 29 Dec 2026 |
| DLP end = completion + N months, same day of the month, clamped to the month's end | DLP clock | this tool's convention; a stated date overrides it | n/a |
| Tranche = share of all retention deducted; floor each share, remainder to the last | release schedule | this tool's convention | n/a |
| Rate check rounds half up to the minor unit; within 1 rupee or peso is labelled rounding | bill checks | this tool's convention | n/a |
| Look-ahead window, 30 days by default, editable | chase list, guarantee alerts | this tool's convention | n/a |

Government contract rules on retention (Indian CPWD/state works manuals, the Philippine procurement law
and its implementing rules) were deliberately **not** encoded. They differ by department and have
changed, and the user's contract is what governs them.

## Install and run

Go 1.25 or later, standard library only.

```sh
go build -o holdback-retention-dlp-bank-guarantee .
./holdback-retention-dlp-bank-guarantee                      # http://127.0.0.1:8080/
./holdback-retention-dlp-bank-guarantee -addr 127.0.0.1:8137 -data ~/holdback.json
go test ./...
```

The data is one JSON file (`-data`, by default `./holdback-retention-dlp-bank-guarantee-data.json`).
It is written with mode 0600, so **only your own user account (and an administrator) can read it**.
Writes are atomic. A damaged, empty or cut-off file is refused at start-up, never opened as an empty
ledger. The backup download is named by date only, with no project, client or bank name in it. The
tool listens on loopback, refuses requests whose Host is not a loopback name, refuses cross-origin
writes, and makes no outbound network call.

## Scope and accuracy: what it does NOT do

- It knows only what you enter. A missing bill is not counted, and a date typed wrongly stays wrong.
- It does not read or interpret your contract. Partial or section-wise taking-over, withholding for
  unremedied defects, and retention released against a guarantee all have to be entered by you as
  releases, dates or a stated DLP end.
- It does not work out interest or compensation for late release.
- The claim statement is **this tool's own working layout**, not a prescribed form. Check it against
  your contract and certified bills before sending.
- Append-only within the tool (corrections and withdrawals are new entries, and both stay visible),
  but there is **no hash chain**, so no tamper evidence is claimed. The JSON file can be edited by
  hand by anyone with access to it.
- One currency per project (INR or PHP). A guarantee is assumed to be in its project's currency.
- Same machine only. There is no sync between devices.
- Not legal advice.

## Licence

MIT. See `LICENSE`.
