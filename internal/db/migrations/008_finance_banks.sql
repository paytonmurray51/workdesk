-- Read-only bank connections (Plaid) for the Finance board.
-- token is the access token, encrypted with WORKDESK_FINANCE_KEY. Unlinking erases it but
-- keeps the row, because Plaid's trial counts connections that were removed.
CREATE TABLE finance_items (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id        INTEGER NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  env             TEXT NOT NULL,
  item_id         TEXT NOT NULL UNIQUE,
  institution     TEXT NOT NULL DEFAULT '',
  token           BLOB,
  cursor          TEXT NOT NULL DEFAULT '',
  error_code      TEXT NOT NULL DEFAULT '',
  consent_expires TEXT NOT NULL DEFAULT '',
  tried_at        TEXT NOT NULL DEFAULT '',
  synced_at       TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  removed_at      TEXT NOT NULL DEFAULT ''
);

-- role is the plan account this bank account feeds ('bills', a debt id...), or empty.
CREATE TABLE finance_accounts (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id    INTEGER NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  item        INTEGER NOT NULL REFERENCES finance_items(id) ON DELETE CASCADE,
  account_id  TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL,
  mask        TEXT NOT NULL DEFAULT '',
  type        TEXT NOT NULL DEFAULT '',
  subtype     TEXT NOT NULL DEFAULT '',
  role        TEXT NOT NULL DEFAULT '',
  current     INTEGER,
  available   INTEGER,
  as_of       TEXT NOT NULL DEFAULT '',
  paid_off_on TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX finance_accounts_role ON finance_accounts (board_id, role) WHERE role <> '';

-- cents is positive for money out. decided means a person chose the match (or to ignore
-- the transaction), so it's never matched again automatically.
CREATE TABLE finance_transactions (
  id       INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id INTEGER NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
  account  INTEGER NOT NULL REFERENCES finance_accounts(id) ON DELETE CASCADE,
  plaid_id TEXT NOT NULL UNIQUE,
  date     TEXT NOT NULL,
  name     TEXT NOT NULL,
  merchant TEXT NOT NULL DEFAULT '',
  cents    INTEGER NOT NULL,
  pending  INTEGER NOT NULL DEFAULT 0,
  entry    INTEGER REFERENCES finance_entries(id) ON DELETE SET NULL,
  decided  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX finance_transactions_date ON finance_transactions (board_id, date);
CREATE UNIQUE INDEX finance_transactions_entry ON finance_transactions (entry) WHERE entry IS NOT NULL;

-- auto entries were made from a transaction. awaiting holds what a hand-made entry changed
-- on linked accounts ({"bills": -5000}) until the bank shows it.
ALTER TABLE finance_entries ADD COLUMN auto INTEGER NOT NULL DEFAULT 0;
ALTER TABLE finance_entries ADD COLUMN awaiting TEXT NOT NULL DEFAULT '{}';
