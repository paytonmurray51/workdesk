package finance

import (
	"errors"
	"slices"
	"strings"
)

// Txn is a transaction on the Bills account. Cents is positive for money out, as Plaid
// reports it.
type Txn struct {
	ID    int64
	Date  string
	Name  string // what the bank calls it, plus the merchant name
	Label string // short name to show
	Cents int64
}

// Matched is what a transaction turned out to be: an entry already recorded by hand
// (EntryID), or a new entry to record.
type Matched struct {
	EntryID int64
	Entry   Entry
}

// How far from its due date something may happen and still count as that occurrence.
const (
	nearText   = 15 // days, when the bank name matches
	nearAmount = 7  // days, when only the amount does
	nearHand   = 10 // days between a hand-made entry and the bank's date
)

// candidate is an occurrence a transaction could be. entry is the hand-made record of it,
// if there is one; occurrences that already have a transaction aren't candidates.
type candidate struct {
	unpaid
	match string
	entry *Entry
}

func daysApart(a, b string) int {
	d := int(parse(a).Sub(parse(b)).Hours() / 24)
	return max(d, -d)
}

func normal(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func hit(t *Txn, match string) bool {
	return match != "" && strings.Contains(normal(t.Name), normal(match))
}

func moneyIn(kind string) bool {
	return kind == EntryPaycheck || kind == EntryRent || kind == EntryDeposit
}

// near lists occurrences around a transaction in its direction.
func (c *calc) near(t *Txn) []candidate {
	var out []candidate
	add := func(xs []unpaid, match func(ref string) string) {
		for _, u := range xs {
			e := c.done[key(u.kind, u.ref, u.occ)]
			if e != nil && e.TxID != 0 || daysApart(u.date, t.Date) > nearText {
				continue
			}
			out = append(out, candidate{u, match(u.ref), e})
		}
	}
	from, before := addDays(t.Date, -nearText), addDays(t.Date, nearText+1)
	n := int(monthOf(t.Date)) * 2
	if t.Cents < 0 {
		for i := n - 1; i <= n+2; i++ {
			add(c.paychecks(c.pd(i)), func(ref string) string {
				for _, x := range c.Plan.Paychecks {
					if x.ID == ref {
						return x.Match
					}
				}
				return ""
			})
		}
		add(c.rentDue(from, before), func(string) string { return c.Plan.Rent.Match })
		return out
	}
	add(c.billsDue(from, before), func(ref string) string { return c.Plan.bill(ref).Match })
	for i := n - 1; i <= n+2; i++ {
		add(c.transfers(c.pd(i)), func(ref string) string {
			for _, x := range c.Plan.Transfers {
				if x.ID == ref {
					return x.Match
				}
			}
			return ""
		})
	}
	return out
}

// closest picks the candidate nearest in amount among those with the longest bank name,
// then nearest in time. Two paychecks from one employer differ only in amount, so the
// amount goes first there; for anything else an occurrence is picked by date.
func closest(t *Txn, xs []candidate) candidate {
	cents := max(t.Cents, -t.Cents)
	off := func(x candidate) int64 { return max(x.cents-cents, cents-x.cents) }
	return slices.MinFunc(xs, func(a, b candidate) int {
		if d := len(b.match) - len(a.match); d != 0 {
			return d
		}
		if a.ref != b.ref {
			if d := off(a) - off(b); d != 0 {
				return int(max(-1, min(1, d)))
			}
		}
		return daysApart(a.date, t.Date) - daysApart(b.date, t.Date)
	})
}

func (t *Txn) entry(kind, ref, occ string, planned int64) Entry {
	return Entry{Kind: kind, Ref: ref, Occ: occ, Date: t.Date, Cents: max(t.Cents, -t.Cents), Planned: planned}
}

func (t *Txn) as(x candidate) Matched {
	m := Matched{Entry: t.entry(x.kind, x.ref, x.occ, x.cents)}
	if x.entry != nil {
		m.EntryID = x.entry.ID
	}
	return m
}

func (t *Txn) unplanned() Matched {
	e := t.entry(EntryCharge, "", "", 0)
	if t.Cents < 0 {
		e.Kind = EntryDeposit
	}
	if e.Name = strings.TrimSpace(t.Label); e.Name == "" {
		e.Name = "Bank transaction"
	}
	for len(e.Name) > 80 {
		r := []rune(e.Name)
		e.Name = string(r[:len(r)-1])
	}
	return Matched{Entry: e}
}

// extra is a payment to a debt beyond its bill. It belongs to the latest payday, counting
// one up to three days away, and its goal is what the board said to send.
func (c *calc) extra(t *Txn, ref string) Matched {
	n := int(monthOf(t.Date))*2 + 3
	for c.pd(n).Date > addDays(t.Date, 3) {
		n--
	}
	e := t.entry(EntryExtra, ref, c.pd(n).Occ, 0)
	if ready, _ := c.sends(); ready != nil && ready.Payday.Occ == e.Occ {
		for _, a := range ready.Alloc {
			if a.Ref == ref {
				e.Planned = a.Cents
			}
		}
	}
	return Matched{Entry: e}
}

// Match decides what a transaction on the Bills account was, from the plan alone:
//  1. something recorded by hand with the same amount and about the same date
//  2. a plan item whose bank name appears in the transaction. On a bill that pays a debt,
//     a second or much larger payment is an extra payment
//  3. the only open plan item with exactly that amount and about that date
//  4. otherwise, unplanned
func Match(in Input, t Txn) Matched {
	c := newCalc(in)
	cents := max(t.Cents, -t.Cents)
	cands := c.near(&t)

	named := map[*Entry]bool{}
	for _, x := range cands {
		if x.entry != nil && hit(&t, x.match) {
			named[x.entry] = true
		}
	}
	var hand *Entry
	score := func(e *Entry) int {
		if named[e] {
			return daysApart(e.Date, t.Date) - 100
		}
		return daysApart(e.Date, t.Date)
	}
	for i := range in.Entries {
		e := &in.Entries[i]
		if e.TxID != 0 || e.Kind == EntryMove || e.Cents != cents || moneyIn(e.Kind) != (t.Cents < 0) ||
			daysApart(e.Date, t.Date) > nearHand {
			continue
		}
		if hand == nil || score(e) < score(hand) {
			hand = e
		}
	}
	if hand != nil {
		return Matched{EntryID: hand.ID, Entry: *hand}
	}

	var byName, byAmount []candidate
	for _, x := range cands {
		if hit(&t, x.match) {
			byName = append(byName, x)
		} else if x.match == "" && x.entry == nil && x.cents == cents && daysApart(x.date, t.Date) <= nearAmount {
			byAmount = append(byAmount, x)
		}
	}
	if len(byName) > 0 {
		x := closest(&t, byName)
		if d := c.Plan.debtPaidBy(x.ref); x.kind == EntryBill && d != nil && d.Extra && x.cents > 0 &&
			cents > x.cents*5/4+c.Plan.Rules.Tolerance {
			return c.extra(&t, d.ID)
		}
		return t.as(x)
	}
	if t.Cents > 0 {
		for i := range c.Plan.Debts {
			d := &c.Plan.Debts[i]
			if b := c.Plan.bill(d.BillID); b != nil && hit(&t, b.Match) && t.Date >= b.Since && !c.paidOff(d) {
				return c.extra(&t, d.ID)
			}
		}
	}
	if len(byAmount) == 1 {
		return t.as(byAmount[0])
	}
	return t.unplanned()
}

// MatchTo records a transaction as what a person says it was. Kind "charge" or "deposit"
// means it isn't in the plan.
func MatchTo(in Input, t Txn, kind, ref string) (Matched, error) {
	c := newCalc(in)
	if kind == EntryCharge || kind == EntryDeposit {
		return t.unplanned(), nil
	}
	if moneyIn(kind) != (t.Cents < 0) {
		return Matched{}, errors.New("that doesn't fit: one is money in and the other is money out")
	}
	if kind == EntryExtra {
		if ref != AccountEmergency && c.Plan.debt(ref) == nil {
			return Matched{}, errors.New("that debt isn't in the plan")
		}
		return c.extra(&t, ref), nil
	}
	var xs []candidate
	for _, x := range c.near(&t) {
		if x.kind == kind && x.ref == ref {
			x.match = ""
			xs = append(xs, x)
		}
	}
	if len(xs) == 0 {
		return Matched{}, errors.New("nothing open for that item around this date; it may already be recorded")
	}
	return t.as(closest(&t, xs)), nil
}
