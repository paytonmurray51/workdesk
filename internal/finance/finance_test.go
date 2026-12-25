package finance

import (
	"strings"
	"testing"
)

// All amounts here are made up.

func bills(b int64) map[string]Balance {
	return map[string]Balance{AccountBills: {Cents: b, AsOf: "2026-12-24"}}
}

// simple is a one-paycheck plan tracked since Dec 16, 2026, with today Dec 24.
func simple(billCents int64) Plan {
	p := Default()
	p.Start = "2026-12-16"
	p.Paychecks = []Paycheck{{ID: "p", Name: "Pay", Cents: 5000_00, Since: p.Start}}
	p.Transfers = []Transfer{{ID: "s", Name: "All transfers", Kind: KindOther, Cents: 1450_00, Since: p.Start}}
	p.Bills = []Bill{{ID: "b", Name: "Bills", Cents: billCents, Day: 5, Since: p.Start}}
	p.Rules.Floor = 500_00
	return p
}

func TestAmountToSend(t *testing.T) {
	t.Run("rent expected later is not counted", func(t *testing.T) {
		p := simple(2900_00)
		p.Bills = append(p.Bills, Bill{ID: "mort", Name: "Mortgage", Cents: 0, Day: 20, Since: p.Start})
		p.Rent = Rent{Cents: 2000_00, Day: 28, BillID: "mort"}
		s := Compute(Input{Plan: p, Balances: bills(500_00), Today: "2026-12-24"})
		if s.Next.Cents != 650_00 || s.Next.Shortfall != 0 {
			t.Fatalf("send = %d short %d, want 65000", s.Next.Cents, s.Next.Shortfall)
		}
	})
	held := func(mortDay int) Summary {
		p := simple(3250_00)
		p.Bills = append(p.Bills, Bill{ID: "mort", Name: "Mortgage", Cents: 2000_00, Day: mortDay, Since: p.Start})
		p.Rent = Rent{Cents: 2000_00, Day: 22, BillID: "mort"}
		return Compute(Input{Plan: p, Balances: bills(2500_00), Today: "2026-12-24",
			Entries: []Entry{{ID: 1, Kind: EntryRent, Occ: "2026-12", Date: "2026-12-22", Cents: 2000_00},
				{ID: 2, Kind: EntryBill, Ref: "mort", Occ: "2026-12", Date: "2026-12-20", Cents: 2000_00}}})
	}
	t.Run("held rent with the mortgage in the window", func(t *testing.T) {
		s := held(1)
		if s.Next.Cents != 300_00 {
			t.Fatalf("send = %d, want 30000", s.Next.Cents)
		}
		if s.Period.HeldRent != 2000_00 {
			t.Fatalf("held = %d", s.Period.HeldRent)
		}
	})
	t.Run("held rent stays reserved when the mortgage is later", func(t *testing.T) {
		// Same money either way: the bill, or the rent held for it, is kept back.
		if s := held(20); s.Next.Cents != 300_00 {
			t.Fatalf("send = %d, want 30000", s.Next.Cents)
		}
	})
	t.Run("shortfall instead of a negative amount", func(t *testing.T) {
		s := Compute(Input{Plan: simple(4000_00), Balances: bills(500_00), Today: "2026-12-24"})
		if s.Next.Cents != 0 || s.Next.Shortfall != 450_00 || len(s.Next.Alloc) != 0 {
			t.Fatalf("next = %+v", s.Next)
		}
	})
}

// full is the approved mockup's plan.
func full() (Plan, map[string]Balance) {
	p := Default()
	p.Paydays.Second = SecondLastBusinessDay // as in the mockup
	p.Start = "2026-12-15"
	st := p.Start
	p.Paychecks = []Paycheck{{"p1", "Paycheck 1", 2600_00, st, ""}, {"p2", "Paycheck 2", 1600_00, st, ""}}
	p.Transfers = []Transfer{{"spending", "Spending", KindSpending, 900_00, st, ""},
		{"irregular", "Irregular fund", KindIrregular, 250_00, st, ""}, {"giving", "Giving", KindGiving, 420_00, st, ""}}
	for _, b := range []struct {
		id    string
		day   int
		cents int64
	}{{"mort", 1, 1850_00}, {"smin", 3, 95_00}, {"elec", 5, 95_00}, {"phone", 7, 90_00}, {"ridge", 8, 200_00}, {"hmin", 9, 45_00},
		{"water", 11, 62_00}, {"gas", 16, 85_00}, {"stud", 18, 220_00}, {"net", 26, 75_00}, {"car", 28, 148_00}, {"auto", 30, 310_00}} {
		p.Bills = append(p.Bills, Bill{ID: b.id, Name: b.id, Cents: b.cents, Day: b.day, Since: st})
	}
	p.Rent = Rent{Cents: 1600_00, Day: 22, BillID: "mort"}
	p.Debts = []Debt{
		{ID: "harbor", Name: "Harbor Card", Kind: DebtCard, Original: 2400_00, RateBP: 1949, Payment: 45_00, BillID: "hmin", Extra: true, Auto: true},
		{ID: "summit", Name: "Summit Card", Kind: DebtCard, Original: 6000_00, RateBP: 2499, Payment: 95_00, BillID: "smin", Extra: true, Auto: true},
		{ID: "ridgec", Name: "Ridge Card", Kind: DebtPromo, Original: 3200_00, Payment: 200_00, BillID: "ridge", Auto: true, PromoEnd: "2027-08-31"},
		{ID: "autol", Name: "Auto loan", Kind: DebtLoan, Original: 14000_00, RateBP: 640, Payment: 310_00, BillID: "auto", Extra: true, Auto: true},
		{ID: "studl", Name: "Student loan", Kind: DebtLoan, Original: 16000_00, RateBP: 510, Payment: 220_00, BillID: "stud", Extra: true, Auto: true},
		{ID: "home", Name: "Home mortgage", Kind: DebtMortgage, Original: 210000_00, RateBP: 525, Payment: 1310_00, BillID: "mort", Auto: true},
	}
	p.Emergency.Target = 10000_00
	p.Irregular = Irregular{Target: 3000_00, Trigger: 2500_00, Move: 1000_00}
	p.Rules.Floor, p.Rules.Tolerance = 500_00, 5_00
	b := map[string]Balance{}
	for id, c := range map[string]int64{AccountBills: 3240_00, AccountEmergency: 10000_00, AccountIrregular: 1920_00,
		"harbor": 1480_00, "summit": 3150_00, "ridgec": 1900_00, "autol": 8400_00, "studl": 11200_00, "home": 186400_00} {
		b[id] = Balance{Cents: c, AsOf: "2026-12-20"}
	}
	return p, b
}

func fullEntries() []Entry {
	return []Entry{
		{ID: 1, Kind: EntryPaycheck, Ref: "p1", Occ: "2026-12/1", Date: "2026-12-15", Cents: 2600_00},
		{ID: 2, Kind: EntryPaycheck, Ref: "p2", Occ: "2026-12/1", Date: "2026-12-15", Cents: 1600_00},
		{ID: 3, Kind: EntryTransfer, Ref: "spending", Occ: "2026-12/1", Date: "2026-12-15", Cents: 900_00},
		{ID: 4, Kind: EntryTransfer, Ref: "irregular", Occ: "2026-12/1", Date: "2026-12-15", Cents: 250_00},
		{ID: 5, Kind: EntryTransfer, Ref: "giving", Occ: "2026-12/1", Date: "2026-12-15", Cents: 420_00},
		{ID: 6, Kind: EntryExtra, Ref: "summit", Occ: "2026-12/1", Date: "2026-12-15", Cents: 1150_00, Planned: 1150_00},
		{ID: 7, Kind: EntryBill, Ref: "gas", Occ: "2026-12", Date: "2026-12-16", Cents: 116_40},
		{ID: 8, Kind: EntryRent, Occ: "2026-12", Date: "2026-12-22", Cents: 1600_00},
		{ID: 9, Kind: EntryCharge, Name: "Hardware store", Date: "2026-12-19", Cents: 46_18},
	}
}

func run(today string, change func(*Input)) Summary {
	p, b := full()
	in := Input{Plan: p, Balances: b, Entries: fullEntries(), Today: today}
	if change != nil {
		change(&in)
	}
	return Compute(in)
}

func debtView(t *testing.T, s Summary, id string) DebtView {
	t.Helper()
	for _, d := range s.Debts {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("no debt %s", id)
	return DebtView{}
}

func rowOf(s Summary, name string) *Row {
	for _, g := range s.Groups {
		for i := range g.Rows {
			if g.Rows[i].Name == name {
				return &g.Rows[i]
			}
		}
	}
	return nil
}

func TestMockupNumbers(t *testing.T) {
	s := run("2026-12-24", nil)
	if s.Period.Start.Date != "2026-12-15" || s.Period.Next.Date != "2026-12-31" || s.Period.Following.Date != "2027-01-15" {
		t.Fatalf("period = %+v", s.Period)
	}
	// The unpaid student loan bill from the 18th is still subtracted.
	if s.Next.Cents != 2180_00 || s.Ready != nil {
		t.Fatalf("next = %+v ready = %+v", s.Next, s.Ready)
	}
	a := s.Next.Alloc
	if len(a) != 1 || a[0].Ref != "summit" || a[0].Before != 3150_00 || a[0].After != 970_00 || s.Next.NextDebt.Ref != "harbor" {
		t.Fatalf("alloc = %+v next debt = %+v", a, s.Next.NextDebt)
	}
	if s.Period.Low != 500_00 || s.Period.LowOn != "2027-01-11" || s.Period.LowFloor {
		t.Fatalf("low = %d on %s", s.Period.Low, s.Period.LowOn)
	}
	if s.Period.ExtraSent != 1150_00 || s.Period.HeldRent != 1600_00 {
		t.Fatalf("period = %+v", s.Period)
	}
	for name, want := range map[string]string{"gas": StatusOver, "stud": StatusMissing, "net": StatusUpcoming,
		"Hardware store": StatusUnplanned, "Paycheck 1": StatusOK, "Extra to Summit Card": StatusOK} {
		if r := rowOf(s, name); r == nil || r.Status != want {
			t.Errorf("%s = %+v, want %s", name, r, want)
		}
	}
	if s.Suggest != nil {
		t.Errorf("suggested a move below the trigger: %+v", s.Suggest)
	}
	var sum int64
	for _, l := range s.Next.Lines {
		sum += l.Cents
	}
	if sum != s.Next.Cents {
		t.Errorf("lines add to %d, not %d", sum, s.Next.Cents)
	}
}

func TestEmergencyFirst(t *testing.T) {
	s := run("2026-12-24", func(in *Input) { in.Balances[AccountEmergency] = Balance{Cents: 9200_00} })
	a := s.Next.Alloc
	if len(a) != 2 || !a[0].Fund || a[0].Cents != 800_00 || a[1].Cents != 1380_00 || a[1].After != 1770_00 {
		t.Fatalf("alloc = %+v", a)
	}
}

func TestPaidOffDebt(t *testing.T) {
	s := run("2026-12-24", func(in *Input) { in.Balances["summit"] = Balance{PaidOffOn: "2026-12-15"} })
	// Its $95 bill stops, and $23.75 of the freed payment joins this payday's giving.
	if s.Next.Cents != 2251_25 {
		t.Fatalf("send = %d, want 225125", s.Next.Cents)
	}
	a := s.Next.Alloc
	if len(a) != 2 || a[0].Ref != "harbor" || a[0].After != 0 || a[1].Ref != "autol" || a[1].Cents != 771_25 || s.Next.NextDebt.Ref != "studl" {
		t.Fatalf("alloc = %+v", a)
	}
	// Giving on the payday it was paid off doesn't change after the fact.
	if r := rowOf(s, "Giving"); r.Status != StatusOK || *r.Plan != 420_00 {
		t.Fatalf("giving = %+v", r)
	}
	// An odd cent isn't lost between the two paydays.
	if half(47_51, "2027-01/1")+half(47_51, "2027-01/2") != 47_51 {
		t.Fatal("half loses a cent")
	}
}

func TestDebtOrder(t *testing.T) {
	c := newCalc(Input{Today: "2026-12-24"})
	c.Plan, c.Balances = full()
	names := func() (s string) {
		for _, d := range c.order() {
			s += d.ID + " "
		}
		return
	}
	if got := names(); got != "summit harbor autol studl " {
		t.Fatalf("order = %s", got)
	}
	c.Plan.Debts[3], c.Plan.Debts[4] = c.Plan.Debts[4], c.Plan.Debts[3]
	if got := names(); got != "summit harbor studl autol " {
		t.Fatalf("reordered = %s", got)
	}
}

func TestPeriodSwitchesWhenAllPaychecksLand(t *testing.T) {
	pay := func(ref string) Entry {
		return Entry{Kind: EntryPaycheck, Ref: ref, Occ: "2026-12/2", Date: "2026-12-31", Cents: 1}
	}
	s := run("2026-12-31", nil)
	if s.Period.Next.Date != "2026-12-31" || len(s.Next.Alloc) == 0 {
		t.Fatalf("before landing: %+v", s.Period)
	}
	s = run("2026-12-31", func(in *Input) { in.Entries = append(in.Entries, pay("p1")) })
	if s.Period.Next.Date != "2026-12-31" {
		t.Fatalf("one of two landed: %+v", s.Period)
	}
	// Both landed (one a day early counts too), and the balance now includes them.
	s = run("2026-12-30", func(in *Input) {
		in.Entries = append(in.Entries, pay("p1"), pay("p2"))
		in.Balances[AccountBills] = Balance{Cents: 7440_00}
	})
	if s.Period.Start.Date != "2026-12-31" || s.Period.Next.Date != "2027-01-15" {
		t.Fatalf("both landed: %+v", s.Period)
	}
	// This payday's money is ready now, and is the same amount promised before payday.
	if s.Ready == nil || s.Ready.Cents != 2180_00 {
		t.Fatalf("ready = %+v", s.Ready)
	}
	// The next payday doesn't promise it twice: 4200 pay - 1570 transfers - 675 bills
	// (gas, student, internet, insurance... due Jan 15 to 28).
	if want := int64(4200_00 - 1570_00 - (85_00 + 220_00 + 75_00 + 148_00)); s.Next.Cents != want {
		t.Fatalf("next = %d, want %d", s.Next.Cents, want)
	}
	// Once it's sent, only the next payday remains.
	s = run("2026-12-31", func(in *Input) {
		in.Entries = append(in.Entries, pay("p1"), pay("p2"),
			Entry{Kind: EntryExtra, Ref: "summit", Occ: "2026-12/2", Date: "2026-12-31", Cents: 2180_00, Planned: 2180_00})
		in.Balances[AccountBills] = Balance{Cents: 5260_00}
	})
	if s.Ready != nil || s.Period.ExtraSent != 2180_00 || s.Next.Cents != 2102_00 {
		t.Fatalf("after sending: ready %+v next %d", s.Ready, s.Next.Cents)
	}
}

func TestNewItemsDontLookMissing(t *testing.T) {
	p, b := full()
	p2 := p
	p2.Bills = append(append([]Bill{}, p.Bills...), Bill{ID: "new", Name: "New", Cents: 10_00, Day: 2, Since: "2020-01-01"})
	p2, err := Prepare(p2, &p, "2026-12-24")
	if err != nil {
		t.Fatal(err)
	}
	if got := p2.Bills[len(p2.Bills)-1].Since; got != "2026-12-24" {
		t.Fatalf("since = %s", got)
	}
	s := Compute(Input{Plan: p2, Balances: b, Entries: fullEntries(), Today: "2026-12-24"})
	for _, r := range s.Settle {
		if r.Name == "New" {
			t.Fatalf("new bill is already late: %+v", r)
		}
	}
	if s.Next.Cents != 2170_00 {
		t.Fatalf("send = %d", s.Next.Cents)
	}
}

func TestPaydays(t *testing.T) {
	last := Paydays{FirstDay: 15, Second: SecondLastBusinessDay}
	thirtieth := Paydays{FirstDay: 15, Second: SecondDayOfMonth, SecondDay: 30}
	for _, c := range []struct {
		p           Paydays
		ym          string
		first, then string
	}{
		{last, "2026-12-01", "2026-12-15", "2026-12-31"},
		{last, "2027-01-01", "2027-01-15", "2027-01-29"}, // the 31st is a Sunday
		{last, "2027-02-01", "2027-02-12", "2027-02-26"}, // the 15th is Presidents' Day
		{last, "2027-05-01", "2027-05-14", "2027-05-28"}, // the 31st is Memorial Day
		{last, "2027-12-01", "2027-12-15", "2027-12-31"}, // Jan 1 falls on a Saturday
		{thirtieth, "2026-12-01", "2026-12-15", "2026-12-30"},
		{thirtieth, "2027-02-01", "2027-02-12", "2027-02-26"},
		{thirtieth, "2026-08-01", "2026-08-14", "2026-08-28"}, // the 30th is a Sunday
	} {
		n := int(monthOf(c.ym)) * 2
		if a, b := c.p.payday(n).Date, c.p.payday(n+1).Date; a != c.first || b != c.then {
			t.Errorf("%s %s: %s %s, want %s %s", c.ym[:7], c.p.Second, a, b, c.first, c.then)
		}
	}
	for d, want := range map[string]bool{"2026-11-26": true, "2026-07-03": false, "2027-07-05": true, "2026-09-07": true,
		"2026-10-12": true, "2027-01-18": true, "2026-06-19": true, "2026-12-24": false, "2026-05-25": true, "2026-05-18": false} {
		if isHoliday(parse(d)) != want {
			t.Errorf("holiday %s != %v", d, want)
		}
	}
}

func TestDefaultPaydays(t *testing.T) {
	p := Default().Paydays
	n := int(monthOf("2026-12-01")) * 2
	if a, b := p.payday(n).Date, p.payday(n+1).Date; a != "2026-12-15" || b != "2026-12-30" {
		t.Fatalf("default paydays = %s %s", a, b)
	}
}

func TestPromoWarning(t *testing.T) {
	p := debtView(t, run("2026-12-24", nil), "ridgec").Promo
	if p == nil || p.Payments != 8 || p.Left != 300_00 || p.Needed != 237_50 {
		t.Fatalf("promo = %+v", p)
	}
	s := run("2026-12-24", func(in *Input) { in.Balances["ridgec"] = Balance{Cents: 1600_00} })
	if p := debtView(t, s, "ridgec").Promo; p.Left != 0 {
		t.Fatalf("on track but warns: %+v", p)
	}
}

func TestPayoffDates(t *testing.T) {
	s := run("2026-12-24", nil)
	if d := debtView(t, s, "summit"); !d.Target || d.Payoff != "2027-01-15" {
		t.Errorf("summit = %+v", d)
	}
	h, a, st := debtView(t, s, "harbor").Payoff, debtView(t, s, "autol").Payoff, debtView(t, s, "studl").Payoff
	if !(h > "2027-01-01" && h <= a && a < st && st < "2028-01-01") {
		t.Errorf("payoffs harbor %s auto %s student %s", h, a, st)
	}
	// $1,310 a month on $186,400 at 5.25% takes about 18 years and 8 months.
	if d := debtView(t, s, "home"); !strings.HasPrefix(d.Payoff, "2045-") || d.Bill.Principal != 494_50 || d.Bill.Due != "2027-01-01" {
		t.Errorf("home = %+v bill %+v", d, d.Bill)
	}
	s = run("2026-12-24", func(in *Input) { in.Plan.Debts[5].Payment = 100_00 })
	if d := debtView(t, s, "home"); d.Payoff != "" {
		t.Errorf("payment below interest still pays off: %s", d.Payoff)
	}
}

func TestSuggestion(t *testing.T) {
	s := run("2026-12-24", func(in *Input) { in.Balances[AccountIrregular] = Balance{Cents: 2640_00} })
	if s.Suggest == nil || s.Suggest.Ref != "summit" || s.Suggest.Cents != 1000_00 {
		t.Fatalf("suggest = %+v", s.Suggest)
	}
}

func TestEffects(t *testing.T) {
	p, b := full()
	for _, c := range []struct {
		name string
		e    Entry
		want map[string]int64
	}{
		{"mortgage lowers principal only", Entry{Kind: EntryBill, Ref: "mort", Cents: 1850_00}, map[string]int64{AccountBills: -1850_00, "home": -494_50}},
		{"promo has no interest", Entry{Kind: EntryBill, Ref: "ridge", Cents: 200_00}, map[string]int64{AccountBills: -200_00, "ridgec": -200_00}},
		{"plain bill", Entry{Kind: EntryBill, Ref: "elec", Cents: 88_00}, map[string]int64{AccountBills: -88_00}},
		{"irregular transfer fills the fund", Entry{Kind: EntryTransfer, Ref: "irregular", Cents: 250_00}, map[string]int64{AccountBills: -250_00, AccountIrregular: 250_00}},
		{"extra stops at zero", Entry{Kind: EntryExtra, Ref: "harbor", Cents: 2000_00}, map[string]int64{AccountBills: -2000_00, "harbor": -1480_00}},
		{"emergency refill", Entry{Kind: EntryExtra, Ref: AccountEmergency, Cents: 100_00}, map[string]int64{AccountBills: -100_00, AccountEmergency: 100_00}},
		{"irregular to debt", Entry{Kind: EntryMove, Ref: "summit", Cents: 1000_00}, map[string]int64{AccountIrregular: -1000_00, "summit": -1000_00}},
		{"skipped bill", Entry{Kind: EntryBill, Ref: "mort"}, map[string]int64{}},
	} {
		got := Effects(&p, b, &c.e)
		for id, v := range got {
			if c.want[id] != v {
				t.Errorf("%s: %s = %d, want %d", c.name, id, v, c.want[id])
			}
		}
		for id, v := range c.want {
			if got[id] != v {
				t.Errorf("%s: %s missing", c.name, id)
			}
		}
	}
}

func TestCalendar(t *testing.T) {
	p, b := full()
	in := Input{Plan: p, Balances: b, Entries: fullEntries(), Today: "2026-12-24"}
	find := func(ds []Day, date, name string) *Day {
		for i := range ds {
			if ds[i].Date == date && ds[i].Name == name {
				return &ds[i]
			}
		}
		return nil
	}
	dec, jan := Calendar(in, "2026-12"), Calendar(in, "2027-01")
	if d := find(dec, "2026-12-31", "Extra to Summit Card"); d == nil || *d.Cents != 2180_00 || d.Type != "move" {
		t.Errorf("Dec 31 extra = %+v", d)
	}
	if d := find(dec, "2026-12-18", "stud"); d == nil || !strings.HasPrefix(d.Note, "missing") {
		t.Errorf("missing bill = %+v", d)
	}
	if d := find(jan, "2027-01-01", "mort"); d == nil || d.Type != "bill" || !strings.Contains(d.Note, "pays down Home mortgage") {
		t.Errorf("mortgage = %+v", d)
	}
	if d := find(jan, "2027-01-15", "Extra to debt"); d == nil || d.Cents != nil {
		t.Errorf("later extra = %+v", d)
	}
	for _, d := range append(dec, jan...) {
		if d.Date < "2026-12-01" || d.Date > "2027-01-31" {
			t.Errorf("outside the month: %+v", d)
		}
	}
}

func TestPrepareRejects(t *testing.T) {
	good, _ := full()
	if _, err := Prepare(good, nil, "2026-12-24"); err != nil {
		t.Fatalf("good plan: %v", err)
	}
	for name, change := range map[string]func(*Plan){
		"negative":       func(p *Plan) { p.Rules.Floor = -1 },
		"bad day":        func(p *Plan) { p.Bills[0].Day = 32 },
		"unknown bill":   func(p *Plan) { p.Debts[0].BillID = "nope" },
		"shared bill":    func(p *Plan) { p.Debts[0].BillID = "smin" },
		"reserved id":    func(p *Plan) { p.Funds = []Fund{{ID: AccountBills, Name: "x"}} },
		"duplicate id":   func(p *Plan) { p.Bills[1].ID = p.Bills[0].ID },
		"no name":        func(p *Plan) { p.Bills[0].Name = " " },
		"rent, no bill":  func(p *Plan) { p.Rent.BillID = "" },
		"promo, no date": func(p *Plan) { p.Debts[2].PromoEnd = "" },
	} {
		p, _ := full()
		change(&p)
		if _, err := Prepare(p, nil, "2026-12-24"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestLongGapsAndEmptyPlan(t *testing.T) {
	Compute(Input{Plan: Default(), Today: "2026-12-24"})
	// Nothing recorded for months: no crash, and everything due by now still counts.
	s := run("2027-06-20", nil)
	if s.Next.Shortfall == 0 || len(s.Settle) == 0 {
		t.Fatalf("next = %+v settle = %d", s.Next, len(s.Settle))
	}
}
