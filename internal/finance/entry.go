package finance

import "errors"

// Entry kinds: things that actually happened.
const (
	EntryPaycheck = "paycheck" // ref: paycheck id, occ: payday
	EntryRent     = "rent"     // occ: month
	EntryBill     = "bill"     // ref: bill id, occ: month
	EntryTransfer = "transfer" // ref: transfer id, occ: payday
	EntryExtra    = "extra"    // ref: debt id or "emergency", occ: payday
	EntryMove     = "move"     // Irregular fund to a debt; ref: debt id
	EntryCharge   = "charge"   // an unplanned charge; name says what
	EntryDeposit  = "deposit"  // unplanned money in; name says what
)

// Entry records one bill paid, paycheck received, transfer made and so on.
type Entry struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Occ     string `json:"occ"`
	Name    string `json:"name"`
	Date    string `json:"date"`
	Cents   int64  `json:"cents"`
	Planned int64  `json:"planned_cents"`
	// TxID is the bank transaction behind the entry, and Auto means the match made it.
	// Both are set by the server.
	TxID int64 `json:"tx_id"`
	Auto bool  `json:"auto"`
}

// Balance is an account's current balance. AsOf is when it was last entered or synced.
// Bank names the linked bank, if any; Awaiting is the part of Cents that was marked done
// by hand and that the bank doesn't show yet. Available says Cents is the bank's available
// balance rather than the current one.
type Balance struct {
	Cents     int64  `json:"cents"`
	AsOf      string `json:"as_of"`
	PaidOffOn string `json:"paid_off_on"`
	Bank      string `json:"bank"`
	Available bool   `json:"available"`
	Awaiting  int64  `json:"awaiting_cents"`
}

// Once reports whether only one entry may exist per item and occurrence.
func (e *Entry) Once() bool {
	return e.Kind == EntryPaycheck || e.Kind == EntryRent || e.Kind == EntryBill || e.Kind == EntryTransfer
}

// Check validates an entry against the plan.
func (e *Entry) Check(p *Plan) error {
	if !ValidDate(e.Date) {
		return errors.New("date must be YYYY-MM-DD")
	}
	if e.Cents < 0 || e.Cents > maxCents || e.Planned < 0 || e.Planned > maxCents {
		return errors.New("amount must be between 0 and 100,000,000")
	}
	if len(e.Name) > 80 {
		return errors.New("name is too long")
	}
	ok, monthly, payday := false, false, false
	switch e.Kind {
	case EntryPaycheck:
		for _, x := range p.Paychecks {
			ok = ok || x.ID == e.Ref
		}
		payday = true
	case EntryTransfer:
		for _, x := range p.Transfers {
			ok = ok || x.ID == e.Ref
		}
		payday = true
	case EntryBill:
		ok, monthly = p.bill(e.Ref) != nil, true
	case EntryRent:
		ok, monthly = p.Rent.Cents > 0 && e.Ref == "", true
	case EntryExtra:
		ok, payday = e.Ref == AccountEmergency || p.debt(e.Ref) != nil, true
	case EntryMove:
		ok = p.debt(e.Ref) != nil && e.Occ == ""
	case EntryCharge, EntryDeposit:
		if e.Name == "" {
			return errors.New("an unplanned charge or deposit needs a name")
		}
		ok = e.Ref == "" && e.Occ == ""
	default:
		return errors.New("unknown kind")
	}
	if !ok {
		return errors.New("that item isn't in the plan")
	}
	if monthly && (len(e.Occ) != 7 || !ValidDate(e.Occ+"-01")) {
		return errors.New("occ must be YYYY-MM")
	}
	if payday && (len(e.Occ) != 9 || !ValidDate(e.Occ[:7]+"-01") || e.Occ[7:] != "/1" && e.Occ[7:] != "/2") {
		return errors.New("occ must be YYYY-MM/1 or YYYY-MM/2")
	}
	return nil
}

// Effects returns how an entry changes each balance. Debts never go below zero.
func Effects(p *Plan, bal map[string]Balance, e *Entry) map[string]int64 {
	out := map[string]int64{}
	lower := func(debt string, by int64) {
		if by = min(by, bal[debt].Cents); by != 0 {
			out[debt] = -by
		}
	}
	switch e.Kind {
	case EntryPaycheck, EntryRent, EntryDeposit:
		out[AccountBills] = e.Cents
	case EntryCharge:
		out[AccountBills] = -e.Cents
	case EntryTransfer:
		out[AccountBills] = -e.Cents
		for _, t := range p.Transfers {
			if t.ID == e.Ref && t.Kind == KindIrregular {
				out[AccountIrregular] = e.Cents
			}
		}
	case EntryExtra:
		out[AccountBills] = -e.Cents
		if e.Ref == AccountEmergency {
			out[AccountEmergency] = e.Cents
		} else {
			lower(e.Ref, e.Cents)
		}
	case EntryMove:
		out[AccountIrregular] = -e.Cents
		lower(e.Ref, e.Cents)
	case EntryBill:
		out[AccountBills] = -e.Cents
		if d := p.debtPaidBy(e.Ref); d != nil && d.Auto && e.Cents > 0 {
			lower(d.ID, principal(d, bal[d.ID].Cents, e.Cents))
		}
	}
	return out
}

// principal estimates how much of a monthly payment lowers the balance, after a month's
// interest. A mortgage bill can include escrow, so it uses the plan's principal-and-
// interest payment instead of the amount paid. A payment smaller than the interest
// returns a negative number: the balance grows.
func principal(d *Debt, balance, paid int64) int64 {
	if d.Kind == DebtMortgage {
		paid = d.Payment
	}
	return paid - divRound(balance*d.RateBP, 12*10000)
}

func divRound(a, b int64) int64 { return (a + b/2) / b }
