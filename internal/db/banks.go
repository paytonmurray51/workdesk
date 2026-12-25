package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/paytonmurray51/workdesk/internal/finance"
	"github.com/paytonmurray51/workdesk/internal/plaid"
)

// Bank connections for the Finance board. Tokens are stored encrypted and never leave the
// server. Nothing here is logged.

// FinanceItem is one linked bank. Token and ItemID are left out of JSON on purpose.
type FinanceItem struct {
	ID             int64            `json:"id"`
	Env            string           `json:"env"`
	ItemID         string           `json:"-"`
	Token          []byte           `json:"-"`
	Cursor         string           `json:"-"`
	Institution    string           `json:"institution"`
	ErrorCode      string           `json:"error_code"`
	ConsentExpires string           `json:"consent_expires"`
	TriedAt        string           `json:"tried_at"`
	SyncedAt       string           `json:"synced_at"`
	CreatedAt      string           `json:"created_at"`
	Accounts       []FinanceAccount `json:"accounts"`
}

type FinanceAccount struct {
	ID   int64  `json:"id"`
	Item int64  `json:"-"`
	Name string `json:"name"`
	Mask string `json:"mask"`
	Type string `json:"type"`
	Role string `json:"role"`
}

// FinanceTxn is a bank transaction with what it was matched to.
type FinanceTxn struct {
	ID       int64  `json:"id"`
	Date     string `json:"date"`
	Name     string `json:"name"`
	Merchant string `json:"merchant"`
	Cents    int64  `json:"cents"` // positive is money out
	Pending  bool   `json:"pending"`
	Account  string `json:"account"` // the bank's name for it
	Role     string `json:"role"`
	Decided  bool   `json:"decided"`
	Kind     string `json:"kind"` // of the entry it became, empty when none
	Ref      string `json:"ref"`
}

func financeAccounts(ctx context.Context, q querier, boardID int64) ([]FinanceAccount, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, item, name, mask, type, role FROM finance_accounts WHERE board_id = ? ORDER BY id`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FinanceAccount{}
	for rows.Next() {
		var a FinanceAccount
		if err := rows.Scan(&a.ID, &a.Item, &a.Name, &a.Mask, &a.Type, &a.Role); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// FinanceItems lists a board's linked banks, and how many production connections were ever
// made, including unlinked ones.
func (s *Store) FinanceItems(ctx context.Context, boardID int64) (items []FinanceItem, used int, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	accounts, err := financeAccounts(ctx, tx, boardID)
	if err != nil {
		return nil, 0, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM finance_items WHERE board_id = ? AND env = 'production'`, boardID).Scan(&used); err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, env, item_id, token, cursor, institution, error_code, consent_expires, tried_at, synced_at, created_at
		FROM finance_items WHERE board_id = ? AND removed_at = '' ORDER BY id`, boardID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items = []FinanceItem{}
	for rows.Next() {
		i := FinanceItem{Accounts: []FinanceAccount{}}
		if err := rows.Scan(&i.ID, &i.Env, &i.ItemID, &i.Token, &i.Cursor, &i.Institution, &i.ErrorCode, &i.ConsentExpires,
			&i.TriedAt, &i.SyncedAt, &i.CreatedAt); err != nil {
			return nil, 0, err
		}
		for _, a := range accounts {
			if a.Item == i.ID {
				i.Accounts = append(i.Accounts, a)
			}
		}
		items = append(items, i)
	}
	return items, used, rows.Err()
}

// AddFinanceItem stores a newly linked bank. Finishing the same link twice keeps one bank.
func (s *Store) AddFinanceItem(ctx context.Context, boardID int64, env, itemID, institution string, sealed []byte) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `INSERT INTO finance_items (board_id, env, item_id, institution, token, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id) DO UPDATE SET token = excluded.token, error_code = '', removed_at = '' RETURNING id`, boardID, env, itemID, institution, sealed, now().Format(timeFmt)).Scan(&id)
	return id, err
}

// FailFinanceSync records why a sync didn't work. code is one of Plaid's error codes.
func (s *Store) FailFinanceSync(ctx context.Context, item int64, code string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE finance_items SET error_code = ?, tried_at = ? WHERE id = ?`, code, now().Format(timeFmt), item)
	return err
}

// SaveFinanceSync stores everything one sync fetched, in one transaction: balances, new
// and changed transactions, and the cursor to continue from. Saving the same data twice
// changes nothing.
func (s *Store) SaveFinanceSync(ctx context.Context, boardID, item int64, d *plaid.Data, today string) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		ts := now().Format(timeFmt)
		res, err := tx.ExecContext(ctx, `UPDATE finance_items SET cursor = ?, institution = coalesce(nullif(?, ''), institution),
			consent_expires = ?, error_code = '', tried_at = ?, synced_at = ? WHERE id = ? AND board_id = ? AND removed_at = ''`,
			d.Cursor, d.Institution, d.ConsentExpires, ts, ts, item, boardID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound // unlinked while syncing
		}
		for _, a := range d.Accounts {
			if a.Current == nil && a.Available == nil {
				// Keep the last known balance and its date.
				_, err = tx.ExecContext(ctx, `INSERT INTO finance_accounts (board_id, item, account_id, name, mask, type, subtype)
					VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(account_id) DO UPDATE SET name = excluded.name, mask = excluded.mask`,
					boardID, item, a.ID, a.Name, a.Mask, a.Type, a.Subtype)
			} else {
				_, err = tx.ExecContext(ctx, `
					INSERT INTO finance_accounts (board_id, item, account_id, name, mask, type, subtype, current, available, as_of, paid_off_on)
					VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, CASE WHEN coalesce(?8, ?9) > 0 THEN '' ELSE ?10 END)
					ON CONFLICT(account_id) DO UPDATE SET name = excluded.name, mask = excluded.mask, type = excluded.type,
						subtype = excluded.subtype, current = excluded.current, available = excluded.available, as_of = excluded.as_of,
						paid_off_on = CASE WHEN excluded.paid_off_on = '' THEN ''
							ELSE coalesce(nullif(paid_off_on, ''), excluded.paid_off_on) END`,
					boardID, item, a.ID, a.Name, a.Mask, a.Type, a.Subtype, a.Current, a.Available, today)
			}
			if err != nil {
				return err
			}
		}
		for i := range d.Changed {
			if err := putTxn(ctx, tx, boardID, p, item, &d.Changed[i]); err != nil {
				return err
			}
		}
		for _, id := range d.Removed {
			var row int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM finance_transactions WHERE plaid_id = ? AND board_id = ?`, id, boardID).Scan(&row)
			if errors.Is(err, sql.ErrNoRows) {
				continue // a pending charge that posted: its row already has the new id
			}
			if err != nil {
				return err
			}
			if err := detach(ctx, tx, boardID, row); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM finance_transactions WHERE id = ?`, row); err != nil {
				return err
			}
		}
		return settleTxns(ctx, tx, boardID, p, today)
	})
}

// putTxn adds or updates one transaction. A charge that posted takes over the row of the
// pending one, so it keeps its match.
func putTxn(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, item int64, t *plaid.Transaction) error {
	if !finance.ValidDate(t.Date) {
		return nil
	}
	var row int64
	var entry sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT id, entry FROM finance_transactions
		WHERE board_id = ? AND plaid_id IN (?, ?) ORDER BY plaid_id = ? DESC LIMIT 1`,
		boardID, t.ID, t.PendingID, t.ID).Scan(&row, &entry)
	if errors.Is(err, sql.ErrNoRows) {
		var account int64
		var role string
		err := tx.QueryRowContext(ctx, `SELECT id, role FROM finance_accounts WHERE account_id = ? AND item = ?`, t.AccountID, item).Scan(&account, &role)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // an account that isn't shared
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO finance_transactions (board_id, account, plaid_id, date, name, merchant, cents, pending)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, boardID, account, t.ID, t.Date, t.Name, t.Merchant, t.Cents, t.Pending); err != nil {
			return err
		}
		if role != "" && role != finance.AccountBills {
			return arrived(ctx, tx, boardID, p, role, t.Cents, t.Date)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE finance_transactions SET plaid_id = ?, date = ?, name = ?, merchant = ?, cents = ?, pending = ? WHERE id = ?`,
		t.ID, t.Date, t.Name, t.Merchant, t.Cents, t.Pending, row); err != nil {
		return err
	}
	if entry.Valid {
		return retally(ctx, tx, boardID, p, row, entry.Int64)
	}
	return nil
}

// arrived stops waiting for the far side of a hand-made transfer, such as an extra payment
// showing up on the card.
func arrived(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, role string, cents int64, date string) error {
	debt := false
	for _, d := range p.Debts {
		debt = debt || d.ID == role
	}
	op := ">"
	if cents > 0 { // money left this account
		if op = "<"; debt {
			return nil // a purchase
		}
	} else if debt {
		op = "<" // a payment lowers what's owed
	}
	path := `$."` + role + `"`
	_, err := tx.ExecContext(ctx, `UPDATE finance_entries SET awaiting = json_remove(awaiting, ?1) WHERE id = (
		SELECT id FROM finance_entries WHERE board_id = ?2 AND cents = ?3 AND json_extract(awaiting, ?1) `+op+` 0
			AND abs(julianday(date) - julianday(?4)) <= 10 ORDER BY id LIMIT 1)`, path, boardID, max(cents, -cents), date)
	return err
}

// retally makes an entry agree with its transaction's amount and date.
func retally(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, row, entry int64) error {
	var e finance.Entry
	var effects, date string
	var cents int64
	err := tx.QueryRowContext(ctx, `SELECT e.kind, e.ref, e.occ, e.name, e.cents, e.planned_cents, e.effects, e.auto, t.cents, t.date
		FROM finance_entries e JOIN finance_transactions t ON t.id = ? WHERE e.id = ?`, row, entry).
		Scan(&e.Kind, &e.Ref, &e.Occ, &e.Name, &e.Cents, &e.Planned, &effects, &e.Auto, &cents, &date)
	if err != nil {
		return err
	}
	in := e.Kind == finance.EntryPaycheck || e.Kind == finance.EntryRent || e.Kind == finance.EntryDeposit
	if in != (cents < 0) && cents != 0 {
		return detach(ctx, tx, boardID, row) // it changed direction, so it was something else
	}
	cents = max(cents, -cents)
	if e.Cents == cents || effects == "{}" {
		_, err := tx.ExecContext(ctx, `UPDATE finance_entries SET cents = ?, date = ? WHERE id = ?`, cents, date, entry)
		return err
	}
	if err := undoEntry(ctx, tx, boardID, entry); err != nil {
		return err
	}
	e.Cents, e.Date = cents, date
	id, err := addEntry(ctx, tx, boardID, p, &e, true, true, entry)
	if errors.As(err, &FinanceError{}) {
		return nil // no longer in the plan; settling matches the transaction again
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE finance_transactions SET entry = ? WHERE id = ?`, id, row)
	return err
}

// detach separates a transaction from its entry. An entry the match made is undone; one
// made by hand stays.
func detach(ctx context.Context, tx *sql.Tx, boardID, row int64) error {
	var entry sql.NullInt64
	var auto bool
	err := tx.QueryRowContext(ctx, `SELECT t.entry, coalesce(e.auto, 0) FROM finance_transactions t
		LEFT JOIN finance_entries e ON e.id = t.entry WHERE t.id = ? AND t.board_id = ?`, row, boardID).Scan(&entry, &auto)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || !entry.Valid {
		return err
	}
	if auto {
		return undoEntry(ctx, tx, boardID, entry.Int64) // the foreign key clears t.entry
	}
	_, err = tx.ExecContext(ctx, `UPDATE finance_transactions SET entry = NULL WHERE id = ?`, row)
	return err
}

// record links a transaction to its match, creating the entry when there isn't one.
func record(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, row int64, m *finance.Matched) error {
	id := m.EntryID
	if id == 0 {
		var err error
		if id, err = addEntry(ctx, tx, boardID, p, &m.Entry, true, true, 0); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE finance_transactions SET entry = ? WHERE id = ?`, id, row); err != nil {
		return err
	}
	if m.EntryID == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE finance_entries SET awaiting = json_remove(awaiting, '$.bills') WHERE id = ?`, id); err != nil {
		return err
	}
	return retally(ctx, tx, boardID, p, row, id)
}

type openTxn struct {
	finance.Txn
	entry int64
}

const txnLabel = `coalesce(nullif(t.merchant, ''), t.name)`

// settleTxns matches Bills transactions that have no match yet, and tries again on the
// ones that were unplanned. What a person decided is never changed.
func settleTxns(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, today string) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.date, t.name || ' ' || t.merchant, `+txnLabel+`, t.cents, coalesce(t.entry, 0)
		FROM finance_transactions t JOIN finance_accounts a ON a.id = t.account
		LEFT JOIN finance_entries e ON e.id = t.entry
		WHERE t.board_id = ? AND a.role = 'bills' AND t.date >= ? AND t.decided = 0 AND t.cents <> 0
			AND (e.id IS NULL OR e.auto = 1 AND e.kind IN ('charge', 'deposit'))
		ORDER BY t.date, t.id`, boardID, p.Start)
	if err != nil {
		return err
	}
	defer rows.Close()
	var open []openTxn
	for rows.Next() {
		var t openTxn
		if err := rows.Scan(&t.ID, &t.Date, &t.Name, &t.Label, &t.Cents, &t.entry); err != nil {
			return err
		}
		open = append(open, t)
	}
	if err := rows.Err(); err != nil || len(open) == 0 {
		return err
	}
	rows.Close()
	var in *finance.Input
	for _, t := range open {
		if in == nil {
			if in, err = financeInput(ctx, tx, boardID, p, today); err != nil {
				return err
			}
		}
		m := finance.Match(*in, t.Txn)
		planned := m.EntryID != 0 || m.Entry.Kind != finance.EntryCharge && m.Entry.Kind != finance.EntryDeposit
		if t.entry != 0 {
			if !planned {
				continue
			}
			if err := detach(ctx, tx, boardID, t.ID); err != nil {
				return err
			}
		}
		if err := record(ctx, tx, boardID, p, t.ID, &m); err != nil {
			return err
		}
		in = nil // balances and entries changed
	}
	return nil
}

func financeInput(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, today string) (*finance.Input, error) {
	in := &finance.Input{Plan: *p, Today: today}
	var err error
	if in.Balances, err = financeBalances(ctx, tx, boardID); err != nil {
		return nil, err
	}
	in.Entries, err = financeEntries(ctx, tx, boardID)
	return in, err
}

// MatchFinanceTxn records what a person says a Bills transaction was. Kind "ignore" keeps
// it off the board, and "charge" means it's a one-off. With remember, transactions whose
// bank name contains that text are matched the same way from now on.
func (s *Store) MatchFinanceTxn(ctx context.Context, boardID, row int64, kind, ref, remember, today string) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		var t finance.Txn
		err := tx.QueryRowContext(ctx, `SELECT t.id, t.date, t.name || ' ' || t.merchant, `+txnLabel+`, t.cents
			FROM finance_transactions t JOIN finance_accounts a ON a.id = t.account
			WHERE t.id = ? AND t.board_id = ? AND a.role = 'bills'`, row, boardID).Scan(&t.ID, &t.Date, &t.Name, &t.Label, &t.Cents)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := detach(ctx, tx, boardID, row); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE finance_transactions SET decided = 1 WHERE id = ?`, row); err != nil {
			return err
		}
		if remember != "" {
			k, r := kind, ref
			for _, d := range p.Debts {
				if kind == finance.EntryExtra && d.ID == ref {
					k, r = finance.EntryBill, d.BillID
				}
			}
			if !p.SetMatch(k, r, remember) {
				return FinanceError{errors.New("that item can't remember a bank name")}
			}
			next, err := finance.Prepare(*p, p, today)
			if err != nil {
				return FinanceError{err}
			}
			*p = next
			if err := putPlan(ctx, tx, boardID, p); err != nil {
				return err
			}
		}
		if kind != "ignore" {
			in, err := financeInput(ctx, tx, boardID, p, today)
			if err != nil {
				return err
			}
			m, err := finance.MatchTo(*in, t, kind, ref)
			if err != nil {
				return FinanceError{err}
			}
			if err := record(ctx, tx, boardID, p, row, &m); err != nil {
				return err
			}
		}
		return settleTxns(ctx, tx, boardID, p, today)
	})
}

// SetFinanceRole picks which plan account a bank account feeds; empty for none.
func (s *Store) SetFinanceRole(ctx context.Context, boardID, account int64, role, today string) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		var old, typ string
		err := tx.QueryRowContext(ctx, `SELECT role, type FROM finance_accounts WHERE id = ? AND board_id = ?`, account, boardID).Scan(&old, &typ)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || old == role {
			return err
		}
		if role != "" {
			if !p.HasAccount(role) {
				return FinanceError{errors.New("that account isn't in the plan")}
			}
			debt := false
			for _, d := range p.Debts {
				debt = debt || d.ID == role
			}
			if debt != (typ == "credit" || typ == "loan") {
				return FinanceError{errors.New("a card or loan can only feed a debt, and a bank account can't")}
			}
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM finance_accounts WHERE board_id = ? AND role = ?`, boardID, role).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return FinanceError{errors.New("another bank account already feeds that; change it first")}
			}
		}
		if old == finance.AccountBills {
			if err := detachAll(ctx, tx, boardID, `account = ?`, account); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE finance_transactions SET decided = 0 WHERE account = ?`, account); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE finance_accounts SET role = ? WHERE id = ?`, role, account); err != nil {
			return err
		}
		return settleTxns(ctx, tx, boardID, p, today)
	})
}

func detachAll(ctx context.Context, tx *sql.Tx, boardID int64, where string, arg any) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM finance_transactions WHERE entry IS NOT NULL AND `+where+` ORDER BY id DESC`, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, id := range ids {
		if err := detach(ctx, tx, boardID, id); err != nil {
			return err
		}
	}
	return nil
}

// UnlinkFinanceItem erases a bank's token, accounts and transactions. A real bank leaves
// its last balances and what was matched behind, as if entered by hand; a sandbox bank
// leaves nothing.
func (s *Store) UnlinkFinanceItem(ctx context.Context, boardID, item int64) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		var env string
		err := tx.QueryRowContext(ctx, `SELECT env FROM finance_items WHERE id = ? AND board_id = ? AND removed_at = ''`, item, boardID).Scan(&env)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if env == "production" {
			bal, err := financeBalances(ctx, tx, boardID)
			if err != nil {
				return err
			}
			accounts, err := financeAccounts(ctx, tx, boardID)
			if err != nil {
				return err
			}
			var last int64
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM finance_entries WHERE board_id = ?`, boardID).Scan(&last); err != nil {
				return err
			}
			for _, a := range accounts {
				if b := bal[a.Role]; a.Item == item && a.Role != "" && b.Bank != "" {
					if err := putBalance(ctx, tx, boardID, a.Role, b, b.AsOf, &last); err != nil {
						return err
					}
				}
			}
		} else if err := detachAll(ctx, tx, boardID, `account IN (SELECT id FROM finance_accounts WHERE item = ?)`, item); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM finance_accounts WHERE item = ?`, item); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE finance_items SET token = NULL, cursor = '', error_code = '', removed_at = ? WHERE id = ?`,
			now().Format(timeFmt), item)
		return err
	})
}

// FinanceTxns lists bank transactions between two dates, newest first.
func (s *Store) FinanceTxns(ctx context.Context, boardID int64, from, to string, limit int) ([]FinanceTxn, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT t.id, t.date, t.name, t.merchant, t.cents, t.pending, a.name, a.role, t.decided, coalesce(e.kind, ''), coalesce(e.ref, '')
		FROM finance_transactions t JOIN finance_accounts a ON a.id = t.account LEFT JOIN finance_entries e ON e.id = t.entry
		WHERE t.board_id = ? AND t.date BETWEEN ? AND ? ORDER BY t.date DESC, t.id DESC LIMIT ?`, boardID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FinanceTxn{}
	for rows.Next() {
		var t FinanceTxn
		if err := rows.Scan(&t.ID, &t.Date, &t.Name, &t.Merchant, &t.Cents, &t.Pending, &t.Account, &t.Role, &t.Decided, &t.Kind, &t.Ref); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
