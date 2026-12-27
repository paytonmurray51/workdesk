package finance

import (
	"slices"
	"strings"
)

// Input is everything Compute needs. Today is the board's local date.
type Input struct {
	Plan     Plan
	Balances map[string]Balance
	Entries  []Entry
	Today    string
}

// Row statuses.
const (
	StatusOK        = "ok"
	StatusOver      = "over"
	StatusUnder     = "under"
	StatusMissing   = "missing"
	StatusDue       = "due"
	StatusUpcoming  = "upcoming"
	StatusUnplanned = "unplanned"
)

// graceDays is how long an autopay bill may run late before it's called missing.
const graceDays = 2

// staleDays is how old a hand-entered balance may get before the UI warns.
const staleDays = 30

type Summary struct {
	Today   string      `json:"today"`
	Period  Period      `json:"period"`
	Ready   *Send       `json:"ready"` // this payday's money, not sent yet
	Next    Send        `json:"next"`
	Groups  []Group     `json:"groups"`
	Settle  []Row       `json:"settle"` // unrecorded things that should have happened by now
	Debts   []DebtView  `json:"debts"`
	Funds   []FundView  `json:"funds"`
	Suggest *Suggestion `json:"suggest"`
	// BalancesAsOf is when the Bills balance was last entered; empty if never.
	BalancesAsOf string `json:"balances_as_of"`
}

type Period struct {
	Start     Payday `json:"start"`
	Next      Payday `json:"next"`
	Following Payday `json:"following"`
	Bills     int64  `json:"bills_cents"`
	HeldRent  int64  `json:"held_rent_cents"`
	ExtraSent int64  `json:"extra_sent_cents"`
	Low       int64  `json:"low_cents"`
	LowOn     string `json:"low_on"`
	LowFloor  bool   `json:"low_below_floor"`
	Bank      string `json:"bank"`           // where the Bills balance comes from, when linked
	Available bool   `json:"available"`      // Bills is the bank's available balance
	Awaiting  int64  `json:"awaiting_cents"` // marked done, not at the bank yet
}

// Send is what can go to extra payments on a payday, and how it was worked out.
type Send struct {
	Payday    Payday  `json:"payday"`
	Cents     int64   `json:"cents"`
	Shortfall int64   `json:"shortfall_cents"`
	Lines     []Line  `json:"lines"`
	Alloc     []Alloc `json:"alloc"`
	NextDebt  *Target `json:"next_debt"`
}

type Line struct {
	Label string `json:"label"`
	Cents int64  `json:"cents"`
}

type Alloc struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Fund   bool   `json:"fund"`
	RateBP int64  `json:"rate_bp"`
	Cents  int64  `json:"cents"`
	Before int64  `json:"before_cents"`
	After  int64  `json:"after_cents"`
	Whole  int64  `json:"whole_cents"` // original debt or fund target, for the bar
}

type Target struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Cents  int64  `json:"cents"`
	RateBP int64  `json:"rate_bp"`
}

type Group struct {
	Title string `json:"title"`
	Rows  []Row  `json:"rows"`
}

// Row is one planned or actual thing. Plan is nil for unplanned charges and Actual is
// nil until it's recorded.
type Row struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Occ     string `json:"occ"`
	Name    string `json:"name"`
	Date    string `json:"date"`
	Plan    *int64 `json:"plan_cents"`
	Actual  *int64 `json:"actual_cents"`
	Diff    *int64 `json:"diff_cents"`
	Status  string `json:"status"`
	Note    string `json:"note"`
	EntryID int64  `json:"entry_id"`
	TxID    int64  `json:"tx_id"`
}

type DebtView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Cents     int64     `json:"cents"`
	Original  int64     `json:"original_cents"`
	RateBP    int64     `json:"rate_bp"`
	Payment   int64     `json:"payment_cents"`
	Extra     bool      `json:"extra"`
	Target    bool      `json:"target"`
	Pct       int64     `json:"pct"`
	Payoff    string    `json:"payoff"` // empty when the payment never pays it off
	PaidOffOn string    `json:"paid_off_on"`
	AsOf      string    `json:"as_of"`
	Stale     bool      `json:"stale"`
	Bank      string    `json:"bank"`
	Bill      *DebtBill `json:"bill"`
	Promo     *Promo    `json:"promo"`
}

type DebtBill struct {
	Name      string `json:"name"`
	Cents     int64  `json:"cents"`
	Due       string `json:"due"`
	Auto      bool   `json:"auto"`
	Principal int64  `json:"principal_cents"`
}

// Promo warns when a 0% card won't be paid off before the promo ends. Left is zero when
// it will be.
type Promo struct {
	Ends     string `json:"ends"`
	Payments int64  `json:"payments"`
	Left     int64  `json:"left_cents"`
	Needed   int64  `json:"needed_cents"`
}

type FundView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Cents     int64  `json:"cents"`
	Target    int64  `json:"target_cents"`
	Trigger   int64  `json:"trigger_cents"`
	Tracked   bool   `json:"tracked"`
	AsOf      string `json:"as_of"`
	Stale     bool   `json:"stale"`
	Bank      string `json:"bank"`
	Available bool   `json:"available"`
}

// Suggestion is to move money from the Irregular fund to a debt.
type Suggestion struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Cents int64  `json:"cents"`
}

type calc struct {
	Input
	done     map[string]*Entry // kind|ref|occ
	cur      int               // index of the payday that started this period
	from, to Payday            // this period's start and the next payday
	after    Payday            // the payday after that
	cutoff   string            // bills due before this count against the next payday
}

func key(kind, ref, occ string) string { return kind + "|" + ref + "|" + occ }

func newCalc(in Input) *calc {
	c := &calc{Input: in, done: map[string]*Entry{}}
	for i := range in.Entries {
		e := &in.Entries[i]
		if e.Once() {
			c.done[key(e.Kind, e.Ref, e.Occ)] = e
		}
	}
	// The period starts at the latest payday whose paychecks have all landed. A paycheck
	// can land early, so look slightly ahead of today.
	n := int(monthOf(in.Today))*2 + 3
	limit := addDays(in.Today, 7)
	for c.pd(n).Date > limit || !c.landed(c.pd(n)) {
		n--
	}
	c.cur = n
	c.from, c.to, c.after = c.pd(n), c.pd(n+1), c.pd(n+2)
	// When paychecks go unrecorded for weeks, still count everything due by today.
	c.cutoff = max(c.after.Date, addDays(in.Today, 1))
	return c
}

func (c *calc) pd(n int) Payday { return c.Plan.Paydays.payday(n) }

// landed reports whether every paycheck expected on a payday was received. Paydays from
// before a paycheck was tracked count as landed once their date passes.
func (c *calc) landed(p Payday) bool {
	tracked := false
	for _, x := range c.Plan.Paychecks {
		if p.Date >= x.Since {
			tracked = true
			if c.done[key(EntryPaycheck, x.ID, p.Occ)] == nil {
				return false
			}
		}
	}
	return tracked || p.Date <= c.Today
}

func (c *calc) bal(id string) int64 { return c.Balances[id].Cents }

func (c *calc) paidOff(d *Debt) bool {
	b, ok := c.Balances[d.ID]
	return ok && b.Cents <= 0
}

// unpaid is one expected item that hasn't been recorded.
type unpaid struct {
	kind, ref, occ, name, date string
	cents                      int64
}

// billsDue lists bill occurrences due in [from, before), paid or not.
func (c *calc) billsDue(from, before string) []unpaid {
	var out []unpaid
	for _, b := range c.Plan.Bills {
		d := c.Plan.debtPaidBy(b.ID)
		for m := monthOf(max(from, b.Since)); m <= monthOf(before); m++ {
			date := m.on(b.Day)
			if date < from || date < b.Since || date >= before {
				continue
			}
			// A paid-off debt's bill stops.
			if d != nil && c.paidOff(d) && date > c.Balances[d.ID].PaidOffOn {
				continue
			}
			out = append(out, unpaid{EntryBill, b.ID, m.String(), b.Name, date, b.Cents})
		}
	}
	slices.SortStableFunc(out, func(a, b unpaid) int { return strings.Compare(a.date, b.date) })
	return out
}

func (c *calc) open(in []unpaid) []unpaid {
	var out []unpaid
	for _, u := range in {
		if c.done[key(u.kind, u.ref, u.occ)] == nil {
			out = append(out, u)
		}
	}
	return out
}

// openBills is every unpaid bill due before a date, including overdue ones.
func (c *calc) openBills(before string) []unpaid { return c.open(c.billsDue(c.Plan.Start, before)) }

func (c *calc) paychecks(p Payday) []unpaid {
	var out []unpaid
	for _, x := range c.Plan.Paychecks {
		if p.Date >= x.Since {
			out = append(out, unpaid{EntryPaycheck, x.ID, p.Occ, x.Name, p.Date, x.Cents})
		}
	}
	return out
}

// transfers are the ones to make on a payday. Giving grows by its share of the payments
// freed by paid-off debts, split across the month's two paydays.
func (c *calc) transfers(p Payday) []unpaid {
	var out []unpaid
	for _, x := range c.Plan.Transfers {
		if p.Date < x.Since {
			continue
		}
		cents := x.Cents
		if x.Kind == KindGiving {
			for i := range c.Plan.Debts {
				d := &c.Plan.Debts[i]
				if d.BillID != "" && c.paidOff(d) && c.Balances[d.ID].PaidOffOn < p.Date {
					cents += half(givingShare(&c.Plan, d), p.Occ)
				}
			}
		}
		out = append(out, unpaid{EntryTransfer, x.ID, p.Occ, x.Name, p.Date, cents})
	}
	return out
}

func givingShare(p *Plan, d *Debt) int64 { return d.Payment - d.Payment*p.Rules.SplitPct/100 }

// half splits a monthly amount across the two paydays without losing a cent.
func half(cents int64, occ string) int64 {
	if strings.HasSuffix(occ, "/1") {
		return cents / 2
	}
	return cents - cents/2
}

func total(xs []unpaid) (t int64) {
	for _, x := range xs {
		t += x.cents
	}
	return t
}

// heldRent is rent that has arrived and whose bill isn't paid yet, with that bill's date.
func (c *calc) heldRent() (cents int64, due string) {
	b := c.Plan.bill(c.Plan.Rent.BillID)
	if b == nil {
		return 0, ""
	}
	for i := range c.Entries {
		e := &c.Entries[i]
		if e.Kind != EntryRent {
			continue
		}
		// Rent pays the first due date on or after it was expected.
		m := monthOf(e.Occ + "-01")
		if b.Day < c.Plan.Rent.Day {
			m++
		}
		if c.done[key(EntryBill, b.ID, m.String())] == nil {
			cents += e.Cents
			due = max(due, m.on(b.Day))
		}
	}
	return cents, due
}

// send applies the one rule: balance + paychecks not received - transfers not made
// - bills due before the cutoff - floor. Rent held for a bill after the cutoff is kept
// back too; when the bill is inside the window it's already subtracted.
func (c *calc) send(on Payday, cutoff string, balance int64, pay, xfer []unpaid) Send {
	s := Send{Payday: on, Alloc: []Alloc{}}
	bills := total(c.openBills(cutoff))
	s.Lines = []Line{
		{"Bills balance", balance},
		{"Paychecks not yet received", total(pay)},
		{"Transfers not yet made", -total(xfer)},
		{"Bills due before " + parse(cutoff).Format("Jan 2"), -bills},
	}
	if held, due := c.heldRent(); held > 0 && due >= cutoff {
		s.Lines = append(s.Lines, Line{"Rent held for a later bill", -held})
	}
	s.Lines = append(s.Lines, Line{"Floor kept in Bills", -c.Plan.Rules.Floor})
	var sum int64
	for _, l := range s.Lines {
		sum += l.Cents
	}
	s.Cents, s.Shortfall = max(sum, 0), max(-sum, 0)
	return s
}

// order lists debts that take extra payments: cards by highest rate, then loans in the
// plan's order. Promo cards and tracked-only debts are never in it.
func (c *calc) order() []*Debt {
	var cards, loans []*Debt
	for i := range c.Plan.Debts {
		d := &c.Plan.Debts[i]
		if !d.Extra || c.bal(d.ID) <= 0 {
			continue
		}
		switch d.Kind {
		case DebtCard:
			cards = append(cards, d)
		case DebtLoan, DebtMortgage:
			loans = append(loans, d)
		}
	}
	slices.SortStableFunc(cards, func(a, b *Debt) int { return int(b.RateBP - a.RateBP) })
	return append(cards, loans...)
}

// allocate spreads a send over the Emergency refill and then the debts. It updates bal, so a second send continues where the first stopped.
func (c *calc) allocate(s *Send, bal map[string]int64) {
	money := s.Cents
	if need := c.Plan.Emergency.Target - bal[AccountEmergency]; c.Plan.Rules.EmergencyFirst && need > 0 && money > 0 {
		x := min(money, need)
		s.Alloc = append(s.Alloc, Alloc{Ref: AccountEmergency, Name: "Emergency fund", Fund: true, Cents: x,
			Before: bal[AccountEmergency], After: bal[AccountEmergency] + x, Whole: c.Plan.Emergency.Target})
		bal[AccountEmergency] += x
		money -= x
	}
	for _, d := range c.order() {
		b := bal[d.ID]
		if b <= 0 {
			continue
		}
		if money == 0 {
			s.NextDebt = &Target{Ref: d.ID, Name: d.Name, Cents: b, RateBP: d.RateBP}
			return
		}
		x := min(money, b)
		s.Alloc = append(s.Alloc, Alloc{Ref: d.ID, Name: d.Name, RateBP: d.RateBP, Cents: x,
			Before: b, After: b - x, Whole: max(d.Original, b)})
		bal[d.ID] -= x
		money -= x
	}
}

func (c *calc) extraLogged(occ string) bool {
	for i := range c.Entries {
		if c.Entries[i].Kind == EntryExtra && c.Entries[i].Occ == occ {
			return true
		}
	}
	return false
}

// sends returns this payday's unsent money (nil when there is none) and the running
// total for the next payday.
func (c *calc) sends() (ready *Send, next Send) {
	bal := map[string]int64{}
	for id, b := range c.Balances {
		bal[id] = b.Cents
	}
	xfer := c.open(c.transfers(c.from))
	balance := c.bal(AccountBills)
	if c.from.Date >= c.Plan.Start && !c.extraLogged(c.from.Occ) {
		if r := c.send(c.from, c.to.Date, balance, nil, xfer); r.Cents > 0 {
			c.allocate(&r, bal)
			ready = &r
		}
	}
	next = c.send(c.to, c.cutoff, balance, c.open(c.paychecks(c.to)), append(xfer, c.open(c.transfers(c.to))...))
	if ready != nil {
		// Assume today's money is sent, so it isn't promised twice.
		sum := next.Cents - next.Shortfall - ready.Cents
		next.Lines = append(next.Lines, Line{"Ready to send now", -ready.Cents})
		next.Cents, next.Shortfall = max(sum, 0), max(-sum, 0)
	}
	c.allocate(&next, bal)
	return ready, next
}

// low finds the lowest end-of-day Bills balance from today until the payday after next.
// Rent that hasn't arrived isn't counted.
func (c *calc) low(ready *Send, next *Send) (int64, string) {
	day := map[string]int64{}
	add := func(date string, cents int64) { day[max(date, c.Today)] += cents }
	for _, b := range c.openBills(c.cutoff) {
		add(b.date, -b.cents)
	}
	add(c.from.Date, -total(c.open(c.transfers(c.from))))
	if ready != nil {
		add(c.Today, -ready.Cents)
	}
	add(c.to.Date, total(c.open(c.paychecks(c.to)))-total(c.open(c.transfers(c.to)))-next.Cents)

	run := c.bal(AccountBills) + day[c.Today]
	low, on := run, c.Today
	for d := addDays(c.Today, 1); d < c.cutoff; d = addDays(d, 1) {
		if run += day[d]; run < low {
			low, on = run, d
		}
	}
	return low, on
}

func ptr(v int64) *int64 { return &v }

// row turns an expected item into a goal-vs-actual row.
func (c *calc) row(u unpaid) Row {
	r := Row{Kind: u.kind, Ref: u.ref, Occ: u.occ, Name: u.name, Date: u.date, Plan: ptr(u.cents)}
	if e := c.done[key(u.kind, u.ref, u.occ)]; e != nil {
		diff := e.Cents - u.cents
		r.Date, r.Actual, r.Diff, r.EntryID, r.TxID, r.Status = e.Date, ptr(e.Cents), ptr(diff), e.ID, e.TxID, StatusOK
		if diff > c.Plan.Rules.Tolerance {
			r.Status = StatusOver
		} else if diff < -c.Plan.Rules.Tolerance {
			r.Status = StatusUnder
		}
		return r
	}
	switch {
	case u.date > c.Today:
		r.Status = StatusUpcoming
	case u.date >= addDays(c.Today, -graceDays):
		r.Status = StatusDue
	default:
		r.Status = StatusMissing
	}
	return r
}

func (c *calc) rent(m month) unpaid {
	return unpaid{EntryRent, "", m.String(), "Rental income", m.on(c.Plan.Rent.Day), c.Plan.Rent.Cents}
}

func (c *calc) rentDue(from, before string) []unpaid {
	var out []unpaid
	if c.Plan.Rent.Cents == 0 {
		return nil
	}
	for m := monthOf(from); m <= monthOf(before); m++ {
		if u := c.rent(m); u.date >= from && u.date >= c.Plan.Start && u.date < before {
			out = append(out, u)
		}
	}
	return out
}

func (c *calc) groups(ready *Send) []Group {
	in := Group{Title: "Money in"}
	for _, u := range c.paychecks(c.from) {
		in.Rows = append(in.Rows, c.row(u))
	}
	for _, u := range c.rentDue(c.from.Date, c.to.Date) {
		r := c.row(u)
		r.Note = "held for " + c.Plan.bill(c.Plan.Rent.BillID).Name
		in.Rows = append(in.Rows, r)
	}
	move := Group{Title: "Transfers and giving"}
	for _, u := range c.transfers(c.from) {
		move.Rows = append(move.Rows, c.row(u))
	}
	for i := range c.Entries {
		e := &c.Entries[i]
		if e.Kind == EntryExtra && e.Occ == c.from.Occ {
			diff := e.Cents - e.Planned
			r := Row{Kind: e.Kind, Ref: e.Ref, Occ: e.Occ, Name: "Extra to " + c.accountName(e.Ref), Date: e.Date,
				Plan: ptr(e.Planned), Actual: ptr(e.Cents), Diff: ptr(diff), Status: StatusOK, EntryID: e.ID, TxID: e.TxID}
			if diff > c.Plan.Rules.Tolerance {
				r.Status = StatusOver
			} else if diff < -c.Plan.Rules.Tolerance {
				r.Status = StatusUnder
			}
			move.Rows = append(move.Rows, r)
		}
	}
	if ready != nil {
		for _, a := range ready.Alloc {
			move.Rows = append(move.Rows, Row{Kind: EntryExtra, Ref: a.Ref, Occ: c.from.Occ, Name: "Extra to " + a.Name,
				Date: c.from.Date, Plan: ptr(a.Cents), Status: StatusDue})
		}
	}
	bills := Group{Title: "Bills"}
	for _, u := range c.billsDue(c.from.Date, c.to.Date) {
		bills.Rows = append(bills.Rows, c.row(u))
	}
	late := Group{Title: "Still open from earlier"}
	for _, u := range c.openBills(c.from.Date) {
		late.Rows = append(late.Rows, c.row(u))
	}
	extra := Group{Title: "Not in the plan"}
	for i := range c.Entries {
		e := &c.Entries[i]
		if e.Date < c.from.Date || e.Date >= max(c.to.Date, addDays(c.Today, 1)) {
			continue
		}
		switch e.Kind {
		case EntryCharge, EntryDeposit:
			r := Row{Kind: e.Kind, Name: e.Name, Date: e.Date, Actual: ptr(e.Cents),
				Diff: ptr(e.Cents), Status: StatusUnplanned, EntryID: e.ID, TxID: e.TxID}
			if e.Kind == EntryDeposit {
				r.Note = "money in"
			}
			extra.Rows = append(extra.Rows, r)
		case EntryMove:
			move.Rows = append(move.Rows, Row{Kind: e.Kind, Ref: e.Ref, Name: "Irregular fund to " + c.accountName(e.Ref),
				Date: e.Date, Plan: ptr(e.Cents), Actual: ptr(e.Cents), Diff: ptr(0), Status: StatusOK, EntryID: e.ID})
		}
	}
	out := []Group{}
	for _, g := range []Group{late, in, move, bills, extra} {
		if len(g.Rows) > 0 {
			out = append(out, g)
		}
	}
	return out
}

func (c *calc) accountName(id string) string {
	if id == AccountEmergency {
		return "Emergency fund"
	}
	if d := c.Plan.debt(id); d != nil {
		return d.Name
	}
	return "a removed debt"
}

// settle lists what should have happened by today but isn't recorded, plus paychecks due
// within three days, since those can land early.
func (c *calc) settle() []Row {
	out := []Row{}
	add := func(xs []unpaid, by string) {
		for _, u := range c.open(xs) {
			if u.date <= by {
				out = append(out, c.row(u))
			}
		}
	}
	add(c.paychecks(c.to), addDays(c.Today, 3))
	add(c.rentDue(max(c.Plan.Start, addDays(c.Today, -45)), addDays(c.Today, 1)), c.Today)
	add(c.transfers(c.from), c.Today)
	add(c.transfers(c.to), c.Today)
	add(c.openBills(addDays(c.Today, 1)), c.Today)
	return out
}

func (c *calc) stale(id string) bool {
	b := c.Balances[id]
	return b.AsOf == "" || b.AsOf < addDays(c.Today, -staleDays)
}

func (c *calc) debts(first int64) []DebtView {
	payoff := c.payoffs(first)
	order := c.order()
	out := []DebtView{}
	for i := range c.Plan.Debts {
		d := &c.Plan.Debts[i]
		b := c.Balances[d.ID]
		v := DebtView{ID: d.ID, Name: d.Name, Kind: d.Kind, Cents: b.Cents, Original: max(d.Original, b.Cents),
			RateBP: d.RateBP, Payment: d.Payment, Extra: d.Extra, Target: len(order) > 0 && order[0] == d,
			Payoff: payoff[d.ID], PaidOffOn: b.PaidOffOn, AsOf: b.AsOf, Stale: b.Cents > 0 && c.stale(d.ID), Bank: b.Bank}
		if v.Original > 0 {
			v.Pct = (v.Original - b.Cents) * 100 / v.Original
		}
		bill := c.Plan.bill(d.BillID)
		if bill != nil && b.Cents > 0 {
			db := &DebtBill{Name: bill.Name, Cents: bill.Cents, Auto: d.Auto,
				Principal: min(b.Cents, principal(d, b.Cents, bill.Cents))}
			for _, u := range c.openBills(addDays(c.Today, 63)) {
				if u.ref == bill.ID {
					db.Due = u.date
					break
				}
			}
			v.Bill = db
		}
		if d.Kind == DebtPromo && b.Cents > 0 {
			v.Promo = c.promo(d, bill, b.Cents)
		}
		out = append(out, v)
	}
	return out
}

// promo counts the payments left before the promo ends and what each would need to be.
func (c *calc) promo(d *Debt, bill *Bill, balance int64) *Promo {
	p := &Promo{Ends: d.PromoEnd}
	if d.PromoEnd >= c.Today {
		if bill != nil {
			for _, u := range c.open(c.billsDue(c.Plan.Start, addDays(d.PromoEnd, 1))) {
				if u.ref == bill.ID {
					p.Payments++
				}
			}
		} else {
			p.Payments = int64(monthOf(d.PromoEnd) - monthOf(c.Today))
		}
	}
	p.Left = max(0, balance-d.Payment*p.Payments)
	p.Needed = balance
	if p.Payments > 0 {
		p.Needed = (balance + p.Payments - 1) / p.Payments
	}
	return p
}

// payoffs runs the plan forward payday by payday to estimate when each debt ends. Extra
// money is first on the next payday, then the plan's usual surplus, which grows as debts
// end. Interest accrues twice a month.
func (c *calc) payoffs(first int64) map[string]string {
	const maxPaydays = 50 * 24
	out := map[string]string{}
	bal := map[string]int64{}
	open := 0
	var spare int64 // one month's surplus
	for _, x := range c.Plan.Paychecks {
		spare += 2 * x.Cents
	}
	for _, x := range c.transfers(Payday{Date: "9999-01-01", Occ: "/1"}) {
		spare -= x.cents
	}
	for _, x := range c.transfers(Payday{Date: "9999-01-01", Occ: "/2"}) {
		spare -= x.cents
	}
	spare += c.Plan.Rent.Cents
	for i := range c.Plan.Bills {
		b := &c.Plan.Bills[i]
		if d := c.Plan.debtPaidBy(b.ID); d == nil || !c.paidOff(d) {
			spare -= b.Cents
		}
	}
	for i := range c.Plan.Debts {
		if d := &c.Plan.Debts[i]; c.bal(d.ID) > 0 {
			bal[d.ID] = c.bal(d.ID)
			open++
		}
	}
	order := c.order()
	need := int64(0)
	if c.Plan.Rules.EmergencyFirst {
		need = max(0, c.Plan.Emergency.Target-c.bal(AccountEmergency))
	}
	for n := 0; n < maxPaydays && open > 0; n++ {
		pd := c.pd(c.cur + 1 + n)
		pool := first
		if n > 0 {
			pool = max(0, half(spare, pd.Occ))
		}
		pay := func(d *Debt, cents int64) int64 {
			x := min(cents, bal[d.ID])
			bal[d.ID] -= x
			if bal[d.ID] <= 0 && x > 0 {
				out[d.ID] = pd.Date
				open--
				if d.BillID != "" {
					spare += d.Payment * c.Plan.Rules.SplitPct / 100
				}
			}
			return x
		}
		for i := range c.Plan.Debts {
			d := &c.Plan.Debts[i]
			if bal[d.ID] <= 0 {
				continue
			}
			bal[d.ID] += divRound(bal[d.ID]*d.RateBP, 24*10000)
			if strings.HasSuffix(pd.Occ, "/2") {
				pay(d, d.Payment)
			}
			if bal[d.ID] > 4*maxCents {
				return out // growing without end; stop before the numbers overflow
			}
		}
		x := min(pool, need)
		need, pool = need-x, pool-x
		for _, d := range order {
			if pool > 0 && bal[d.ID] > 0 {
				pool -= pay(d, pool)
			}
		}
	}
	return out
}

func (c *calc) funds() []FundView {
	one := func(id, name, kind string, target int64, tracked bool) FundView {
		b := c.Balances[id]
		return FundView{ID: id, Name: name, Kind: kind, Cents: b.Cents, Target: target, Tracked: tracked, AsOf: b.AsOf, Stale: c.stale(id), Bank: b.Bank, Available: b.Available}
	}
	out := []FundView{one(AccountEmergency, "Emergency", "", c.Plan.Emergency.Target, false),
		one(AccountIrregular, "Irregular", "", c.Plan.Irregular.Target, false)}
	out[1].Trigger = c.Plan.Irregular.Trigger
	for _, f := range c.Plan.Funds {
		out = append(out, one(f.ID, f.Name, f.Kind, f.Target, true))
	}
	return out
}

// Compute works out everything on the Finance board.
func Compute(in Input) Summary {
	c := newCalc(in)
	ready, next := c.sends()
	first := next.Cents
	if ready != nil {
		first += ready.Cents
	}
	s := Summary{Today: in.Today, Ready: ready, Next: next, Groups: c.groups(ready), Settle: c.settle(),
		Debts: c.debts(first), Funds: c.funds(), BalancesAsOf: in.Balances[AccountBills].AsOf}
	s.Period = Period{Start: c.from, Next: c.to, Following: c.after, Bills: c.bal(AccountBills),
		Bank: in.Balances[AccountBills].Bank, Available: in.Balances[AccountBills].Available, Awaiting: in.Balances[AccountBills].Awaiting}
	s.Period.HeldRent, _ = c.heldRent()
	for i := range in.Entries {
		if e := &in.Entries[i]; e.Kind == EntryExtra && e.Occ == c.from.Occ && e.Ref != AccountEmergency {
			s.Period.ExtraSent += e.Cents
		}
	}
	s.Period.Low, s.Period.LowOn = c.low(ready, &next)
	s.Period.LowFloor = s.Period.Low < in.Plan.Rules.Floor
	if o, ir := c.order(), in.Plan.Irregular; len(o) > 0 && ir.Trigger > 0 && ir.Move > 0 && c.bal(AccountIrregular) >= ir.Trigger {
		s.Suggest = &Suggestion{Ref: o[0].ID, Name: o[0].Name,
			Cents: min(ir.Move, c.bal(AccountIrregular), c.bal(o[0].ID))}
	}
	return s
}

// Day is one calendar item. Type is "bill", "in" or "move" (a transfer to make). Cents is
// nil when the amount isn't known until payday.
type Day struct {
	Date  string `json:"date"`
	Type  string `json:"type"`
	Name  string `json:"name"`
	Cents *int64 `json:"cents"`
	Note  string `json:"note"`
}

// Calendar lists a month's items ("2026-12") by date.
func Calendar(in Input, ym string) []Day {
	c := newCalc(in)
	ready, next := c.sends()
	m := monthOf(ym + "-01")
	from, before := m.on(1), (m + 1).on(1)
	out := []Day{}
	add := func(typ string, xs []unpaid, paid, open string) {
		for _, u := range xs {
			r := c.row(u)
			d := Day{Date: r.Date, Type: typ, Name: u.name, Cents: r.Plan, Note: open}
			if r.Actual != nil {
				d.Cents, d.Note = r.Actual, paid
			} else if r.Status == StatusMissing {
				d.Note = "missing"
			}
			if u.kind == EntryBill {
				if debt := in.Plan.debtPaidBy(u.ref); debt != nil {
					d.Note += " · pays down " + debt.Name
				}
			}
			out = append(out, d)
		}
	}
	// Look a month either side: something paid early or late shows on the day it happened.
	add("bill", c.billsDue(addDays(from, -31), addDays(before, 31)), "paid", "due")
	add("in", c.rentDue(addDays(from, -31), addDays(before, 31)), "received", "expected, not counted until it arrives")
	for n := int(m)*2 - 1; n <= int(m)*2+2; n++ {
		p := c.pd(n)
		add("in", c.paychecks(p), "received", "expected")
		add("move", c.transfers(p), "done", "you make this transfer")
		var s *Send
		switch {
		case p.Occ == c.to.Occ:
			s = &next
		case p.Occ == c.from.Occ && ready != nil:
			s = ready
		case p.Date > c.to.Date:
			out = append(out, Day{Date: p.Date, Type: "move", Name: "Extra to debt", Note: "worked out by payday"})
		}
		if s != nil {
			for _, a := range s.Alloc {
				out = append(out, Day{Date: p.Date, Type: "move", Name: "Extra to " + a.Name, Cents: ptr(a.Cents), Note: "you make this transfer"})
			}
		}
	}
	for i := range in.Entries {
		e := &in.Entries[i]
		switch e.Kind {
		case EntryExtra:
			out = append(out, Day{Date: e.Date, Type: "move", Name: "Extra to " + c.accountName(e.Ref), Cents: ptr(e.Cents), Note: "done"})
		case EntryMove:
			out = append(out, Day{Date: e.Date, Type: "move", Name: "Irregular fund to " + c.accountName(e.Ref), Cents: ptr(e.Cents), Note: "done"})
		case EntryDeposit:
			out = append(out, Day{Date: e.Date, Type: "in", Name: e.Name, Cents: ptr(e.Cents), Note: "not in the plan"})
		case EntryCharge:
			out = append(out, Day{Date: e.Date, Type: "bill", Name: e.Name, Cents: ptr(e.Cents), Note: "not in the plan"})
		}
	}
	out = slices.DeleteFunc(out, func(d Day) bool { return d.Date < from || d.Date >= before })
	slices.SortStableFunc(out, func(a, b Day) int { return strings.Compare(a.Date, b.Date) })
	return out
}

// OpenBills lists unpaid bills due within some days from today, overdue ones included,
// and their total.
func OpenBills(in Input, days int) ([]Row, int64) {
	c := newCalc(in)
	open := c.openBills(addDays(in.Today, days+1))
	out := []Row{}
	for _, u := range open {
		out = append(out, c.row(u))
	}
	return out, total(open)
}
