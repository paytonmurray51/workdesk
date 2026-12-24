package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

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

func financeBalances(ctx context.Context, q querier, boardID int64) (map[string]finance.Balance, error) {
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
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, ref, occ, name, date, cents, planned_cents
		FROM finance_entries WHERE board_id = ? ORDER BY date, id`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e finance.Entry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Ref, &e.Occ, &e.Name, &e.Date, &e.Cents, &e.Planned); err != nil {
			return nil, err
		}
		st.Entries = append(st.Entries, e)
	}
	return st, rows.Err()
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
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO finance_plans (board_id, plan, version, updated_at) VALUES (?, ?, 1, ?)
		ON CONFLICT(board_id) DO UPDATE SET plan = excluded.plan, version = version + 1, updated_at = excluded.updated_at`,
		boardID, string(raw), now().Format(timeFmt)); err != nil {
		return err
	}
	return tx.Commit()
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
func (s *Store) AddFinanceEntries(ctx context.Context, boardID int64, es []finance.Entry, adjust bool) error {
	return s.financeTx(ctx, boardID, func(tx *sql.Tx, p *finance.Plan) error {
		return addEntries(ctx, tx, boardID, p, es, adjust)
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
			b.Cents, b.AsOf = c, date
			if err := putBalance(ctx, tx, boardID, id, b, date, &last); err != nil {
				return err
			}
		}
		return nil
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
		e := &es[i]
		if err := e.Check(p); err != nil {
			return FinanceError{err}
		}
		effects := map[string]int64{}
		if adjust {
			bal, err := financeBalances(ctx, tx, boardID)
			if err != nil {
				return err
			}
			effects = finance.Effects(p, bal, e)
			for id, by := range effects {
				b := bal[id]
				b.Cents += by
				if err := putBalance(ctx, tx, boardID, id, b, e.Date, nil); err != nil {
					return err
				}
			}
		}
		raw, _ := json.Marshal(effects)
		res, err := tx.ExecContext(ctx, `
			INSERT INTO finance_entries (board_id, kind, ref, occ, name, date, cents, planned_cents, effects)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			boardID, e.Kind, e.Ref, e.Occ, e.Name, e.Date, e.Cents, e.Planned, string(raw))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrConflict // already recorded; the rollback undoes the balance change
		}
	}
	return nil
}

// DeleteFinanceEntry undoes an entry. Balances typed in after it are left alone.
func (s *Store) DeleteFinanceEntry(ctx context.Context, boardID, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw, date string
	err = tx.QueryRowContext(ctx, `DELETE FROM finance_entries WHERE id = ? AND board_id = ? RETURNING effects, date`, id, boardID).Scan(&raw, &date)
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
	bal, err := financeBalances(ctx, tx, boardID)
	if err != nil {
		return err
	}
	for account, by := range effects {
		var setAfter int64
		if err := tx.QueryRowContext(ctx, `SELECT set_after FROM finance_balances WHERE board_id = ? AND account = ?`, boardID, account).Scan(&setAfter); err != nil {
			return err
		}
		if setAfter >= id {
			continue
		}
		b := bal[account]
		b.Cents -= by
		if err := putBalance(ctx, tx, boardID, account, b, date, nil); err != nil {
			return err
		}
	}
	return tx.Commit()
}
