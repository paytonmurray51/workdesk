package finance

import "testing"

// matchPlan has a card with a minimum payment, a plain bill, two paychecks and rent.
func matchPlan() Plan {
	st := "2026-12-01"
	p := Default()
	p.Start = st
	p.Paychecks = []Paycheck{{"p1", "Pay A", 2600_00, st, "acme payroll"}, {"p2", "Pay B", 1600_00, st, "acme payroll"}}
	p.Transfers = []Transfer{{"sp", "Spending", KindSpending, 900_00, st, ""}}
	p.Bills = []Bill{{"min", "Card minimum", 95_00, 18, st, "SUMMIT  card"}, {"net", "Internet", 75_00, 26, st, ""},
		{"elec", "Electric", 95_00, 5, st, "city power"}}
	p.Debts = []Debt{{ID: "card", Name: "Card", Kind: DebtCard, RateBP: 2000, Payment: 95_00, BillID: "min", Extra: true, Auto: true}}
	p.Rent = Rent{Cents: 1600_00, Day: 22, BillID: "net", Match: "rent co"}
	return p
}

func TestMatch(t *testing.T) {
	bal := map[string]Balance{AccountBills: {Cents: 1000_00}, "card": {Cents: 3000_00}}
	hand := Entry{ID: 7, Kind: EntryTransfer, Ref: "sp", Occ: "2026-12/1", Date: "2026-12-15", Cents: 900_00}
	paid := func(tx int64) Entry {
		return Entry{ID: 8, Kind: EntryBill, Ref: "min", Occ: "2026-12", Date: "2026-12-18", Cents: 95_00, TxID: tx}
	}
	for _, c := range []struct {
		name    string
		entries []Entry
		tx      Txn
		id      int64
		kind    string
		ref     string
		occ     string
	}{
		{"by name, whatever the amount", nil, Txn{Date: "2026-12-04", Name: "CITY POWER 0099", Cents: 131_20}, 0, EntryBill, "elec", "2026-12"},
		{"name ignores case and spaces", nil, Txn{Date: "2026-12-17", Name: "Summit Card  autopay", Cents: 95_00}, 0, EntryBill, "min", "2026-12"},
		{"due next month, paid early", nil, Txn{Date: "2026-12-31", Name: "city power", Cents: 95_00}, 0, EntryBill, "elec", "2027-01"},
		{"much more than the minimum is extra", nil, Txn{Date: "2026-12-17", Name: "summit card", Cents: 900_00}, 0, EntryExtra, "card", "2026-12/1"},
		{"second card payment is extra", []Entry{paid(3)}, Txn{Date: "2026-12-19", Name: "summit card", Cents: 95_00}, 0, EntryExtra, "card", "2026-12/1"},
		{"attaches to what was marked by hand", []Entry{hand}, Txn{Date: "2026-12-17", Name: "transfer to 1", Cents: 900_00}, 7, EntryTransfer, "sp", "2026-12/1"},
		{"hand-marked with another amount", []Entry{paid(0)}, Txn{Date: "2026-12-19", Name: "summit card", Cents: 97_00}, 8, EntryBill, "min", "2026-12"},
		{"unique exact amount", nil, Txn{Date: "2026-12-27", Name: "XZ", Cents: 75_00}, 0, EntryBill, "net", "2026-12"},
		{"amount alone doesn't beat a bank name", nil, Txn{Date: "2026-12-05", Name: "Corner shop", Label: "Corner shop", Cents: 95_00}, 0, EntryCharge, "", ""},
		{"paychecks from one employer, by amount", nil, Txn{Date: "2026-12-14", Name: "ACME PAYROLL", Cents: -1612_00}, 0, EntryPaycheck, "p2", "2026-12/1"},
		{"money in never pays a bill", nil, Txn{Date: "2026-12-26", Name: "Refund", Label: "Refund", Cents: -75_00}, 0, EntryDeposit, "", ""},
		{"rent", nil, Txn{Date: "2026-12-23", Name: "RENT CO 22", Cents: -1600_00}, 0, EntryRent, "", "2026-12"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := Match(Input{Plan: matchPlan(), Balances: bal, Entries: c.entries, Today: "2026-12-24"}, c.tx)
			if m.EntryID != c.id || m.Entry.Kind != c.kind || m.Entry.Ref != c.ref || m.Entry.Occ != c.occ {
				t.Fatalf("got %+v", m)
			}
			p := matchPlan()
			if err := m.Entry.Check(&p); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMatchTo(t *testing.T) {
	in := Input{Plan: matchPlan(), Balances: map[string]Balance{"card": {Cents: 3000_00}}, Today: "2026-12-24"}
	out := Txn{Date: "2026-12-20", Name: "x", Label: "x", Cents: 60_00}
	if m, err := MatchTo(in, out, EntryBill, "min"); err != nil || m.Entry.Occ != "2026-12" || m.Entry.Cents != 60_00 {
		t.Fatalf("bill: %+v %v", m, err)
	}
	if m, err := MatchTo(in, out, EntryExtra, AccountEmergency); err != nil || m.Entry.Occ != "2026-12/1" {
		t.Fatalf("extra: %+v %v", m, err)
	}
	for _, bad := range [][2]string{{EntryPaycheck, "p1"}, {EntryBill, "nope"}, {EntryExtra, "nope"}} {
		if _, err := MatchTo(in, out, bad[0], bad[1]); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	in.Entries = []Entry{{ID: 1, Kind: EntryBill, Ref: "min", Occ: "2026-12", Date: "2026-12-18", Cents: 95_00, TxID: 4}}
	if _, err := MatchTo(in, out, EntryBill, "min"); err == nil {
		t.Fatal("matched a bill that already has a transaction")
	}
}
