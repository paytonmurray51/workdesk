// Package finance holds the Finance board's money rules. It is pure: no database, network
// or clock, and every amount is an integer number of cents. The dashboard and the MCP
// tools both call Compute, so they can't disagree.
package finance

import (
	"fmt"
	"regexp"
	"strings"
)

// Built-in accounts. Debts and extra funds use their own ids as account names.
const (
	AccountBills     = "bills"
	AccountEmergency = "emergency"
	AccountIrregular = "irregular"
)

// Transfer kinds.
const (
	KindSpending  = "spending"
	KindIrregular = "irregular"
	KindGiving    = "giving"
	KindOther     = "other"
)

// Debt kinds. Cards are paid by highest rate, loans in the order they're listed, and a
// promo card only ever gets its fixed payment.
const (
	DebtCard     = "card"
	DebtPromo    = "promo"
	DebtLoan     = "loan"
	DebtMortgage = "mortgage"
)

// Second payday modes.
const (
	SecondLastBusinessDay = "last_business_day"
	SecondDayOfMonth      = "day"
)

// Plan is everything editable in the plan editor.
type Plan struct {
	// Start is the first day the board tracks. Set by the server on the first save.
	Start     string     `json:"start"`
	Paydays   Paydays    `json:"paydays"`
	Paychecks []Paycheck `json:"paychecks"`
	Transfers []Transfer `json:"transfers"`
	Rent      Rent       `json:"rent"`
	Bills     []Bill     `json:"bills"`
	Debts     []Debt     `json:"debts"` // loans get extra payments in this order
	Emergency Emergency  `json:"emergency"`
	Irregular Irregular  `json:"irregular"`
	Funds     []Fund     `json:"funds"` // tracked only
	Rules     Rules      `json:"rules"`
}

type Paydays struct {
	FirstDay  int    `json:"first_day"`
	Second    string `json:"second"`
	SecondDay int    `json:"second_day"`
}

// Since on paychecks, transfers and bills is the first day an item counts, so adding one
// later doesn't make earlier months look unpaid. The server sets it. Match is text in the
// bank's transaction name that identifies the item.
type Paycheck struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Cents int64  `json:"cents"`
	Since string `json:"since"`
	Match string `json:"match,omitempty"`
}

type Transfer struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Cents int64  `json:"cents"`
	Since string `json:"since"`
	Match string `json:"match,omitempty"`
}

// Rent is income held for one bill (the mortgage). Zero cents turns it off.
type Rent struct {
	Cents  int64  `json:"cents"`
	Day    int    `json:"day"`
	BillID string `json:"bill_id"`
	Match  string `json:"match,omitempty"`
}

type Bill struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Cents int64  `json:"cents"`
	Day   int    `json:"day"`
	Since string `json:"since"`
	Match string `json:"match,omitempty"`
}

type Debt struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Original int64  `json:"original_cents"`
	RateBP   int64  `json:"rate_bp"`       // hundredths of a percent: 24.99% is 2499
	Payment  int64  `json:"payment_cents"` // monthly; principal and interest only
	BillID   string `json:"bill_id"`       // the calendar bill that pays it
	Extra    bool   `json:"extra"`         // may get extra payments
	Auto     bool   `json:"auto"`          // paying the bill lowers the balance
	PromoEnd string `json:"promo_end"`
}

type Emergency struct {
	Target int64 `json:"target_cents"`
}

type Irregular struct {
	Target  int64 `json:"target_cents"`
	Trigger int64 `json:"trigger_cents"`
	Move    int64 `json:"move_cents"`
}

type Fund struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Target int64  `json:"target_cents"`
}

type Rules struct {
	Floor          int64 `json:"floor_cents"`
	Tolerance      int64 `json:"tolerance_cents"`
	SplitPct       int64 `json:"split_pct"` // share of a paid-off debt's payment that goes to the next debt
	EmergencyFirst bool  `json:"emergency_first"`
}

// Default is the empty plan the editor starts from.
func Default() Plan {
	return Plan{
		Paydays:   Paydays{FirstDay: 15, Second: SecondDayOfMonth, SecondDay: 30},
		Paychecks: []Paycheck{}, Bills: []Bill{}, Debts: []Debt{}, Funds: []Fund{},
		Transfers: []Transfer{
			{ID: "spending", Name: "Spending", Kind: KindSpending},
			{ID: "irregular", Name: "Irregular fund", Kind: KindIrregular},
			{ID: "giving", Name: "Giving", Kind: KindGiving},
		},
		Rent:  Rent{Day: 1},
		Rules: Rules{SplitPct: 50, EmergencyFirst: true},
	}
}

var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

const maxCents = 100_000_000_00 // $100 million

// Prepare cleans and validates a plan from the editor. Start and Since dates come from
// prev, or from today for anything new; the caller can't set them.
func Prepare(p Plan, prev *Plan, today string) (Plan, error) {
	since := map[string]string{}
	p.Start = today
	if prev != nil {
		p.Start = prev.Start
		for _, x := range prev.Paychecks {
			since["pay/"+x.ID] = x.Since
		}
		for _, x := range prev.Transfers {
			since["move/"+x.ID] = x.Since
		}
		for _, x := range prev.Bills {
			since["bill/"+x.ID] = x.Since
		}
	}
	stamp := func(key string) string {
		if s := since[key]; s != "" {
			return s
		}
		return today
	}
	if p.Paychecks == nil {
		p.Paychecks = []Paycheck{}
	}
	if p.Transfers == nil {
		p.Transfers = []Transfer{}
	}
	if p.Bills == nil {
		p.Bills = []Bill{}
	}
	if p.Debts == nil {
		p.Debts = []Debt{}
	}
	if p.Funds == nil {
		p.Funds = []Fund{}
	}

	var err error
	fail := func(format string, a ...any) {
		if err == nil {
			err = fmt.Errorf(format, a...)
		}
	}
	money := func(what string, c int64) {
		if c < 0 || c > maxCents {
			fail("%s must be between 0 and 100,000,000", what)
		}
	}
	match := func(name string, m *string) {
		*m = strings.TrimSpace(*m)
		if n := len(*m); n > 80 || n > 0 && n < 3 {
			fail("the bank name for %s must be 3 to 80 characters", name)
		}
	}
	seen := map[string]bool{}
	item := func(group, id string, name *string) {
		*name = strings.TrimSpace(*name)
		if *name == "" || len(*name) > 80 {
			fail("every %s needs a name of up to 80 characters", group)
		}
		if !idRE.MatchString(id) {
			fail("%s %q has a bad id", group, *name)
		}
		if seen[group+"/"+id] {
			fail("%s id %q is used twice", group, id)
		}
		seen[group+"/"+id] = true
	}
	if len(p.Paychecks) > 10 || len(p.Transfers) > 20 || len(p.Bills) > 100 || len(p.Debts) > 50 || len(p.Funds) > 50 {
		fail("the plan has too many entries")
	}

	if p.Paydays.FirstDay < 5 || p.Paydays.FirstDay > 20 {
		fail("the first payday must be between day 5 and day 20")
	}
	switch p.Paydays.Second {
	case SecondLastBusinessDay:
	case SecondDayOfMonth:
		if p.Paydays.SecondDay < 25 || p.Paydays.SecondDay > 31 {
			fail("the second payday must be between day 25 and day 31")
		}
	default:
		fail("unknown second payday setting")
	}
	for i := range p.Paychecks {
		x := &p.Paychecks[i]
		item("paycheck", x.ID, &x.Name)
		money(x.Name, x.Cents)
		x.Since = stamp("pay/" + x.ID)
		match(x.Name, &x.Match)
	}
	for i := range p.Transfers {
		x := &p.Transfers[i]
		item("transfer", x.ID, &x.Name)
		money(x.Name, x.Cents)
		x.Since = stamp("move/" + x.ID)
		match(x.Name, &x.Match)
		switch x.Kind {
		case KindOther:
		case KindSpending, KindIrregular, KindGiving:
			if seen["kind/"+x.Kind] {
				fail("only one %s transfer is allowed", x.Kind)
			}
			seen["kind/"+x.Kind] = true
		default:
			fail("%s has an unknown type", x.Name)
		}
	}
	for i := range p.Bills {
		x := &p.Bills[i]
		item("bill", x.ID, &x.Name)
		money(x.Name, x.Cents)
		if x.Day < 1 || x.Day > 31 {
			fail("%s needs a due day between 1 and 31", x.Name)
		}
		x.Since = stamp("bill/" + x.ID)
		match(x.Name, &x.Match)
	}
	money("rental income", p.Rent.Cents)
	match("rental income", &p.Rent.Match)
	if p.Rent.Cents > 0 {
		if p.Rent.Day < 1 || p.Rent.Day > 31 {
			fail("rental income needs a day between 1 and 31")
		}
		if !seen["bill/"+p.Rent.BillID] {
			fail("pick the bill that rental income is held for")
		}
	} else {
		p.Rent.BillID = ""
	}
	paidBy := map[string]bool{}
	for i := range p.Debts {
		x := &p.Debts[i]
		item("account", x.ID, &x.Name)
		money(x.Name, x.Original)
		money(x.Name, x.Payment)
		if x.RateBP < 0 || x.RateBP > 10000 {
			fail("%s needs a rate between 0 and 100%%", x.Name)
		}
		if x.BillID != "" {
			if !seen["bill/"+x.BillID] {
				fail("%s is linked to a bill that isn't in the plan", x.Name)
			}
			if paidBy[x.BillID] {
				fail("a bill can pay only one debt; check %s", x.Name)
			}
			paidBy[x.BillID] = true
		}
		switch x.Kind {
		case DebtCard, DebtLoan, DebtMortgage:
			x.PromoEnd = ""
		case DebtPromo:
			x.Extra = false
			if !ValidDate(x.PromoEnd) {
				fail("%s needs the date its promo ends", x.Name)
			}
		default:
			fail("%s has an unknown type", x.Name)
		}
	}
	for i := range p.Funds {
		x := &p.Funds[i]
		item("account", x.ID, &x.Name)
		money(x.Name, x.Target)
		if x.Kind = strings.TrimSpace(x.Kind); len(x.Kind) > 40 {
			fail("%s has a type that is too long", x.Name)
		}
	}
	for _, id := range []string{AccountBills, AccountEmergency, AccountIrregular} {
		if seen["account/"+id] {
			fail("%q is a reserved id", id)
		}
	}
	money("the Emergency target", p.Emergency.Target)
	money("the Irregular target", p.Irregular.Target)
	money("the Irregular trigger", p.Irregular.Trigger)
	money("the Irregular move", p.Irregular.Move)
	money("the floor", p.Rules.Floor)
	money("the over/under limit", p.Rules.Tolerance)
	if p.Rules.SplitPct < 0 || p.Rules.SplitPct > 100 {
		fail("the share for the next debt must be between 0 and 100%%")
	}
	return p, err
}

// SetMatch sets the bank text for a paycheck, rent, transfer or bill, and reports whether
// the plan has that item.
func (p *Plan) SetMatch(kind, ref, text string) bool {
	switch kind {
	case EntryPaycheck:
		for i := range p.Paychecks {
			if p.Paychecks[i].ID == ref {
				p.Paychecks[i].Match = text
				return true
			}
		}
	case EntryTransfer:
		for i := range p.Transfers {
			if p.Transfers[i].ID == ref {
				p.Transfers[i].Match = text
				return true
			}
		}
	case EntryBill:
		if b := p.bill(ref); b != nil {
			b.Match = text
			return true
		}
	case EntryRent:
		p.Rent.Match = text
		return p.Rent.Cents > 0
	}
	return false
}

// Removed names what next would drop from p.
func (p *Plan) Removed(next *Plan) []string {
	keep := map[string]bool{}
	list := func(q *Plan, f func(key, name string)) {
		for _, x := range q.Paychecks {
			f("paycheck/"+x.ID, x.Name)
		}
		for _, x := range q.Transfers {
			f("transfer/"+x.ID, x.Name)
		}
		for _, x := range q.Bills {
			f("bill/"+x.ID, x.Name)
		}
		for _, x := range q.Debts {
			f("account/"+x.ID, x.Name)
		}
		for _, x := range q.Funds {
			f("account/"+x.ID, x.Name)
		}
	}
	list(next, func(key, _ string) { keep[key] = true })
	var out []string
	list(p, func(key, name string) {
		if !keep[key] {
			out = append(out, name)
		}
	})
	return out
}

// HasAccount reports whether id is a balance the plan tracks.
func (p *Plan) HasAccount(id string) bool {
	if id == AccountBills || id == AccountEmergency || id == AccountIrregular {
		return true
	}
	for _, f := range p.Funds {
		if f.ID == id {
			return true
		}
	}
	return p.debt(id) != nil
}

func (p *Plan) debt(id string) *Debt {
	for i := range p.Debts {
		if p.Debts[i].ID == id {
			return &p.Debts[i]
		}
	}
	return nil
}

func (p *Plan) bill(id string) *Bill {
	for i := range p.Bills {
		if p.Bills[i].ID == id {
			return &p.Bills[i]
		}
	}
	return nil
}

// debtPaidBy returns the debt a bill pays, or nil.
func (p *Plan) debtPaidBy(billID string) *Debt {
	for i := range p.Debts {
		if billID != "" && p.Debts[i].BillID == billID {
			return &p.Debts[i]
		}
	}
	return nil
}
