package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/paytonmurray51/workdesk/internal/finance"
)

// Finance board storage. The money rules live in internal/finance; this only loads and
// saves. Never log amounts, names or entries from here.

// FinanceState is a board's plan with its balances and entries. Version is 0 and Plan is
// the empty default until the first save.
type FinanceState struct {
	Plan     finance.Plan
	Version  int64
	Balances map[string]finance.Balance
	Entries  []finance.Entry
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func financePlan(ctx context.Context, q querier, boardID int64) (finance.Plan, int64, error) {
	var raw string
	var version int64
	err := q.QueryRowContext(ctx, `SELECT plan, version FROM finance_plans WHERE board_id = ?`, boardID).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return finance.Default(), 0, nil
	}
	if err != nil {
		return finance.Plan{}, 0, err
	}
	var p finance.Plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return finance.Plan{}, 0, errors.New("stored finance plan is not valid JSON")
	}
	return p, version, nil
}

// financeBalances returns every balance. A linked bank account's balance replaces the
// hand-entered one, which stays stored. What was marked done by hand in the last week
// still counts against it until the bank shows it.
func financeBalances(ctx context.Context, q querier, boardID int64) (map[string]finance.Balance, error) {
	out, err := handBalances(ctx, q, boardID)
	if err != nil {
		return nil, err
	}
	// Accounts that hold money use the available balance, which already leaves out pending
	// charges. On a card, available is unused credit, so debts use what's owed.
	rows, err := q.QueryContext(ctx, `
		SELECT a.role, CASE WHEN a.type = 'depository' THEN coalesce(a.available, a.current) ELSE coalesce(a.current, a.available) END,
			a.type = 'depository' AND a.available IS NOT NULL,
			a.type IN ('credit', 'loan'), a.as_of, a.paid_off_on, coalesce(nullif(i.institution, ''), 'Bank')
		FROM finance_accounts a JOIN finance_items i ON i.id = a.item
		WHERE a.board_id = ? AND a.role <> '' AND coalesce(a.available, a.current) IS NOT NULL`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owed := map[string]bool{}
	linked := false
	for rows.Next() {
		var id string
		var debt bool
		var b finance.Balance
		if err := rows.Scan(&id, &b.Cents, &b.Available, &debt, &b.AsOf, &b.PaidOffOn, &b.Bank); err != nil {
			return nil, err
		}
		out[id], owed[id], linked = b, debt, true
	}
	if err := rows.Err(); err != nil || !linked {
		return out, err
	}
	rows.Close()
	rows, err = q.QueryContext(ctx, `SELECT awaiting FROM finance_entries WHERE board_id = ? AND awaiting <> '{}' AND created_at > ?`,
		boardID, now().Add(-awaitingFor).Format(timeFmt))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		for id, by := range changes(raw) {
			if b := out[id]; b.Bank != "" {
				b.Awaiting += by
				b.Cents += by
				out[id] = b
			}
		}
	}
	for id := range owed {
		b := out[id]
		if owed[id] {
			b.Cents = max(b.Cents, 0) // a card in credit owes nothing
		}
		if b.Cents > 0 {
			b.PaidOffOn = ""
		} else if b.PaidOffOn == "" {
			b.PaidOffOn = b.AsOf // paid by hand, not at the bank yet
		}
		out[id] = b
	}
	return out, rows.Err()
}

// awaitingFor is how long a hand-marked item may take to show at the bank. After that the
// bank's balance is taken as it is.
const awaitingFor = 7 * 24 * time.Hour

func changes(raw string) map[string]int64 {
	out := map[string]int64{}
	json.Unmarshal([]byte(raw), &out)
	return out
}

func handBalances(ctx context.Context, q querier, boardID int64) (map[string]finance.Balance, error) {
	rows, err := q.QueryContext(ctx, `SELECT account, cents, as_of, paid_off_on FROM finance_balances WHERE board_id = ?`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]finance.Balance{}
	for rows.Next() {
		var id string
		var b finance.Balance
		if err := rows.Scan(&id, &b.Cents, &b.AsOf, &b.PaidOffOn); err != nil {
			return nil, err
		}
		out[id] = b
	}
	return out, rows.Err()
}

// Finance loads everything the Finance board is worked out from.
func (s *Store) Finance(ctx context.Context, boardID int64) (*FinanceState, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	st := &FinanceState{Entries: []finance.Entry{}}
	if st.Plan, st.Version, err = financePlan(ctx, tx, boardID); err != nil {
		return nil, err
	}
	if st.Balances, err = financeBalances(ctx, tx, boardID); err != nil {
		return nil, err
	}
	st.Entries, err = financeEntries(ctx, tx, boardID)
	return st, err
}

func financeEntries(ctx context.Context, q querier, boardID int64) ([]finance.Entry, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT e.id, e.kind, e.ref, e.occ, e.name, e.date, e.cents, e.planned_cents, e.auto, coalesce(t.id, 0)
		FROM finance_entries e LEFT JOIN finance_transactions t ON t.entry = e.id
		WHERE e.board_id = ? ORDER BY e.date, e.id`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []finance.Entry{}
	for rows.Next() {
		var e finance.Entry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Ref, &e.Occ, &e.Name, &e.Date, &e.Cents, &e.Planned, &e.Auto, &e.TxID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveFinancePlan validates and stores a plan. version must be the one that was loaded,
// else ErrConflict. Invalid plans return a FinanceError.
func (s *Store) SaveFinancePlan(ctx context.Context, boardID int64, p finance.Plan, version int64, today string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, have, err := financePlan(ctx, tx, boardID)
	if err != nil {
		return err
	}
	if have != version {
		return ErrConflict
	}
	prev := &old
	if have == 0 {
		prev = nil
	}
	if p, err = finance.Prepare(p, prev, today); err != nil {
		return FinanceError{err}
	}
	if err := putPlan(ctx, tx, boardID, &p); err != nil {
		return err
	}
	// A bank account can't feed something that left the plan.
	accounts, err := financeAccounts(ctx, tx, boardID)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if a.Role != "" && !p.HasAccount(a.Role) {
			if _, err := tx.ExecContext(ctx, `UPDATE finance_accounts SET role = '' WHERE id = ?`, a.ID); err != nil {
				return err
			}
		}
	}
	if err := settleTxns(ctx, tx, boardID, &p, today); err != nil {
		return err
	}
	return tx.Commit()
}

func putPlan(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO finance_plans (board_id, plan, version, updated_at) VALUES (?, ?, 1, ?)
		ON CONFLICT(board_id) DO UPDATE SET plan = excluded.plan, version = version + 1, updated_at = excluded.updated_at`,
		boardID, string(raw), now().Format(timeFmt))
	return err
}

// FinanceError explains rejected finance input. Its text is safe to show.
type FinanceError struct{ Err error }

func (e FinanceError) Error() string { return e.Err.Error() }

// putBalance stores a balance and keeps paid_off_on in step: set when it reaches zero,
// cleared when it's owed again.
func putBalance(ctx context.Context, tx *sql.Tx, boardID int64, id string, b finance.Balance, date string, setAfter *int64) error {
	switch {
	case b.Cents > 0:
		b.PaidOffOn = ""
	case b.PaidOffOn == "":
		b.PaidOffOn = date
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO finance_balances (board_id, account, cents, as_of, paid_off_on, set_after) VALUES (?, ?, ?, ?, ?, coalesce(?, 0))
		ON CONFLICT(board_id, account) DO UPDATE SET cents = excluded.cents, as_of = excluded.as_of,
			paid_off_on = excluded.paid_off_on, set_after = coalesce(?, set_after)`,
		boardID, id, b.Cents, b.AsOf, b.PaidOffOn, setAfter, setAfter)
	return err
}

// AddFinanceEntries records entries in one transaction. With adjust, each one also moves
// the balances it affects; without, the balances already include it.
func (s *Store) AddFinanceEntries(ctx context.Context, boardID int64, es []finance.Entry, adjust bool, today string) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		if err := addEntries(ctx, tx, boardID, p, es, adjust); err != nil {
			return err
		}
		// The bank may already show it.
		return settleTxns(ctx, tx, boardID, p, today)
	})
}

// SetFinanceBalances stores balances as typed in on a date. settled are things already
// included in them (bills paid, paychecks received); they're recorded first and don't
// change any balance.
func (s *Store) SetFinanceBalances(ctx context.Context, boardID int64, cents map[string]int64, date string, settled []finance.Entry) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		if err := addEntries(ctx, tx, boardID, p, settled, false); err != nil {
			return err
		}
		bal, err := financeBalances(ctx, tx, boardID)
		if err != nil {
			return err
		}
		var last int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM finance_entries WHERE board_id = ?`, boardID).Scan(&last); err != nil {
			return err
		}
		for id, c := range cents {
			if !p.HasAccount(id) {
				return FinanceError{fmt.Errorf("account %q isn't in the plan", id)}
			}
			// Only the Bills account can be overdrawn.
			if c > 100_000_000_00 || c < -100_000_000_00 || c < 0 && id != finance.AccountBills {
				return FinanceError{errors.New("a balance is out of range")}
			}
			b := bal[id]
			if b.Bank != "" {
				return FinanceError{fmt.Errorf("that balance comes from %s; sync instead", b.Bank)}
			}
			b.Cents, b.AsOf = c, date
			if err := putBalance(ctx, tx, boardID, id, b, date, &last); err != nil {
				return err
			}
		}
		return settleTxns(ctx, tx, boardID, p, date)
	})
}

func (s *Store) financeTx(ctx context.Context, boardID int64, fn func(*sql.Tx, *finance.Plan) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, version, err := financePlan(ctx, tx, boardID)
	if err != nil {
		return err
	}
	if version == 0 {
		return FinanceError{errors.New("save the finance plan first")}
	}
	if err := fn(tx, &p); err != nil {
		return err
	}
	return tx.Commit()
}

func addEntries(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, es []finance.Entry, adjust bool) error {
	for i := range es {
		if _, err := addEntry(ctx, tx, boardID, p, &es[i], adjust, false, 0); err != nil {
			return err
		}
	}
	return nil
}

// addEntry records one entry. auto marks one made from a bank transaction: it only moves
// hand-kept balances that were entered before it happened. replaces is the id of an entry
// this one stands in for; balances typed in after that one are left alone.
func addEntry(ctx context.Context, tx *sql.Tx, boardID int64, p *finance.Plan, e *finance.Entry, adjust, auto bool, replaces int64) (int64, error) {
	if err := e.Check(p); err != nil {
		return 0, FinanceError{err}
	}
	effects, awaiting := map[string]int64{}, map[string]int64{}
	if adjust {
		bal, err := financeBalances(ctx, tx, boardID)
		if err != nil {
			return 0, err
		}
		for id, by := range finance.Effects(p, bal, e) {
			b := bal[id]
			if b.Bank != "" {
				if !auto {
					awaiting[id] = by
				}
				continue
			}
			if auto && b.AsOf > e.Date {
				continue
			}
			if replaces > 0 {
				if after, err := setAfter(ctx, tx, boardID, id); err != nil || after >= replaces {
					if err != nil {
						return 0, err
					}
					continue
				}
			}
			effects[id] = by
			b.Cents += by
			if err := putBalance(ctx, tx, boardID, id, b, e.Date, nil); err != nil {
				return 0, err
			}
		}
	}
	raw, _ := json.Marshal(effects)
	wait, _ := json.Marshal(awaiting)
	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO finance_entries (board_id, kind, ref, occ, name, date, cents, planned_cents, effects, awaiting, auto, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING RETURNING id`,
		boardID, e.Kind, e.Ref, e.Occ, e.Name, e.Date, e.Cents, e.Planned, string(raw), string(wait), auto, now().Format(timeFmt)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrConflict // already recorded; the rollback undoes the balance change
	}
	return id, err
}

func setAfter(ctx context.Context, tx *sql.Tx, boardID int64, account string) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT set_after FROM finance_balances WHERE board_id = ? AND account = ?`, boardID, account).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return n, err
}

// DeleteFinanceEntry undoes an entry made by hand. Balances typed in after it are left
// alone. One that has a bank transaction can only be matched to something else.
func (s *Store) DeleteFinanceEntry(ctx context.Context, boardID, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM finance_transactions WHERE board_id = ? AND entry = ?`, boardID, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return FinanceError{errors.New("this came from the bank; change its match instead")}
	}
	if err := undoEntry(ctx, tx, boardID, id); err != nil {
		return err
	}
	return tx.Commit()
}

func undoEntry(ctx context.Context, tx *sql.Tx, boardID, id int64) error {
	var raw, date string
	err := tx.QueryRowContext(ctx, `DELETE FROM finance_entries WHERE id = ? AND board_id = ? RETURNING effects, date`, id, boardID).Scan(&raw, &date)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	effects := map[string]int64{}
	if err := json.Unmarshal([]byte(raw), &effects); err != nil {
		return errors.New("stored finance entry has bad effects")
	}
	bal, err := handBalances(ctx, tx, boardID)
	if err != nil {
		return err
	}
	for account, by := range effects {
		after, err := setAfter(ctx, tx, boardID, account)
		if err != nil {
			return err
		}
		if after >= id {
			continue
		}
		b := bal[account]
		b.Cents -= by
		if err := putBalance(ctx, tx, boardID, account, b, date, nil); err != nil {
			return err
		}
	}
	return nil
}
