-- The Finance board: a plan, current balances, and a record of what actually happened.
-- All money is integer cents. Existing tokens and connections list their boards by id, so
-- none of them gains access to this one.
ALTER TABLE boards ADD COLUMN kind TEXT NOT NULL DEFAULT 'standard';

INSERT INTO boards (name, color, timezone, has_schedule, position, kind)
  VALUES ('Finance', '#a8893a', 'America/Chicago', 0, 3, 'finance');

-- The plan is one JSON document (see internal/finance.Plan). version stops two editors
-- from overwriting each other.
CREATE TABLE finance_plans (
  board_id   INTEGER PRIMARY KEY REFERENCES boards(id) ON DELETE CASCADE,
  plan       TEXT NOT NULL,
  version    INTEGER NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

-- account is 'bills', 'emergency', 'irregular', or a debt or fund id from the plan.
-- set_after is the newest entry when the balance was typed in: undoing that entry or an
-- older one must not change a balance that was entered later.
CREATE TABLE finance_balances (
  board_id    INTEGER NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  account     TEXT NOT NULL,
  cents       INTEGER NOT NULL,
  as_of       TEXT NOT NULL DEFAULT '',
  paid_off_on TEXT NOT NULL DEFAULT '',
  set_after   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (board_id, account)
);

-- effects holds how the entry changed each balance, so it can be undone.
CREATE TABLE finance_entries (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id      INTEGER NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  kind          TEXT NOT NULL,
  ref           TEXT NOT NULL DEFAULT '',
  occ           TEXT NOT NULL DEFAULT '',
  name          TEXT NOT NULL DEFAULT '',
  date          TEXT NOT NULL,
  cents         INTEGER NOT NULL,
  planned_cents INTEGER NOT NULL DEFAULT 0,
  effects       TEXT NOT NULL DEFAULT '{}',
  created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
CREATE INDEX finance_entries_date ON finance_entries (board_id, date);
-- A bill, paycheck, rent or transfer can be recorded once per occurrence.
CREATE UNIQUE INDEX finance_entries_once ON finance_entries (board_id, kind, ref, occ)
  WHERE kind IN ('paycheck', 'rent', 'bill', 'transfer');
