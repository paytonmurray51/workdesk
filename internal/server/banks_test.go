package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paytonmurray51/workdesk/internal/db"
	"github.com/paytonmurray51/workdesk/internal/finance"
	"github.com/paytonmurray51/workdesk/internal/plaid"
)

// fakePlaid answers like Plaid, with made-up data. pages are returned by cursor.
type fakePlaid struct {
	mu       sync.Mutex
	accounts string
	pages    map[string]string
	fail     map[string]string // path -> error_code, once
	itemErr  string
	consent  string
	calls    []string
	bodies   []map[string]any
}

const secretToken = "access-sandbox-very-secret"

func (f *fakePlaid) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	f.calls = append(f.calls, r.URL.Path)
	f.bodies = append(f.bodies, in)
	if in["client_id"] != "cid" || in["secret"] != "shh-secret" {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error_code":"INVALID_API_KEYS"}`)
		return
	}
	if t, ok := in["access_token"]; ok && t != secretToken {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error_code":"INVALID_ACCESS_TOKEN"}`)
		return
	}
	if code := f.fail[r.URL.Path]; code != "" {
		delete(f.fail, r.URL.Path)
		w.WriteHeader(400)
		fmt.Fprintf(w, `{"error_code":%q,"error_message":"mentions PRIVATE SHOP"}`, code)
		return
	}
	switch r.URL.Path {
	case "/link/token/create":
		fmt.Fprint(w, `{"link_token":"link-sandbox-1"}`)
	case "/item/public_token/exchange":
		fmt.Fprintf(w, `{"access_token":%q,"item_id":"item-1"}`, secretToken)
	case "/accounts/get":
		fmt.Fprintf(w, `{"accounts":[%s]}`, f.accounts)
	case "/item/get":
		e, c := "null", "null"
		if f.itemErr != "" {
			e = fmt.Sprintf(`{"error_code":%q}`, f.itemErr)
		}
		if f.consent != "" {
			c = fmt.Sprintf("%q", f.consent)
		}
		fmt.Fprintf(w, `{"item":{"institution_name":"Pine Bank","consent_expiration_time":%s,"error":%s}}`, c, e)
	case "/item/remove":
		fmt.Fprint(w, `{}`)
	case "/transactions/sync":
		cur, _ := in["cursor"].(string)
		p, ok := f.pages[cur]
		if !ok {
			p = fmt.Sprintf(`{"added":[],"modified":[],"removed":[],"next_cursor":%q,"has_more":false}`, cur)
		}
		fmt.Fprint(w, p)
	default:
		w.WriteHeader(404)
	}
}

func acct(id, typ, current, available string) string {
	return fmt.Sprintf(`{"account_id":%q,"name":"%s acct","mask":"0000","type":%q,"subtype":"x","balances":{"current":%s,"available":%s}}`, id, id, typ, current, available)
}

func tx(id, account, date, name, amount, extra string) string {
	return fmt.Sprintf(`{"transaction_id":%q,"account_id":%q,"date":%q,"name":%q,"amount":%s%s}`, id, account, date, name, amount, extra)
}

func page(added, removed, next string, more bool) string {
	return fmt.Sprintf(`{"added":[%s],"modified":[],"removed":[%s],"next_cursor":%q,"has_more":%v}`, added, removed, next, more)
}

type bankHarness struct {
	*harness
	f   *fakePlaid
	now time.Time
	log *bytes.Buffer
}

func newBank(t *testing.T) *bankHarness {
	h := &bankHarness{harness: newFinance(t), now: time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC), log: &bytes.Buffer{},
		f: &fakePlaid{pages: map[string]string{}, fail: map[string]string{}}}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(h.log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	ts := httptest.NewServer(h.f)
	t.Cleanup(ts.Close)
	clock := func() time.Time { return h.now }
	h.srv.now = clock
	t.Cleanup(db.SetClock(clock))
	h.srv.cfg.Plaid = plaid.NewSettings("sandbox", "cid", "shh-secret", strings.Repeat("ab", 32))
	h.srv.cfg.Plaid.BaseURL = ts.URL
	h.srv.banks.plaid = plaid.New(h.srv.cfg.Plaid)
	if rec := h.do("PUT", fin+"/plan", testPlan); rec.Code != 200 {
		t.Fatalf("plan = %d %s", rec.Code, rec.Body)
	}
	h.finOK("POST", "/balances", `{"balances":{"bills":200000,"loan":1000000}}`)
	return h
}

func (h *bankHarness) wait() {
	h.t.Helper()
	for i := 0; i < 400; i++ {
		h.srv.banks.mu.Lock()
		busy := h.srv.banks.busy
		h.srv.banks.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("sync never finished")
}

// sync moves past the 5-minute wait and syncs.
func (h *bankHarness) sync() finance.Summary {
	h.t.Helper()
	h.now = h.now.Add(6 * time.Minute)
	h.finOK("POST", "/sync", "")
	h.wait()
	return h.finOK("GET", "", "")
}

func (h *bankHarness) state() bankStatus {
	h.t.Helper()
	out := decode[financeOut](h.t, h.do("GET", fin, ""))
	if len(out.Sync.Banks) != 1 {
		h.t.Fatalf("banks = %+v", out.Sync)
	}
	return out.Sync.Banks[0]
}

// link links the bank and feeds Bills from its checking account.
func (h *bankHarness) link() {
	h.t.Helper()
	if rec := h.do("POST", fin+"/link", `{}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), "link-sandbox-1") {
		h.t.Fatalf("link = %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", fin+"/link/done", `{"public_token":"public-1","institution":"Pine Bank"}`); rec.Code != 204 {
		h.t.Fatalf("link done = %d %s", rec.Code, rec.Body)
	}
	h.wait()
	h.role("chk", "bills", 200)
}

func TestBankLinkTwice(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000")
	h.f.pages[""] = page("", "", "c1", false)
	h.link()
	if rec := h.do("POST", fin+"/link/done", `{"public_token":"public-1","institution":"Pine Bank"}`); rec.Code != 204 {
		t.Fatalf("same link again = %d %s", rec.Code, rec.Body)
	}
	h.wait()
	if h.state().State != bankOK {
		t.Fatalf("state = %+v", h.state())
	}
	for _, c := range h.f.calls {
		if c == "/item/remove" {
			t.Fatal("removed a working connection")
		}
	}
}

func (h *bankHarness) role(name, role string, want int) {
	h.t.Helper()
	banks := decode[banksOut](h.t, h.do("GET", fin+"/banks", ""))
	for _, a := range banks.Items[0].Accounts {
		if a.Name == name+" acct" {
			if rec := h.do("PUT", fin+"/accounts/"+itoa(a.ID), fmt.Sprintf(`{"role":%q}`, role)); rec.Code != want {
				h.t.Fatalf("role %s = %d %s", role, rec.Code, rec.Body)
			}
			return
		}
	}
	h.t.Fatalf("no account %s in %+v", name, banks)
}

func (h *bankHarness) entries() []finance.Entry {
	st, err := h.srv.store.Finance(h.t.Context(), 4)
	if err != nil {
		h.t.Fatal(err)
	}
	return st.Entries
}

func TestBankSync(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "1900.10", "1850.10") + "," + acct("sav", "depository", "5000", "null")
	h.f.pages[""] = page(tx("t0", "chk", "2026-12-01", "BEFORE THE PLAN", "10", "")+","+
		tx("t1", "chk", "2026-12-24", "PRIVATE SHOP", "50", `,"pending":true`), "", "c1", true)
	h.f.pages["c1"] = page(tx("t2", "chk", "2026-12-24", "NETCO", "75", ""), "", "c2", false)
	h.link()

	s := h.finOK("GET", "", "")
	if s.Period.Bills != 185010 || s.Period.Bank != "Pine Bank" {
		t.Fatalf("bills = %d from %q, want the available balance", s.Period.Bills, s.Period.Bank)
	}
	es := h.entries()
	if len(es) != 2 || es[0].Kind != "charge" || es[0].Cents != 5000 || es[1].Kind != "bill" || es[1].Ref != "net" {
		t.Fatalf("entries = %+v", es)
	}
	if st := h.state(); st.State != bankOK {
		t.Fatalf("state = %+v", st)
	}

	// The pending charge posts with a new id and a tip: same row, no duplicate.
	h.f.pages["c2"] = page(tx("t1b", "chk", "2026-12-24", "PRIVATE SHOP", "58.25", `,"pending_transaction_id":"t1"`), `{"transaction_id":"t1"}`, "c3", false)
	h.sync()
	if es = h.entries(); len(es) != 2 || es[0].Cents != 5825 {
		t.Fatalf("after posting = %+v", es)
	}
	// The same data again changes nothing.
	h.f.pages["c3"] = page(tx("t1b", "chk", "2026-12-24", "PRIVATE SHOP", "58.25", "")+","+tx("t2", "chk", "2026-12-24", "NETCO", "75", ""), "", "c4", false)
	h.sync()
	if again := h.entries(); len(again) != 2 || again[0].ID != es[0].ID {
		t.Fatalf("repeat = %+v", again)
	}
	// A reversed charge disappears.
	h.f.pages["c4"] = page("", `{"transaction_id":"t1b"}`, "c5", false)
	h.sync()
	if es = h.entries(); len(es) != 1 {
		t.Fatalf("after removal = %+v", es)
	}

	// Linked balances can't be typed over, and bank items can't be undone.
	if rec := h.do("POST", fin+"/balances", `{"balances":{"bills":1}}`); rec.Code != 400 {
		t.Fatalf("typed over = %d", rec.Code)
	}
	if rec := h.do("DELETE", fin+"/entries/"+itoa(es[0].ID), ""); rec.Code != 400 {
		t.Fatalf("undo bank item = %d", rec.Code)
	}
	h.role("sav", "bills", 400)
	h.role("sav", "loan", 400)
	h.role("sav", "nope", 400)

	h.checkSecrets()
}

// checkSecrets makes sure nothing sensitive reached a response, the log or the database.
func (h *bankHarness) checkSecrets() {
	h.t.Helper()
	var all string
	for _, p := range []string{"", "/banks", "/plan", "/transactions"} {
		all += h.do("GET", fin+p, "").Body.String()
	}
	for _, s := range []string{secretToken, "shh-secret", strings.Repeat("ab", 32), "item-1"} {
		if strings.Contains(all, s) || strings.Contains(h.log.String(), s) {
			h.t.Fatalf("%q leaked", s)
		}
	}
	for _, s := range []string{"PRIVATE", "NETCO", "Pine", "5825", "58.25"} {
		if strings.Contains(h.log.String(), s) {
			h.t.Fatalf("%q was logged: %s", s, h.log)
		}
	}
	var token []byte
	if err := h.srv.store.DB.QueryRow(`SELECT token FROM finance_items`).Scan(&token); err != nil || len(token) == 0 || bytes.Contains(token, []byte("secret")) {
		h.t.Fatalf("stored token isn't encrypted (%v)", err)
	}
}

// Money accounts show what's available; a card's available is unused credit, so it shows what's owed.
func TestBankAvailable(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "1900") + "," + acct("sav", "depository", "500", "420.50") + "," + acct("card", "credit", "300", "9700")
	h.f.pages[""] = page("", "", "c1", false)
	h.link()
	h.role("sav", "emergency", 200)
	h.role("card", "loan", 200)

	check := func(want int64, available bool) {
		t.Helper()
		s := h.finOK("GET", "", "")
		if s.Period.Bills != 190000 || !s.Period.Available || debtCents(s) != 30000 {
			t.Fatalf("bills %d (%v), owed %d", s.Period.Bills, s.Period.Available, debtCents(s))
		}
		for _, f := range s.Funds {
			if f.ID == "emergency" {
				if f.Cents != want || f.Available != available {
					t.Fatalf("emergency = %d (%v), want %d (%v)", f.Cents, f.Available, want, available)
				}
				return
			}
		}
		t.Fatal("no emergency fund")
	}
	check(42050, true)

	// Some banks give no available balance.
	h.f.accounts = acct("chk", "depository", "2000", "1900") + "," + acct("sav", "depository", "500", "null") + "," + acct("card", "credit", "300", "9700")
	h.sync()
	check(50000, false)
}

func TestBankHandMarked(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000") + "," + acct("ln", "loan", "10000", "null")
	h.f.pages[""] = page("", "", "c1", false)
	h.link()
	h.role("ln", "loan", 200)

	// Marked done before the bank shows it: counted once now...
	h.finOK("POST", "/entries", `{"entries":[{"kind":"extra","ref":"loan","occ":"2026-12/1","date":"2026-12-24","cents":30000}]}`)
	s := h.finOK("GET", "", "")
	if s.Period.Bills != 170000 || s.Period.Awaiting != -30000 || debtCents(s) != 970000 {
		t.Fatalf("awaiting: bills %d (%d) loan %d", s.Period.Bills, s.Period.Awaiting, debtCents(s))
	}
	// ...and still once after both sides arrive.
	h.f.accounts = acct("chk", "depository", "1700", "1700") + "," + acct("ln", "loan", "9700", "null")
	h.f.pages["c1"] = page(tx("a", "chk", "2026-12-26", "LOAN CO PMT", "300", "")+","+tx("b", "ln", "2026-12-26", "PAYMENT", "-300", ""), "", "c2", false)
	s = h.sync()
	if s.Period.Bills != 170000 || s.Period.Awaiting != 0 || debtCents(s) != 970000 || len(h.entries()) != 1 {
		t.Fatalf("arrived: bills %d (%d) loan %d entries %+v", s.Period.Bills, s.Period.Awaiting, debtCents(s), h.entries())
	}
	// Something the bank never shows stops counting after a week.
	h.finOK("POST", "/entries", `{"entries":[{"kind":"charge","name":"Check","date":"2026-12-24","cents":1000}]}`)
	h.now = h.now.Add(8 * 24 * time.Hour)
	if s = h.finOK("GET", "", ""); s.Period.Bills != 170000 {
		t.Fatalf("after a week: %d", s.Period.Bills)
	}
}

func TestBankMatch(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000")
	h.f.pages[""] = page(tx("a", "chk", "2026-12-24", "LENDER 001 WEB", "312.40", "")+","+tx("z", "chk", "2026-12-24", "Own transfer", "5", ""), "", "c1", false)
	h.link()
	id := map[string]string{}
	for _, x := range decode[[]db.FinanceTxn](t, h.do("GET", fin+"/transactions", "")) {
		id[x.Name] = itoa(x.ID)
	}
	if rec := h.do("POST", fin+"/transactions/"+id["LENDER 001 WEB"]+"/match", `{"kind":"paycheck","ref":"p1"}`); rec.Code != 400 {
		t.Fatalf("money out as a paycheck = %d", rec.Code)
	}
	if len(h.entries()) != 2 {
		t.Fatalf("a refused match changed something: %+v", h.entries())
	}
	// Matching the loan's bill lowers the hand-kept loan by the principal: 312.40 - 50.
	s := h.finOK("POST", "/transactions/"+id["LENDER 001 WEB"]+"/match", `{"kind":"bill","ref":"loanpay","remember":"lender 001"}`)
	if debtCents(s) != 1000000-26240 {
		t.Fatalf("loan = %d", debtCents(s))
	}
	s = h.finOK("POST", "/transactions/"+id["Own transfer"]+"/match", `{"kind":"ignore"}`)
	if len(h.entries()) != 1 || !strings.Contains(h.do("GET", fin+"/plan", "").Body.String(), `"match":"lender 001"`) {
		t.Fatalf("after ignore: %+v", h.entries())
	}
	// The remembered name works on the next one: December is paid, so this is extra.
	h.f.pages["c1"] = page(tx("b", "chk", "2026-12-24", "LENDER 001 WEB", "100", ""), "", "c2", false)
	s = h.sync()
	if es := h.entries(); len(es) != 2 || es[1].Kind != "extra" || debtCents(s) != 1000000-26240-10000 {
		t.Fatalf("remembered: %+v loan %d", es, debtCents(s))
	}
	// Unlinking a sandbox bank takes its data with it.
	if rec := h.do("DELETE", fin+"/banks/1", ""); rec.Code != 200 {
		t.Fatalf("unlink = %d %s", rec.Code, rec.Body)
	}
	s = h.finOK("GET", "", "")
	if len(h.entries()) != 0 || debtCents(s) != 1000000 || s.Period.Bills != 200000 || s.Period.Bank != "" {
		t.Fatalf("after unlink: %+v loan %d bills %d", h.entries(), debtCents(s), s.Period.Bills)
	}
	var token []byte
	if err := h.srv.store.DB.QueryRow(`SELECT token FROM finance_items`).Scan(&token); err != nil || token != nil {
		t.Fatalf("token kept after unlinking (%v)", err)
	}
}

func TestBankUnlinkProduction(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "1234", "1234")
	h.f.pages[""] = page(tx("t2", "chk", "2026-12-24", "NETCO", "75", ""), "", "c1", false)
	h.link()
	h.srv.store.DB.Exec(`UPDATE finance_items SET env = 'production'`)
	if h.state().State != bankOther {
		t.Fatal("bank from the other environment isn't flagged")
	}
	if rec := h.do("POST", fin+"/link", `{}`); rec.Code != 400 {
		t.Fatalf("mixing environments = %d", rec.Code)
	}
	h.do("DELETE", fin+"/banks/1", "")
	s := h.finOK("GET", "", "")
	if s.Period.Bills != 123400 || len(h.entries()) != 1 {
		t.Fatalf("history lost: bills %d %+v", s.Period.Bills, h.entries())
	}
	if b := decode[banksOut](t, h.do("GET", fin+"/banks", "")); b.Used != 1 || len(b.Items) != 0 {
		t.Fatalf("trial count = %+v", b)
	}
}

func TestBankErrorsAndTiming(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000")
	h.f.pages[""] = page("", "", "c1", false)
	h.f.fail["/transactions/sync"] = "TRANSACTIONS_SYNC_MUTATION_DURING_PAGINATION" // retried by itself
	h.link()
	if h.state().State != bankOK {
		t.Fatalf("state = %+v", h.state())
	}
	if rec := h.do("POST", fin+"/sync", ""); rec.Code != 400 || !strings.Contains(rec.Body.String(), "5 minutes") {
		t.Fatalf("second sync right away = %d %s", rec.Code, rec.Body)
	}

	due := func() bool {
		items, _, _ := h.srv.store.FinanceItems(t.Context(), 4)
		b, _ := h.srv.store.BoardByID(t.Context(), 4)
		return h.srv.bankDue(b, &items[0])
	}
	if due() {
		t.Fatal("due again right after a sync")
	}
	h.f.fail["/transactions/sync"] = "INSTITUTION_DOWN"
	h.sync()
	if h.state().State != bankFailed || due() {
		t.Fatalf("failed: %+v due %v", h.state(), due())
	}
	if h.now = h.now.Add(time.Hour); !due() {
		t.Fatal("a failed sync isn't retried")
	}
	// Balances can still answer while the login is broken; that must not look healthy.
	h.f.itemErr = "ITEM_LOGIN_REQUIRED"
	h.sync()
	if h.state().State != bankLogin {
		t.Fatalf("login: %+v", h.state())
	}
	if h.now = h.now.Add(2 * time.Hour); due() {
		t.Fatal("a broken login is retried hourly")
	}
	// 5:59 and 6:00 the next morning, Chicago time.
	if h.now = time.Date(2026, 12, 25, 11, 59, 0, 0, time.UTC); due() {
		t.Fatal("due before 6:00")
	}
	if h.now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC); !due() {
		t.Fatal("not due at 6:00")
	}

	// Signing in again keeps the bank and its token.
	if rec := h.do("POST", fin+"/link", `{"item":1}`); rec.Code != 200 {
		t.Fatalf("relink = %d %s", rec.Code, rec.Body)
	}
	last := h.f.bodies[len(h.f.bodies)-1]
	if last["access_token"] != secretToken || last["products"] != nil || last["redirect_uri"] != "https://workdesk.example.com/finance/link" {
		t.Fatalf("update mode request has the wrong fields")
	}
	if rec := h.do("POST", fin+"/link", `{"resume":true}`); !strings.Contains(rec.Body.String(), `"item":1`) {
		t.Fatalf("resume = %s", rec.Body)
	}
	h.f.itemErr, h.f.consent = "", "2027-01-02T00:00:00Z"
	if rec := h.do("POST", fin+"/link/done", `{"item":1}`); rec.Code != 204 {
		t.Fatalf("relink done = %d", rec.Code)
	}
	h.wait()
	if h.state().State != bankExpires {
		t.Fatalf("consent ending soon: %+v", h.state())
	}
	if rec := h.do("POST", fin+"/link", `{"resume":true}`); rec.Code != http.StatusGone {
		t.Fatalf("resume after finishing = %d", rec.Code)
	}
	h.checkSecrets()
}

// Only read-only, unbilled endpoints may ever be called.
func TestPlaidIsReadOnly(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000")
	h.f.pages[""] = page("", "", "c1", false)
	h.link()
	h.sync()
	h.do("DELETE", fin+"/banks/1", "")
	ok := map[string]bool{"/link/token/create": true, "/item/public_token/exchange": true, "/accounts/get": true, "/item/get": true, "/item/remove": true, "/transactions/sync": true}
	for i, c := range h.f.calls {
		if !ok[c] {
			t.Fatalf("called %s", c)
		}
		if p, has := h.f.bodies[i]["products"]; has && fmt.Sprint(p) != "[transactions]" {
			t.Fatalf("asked for %v", p)
		}
	}
}

func TestBankAccess(t *testing.T) {
	h := newBank(t)
	tok := h.newToken("4", "Finance bot")
	for _, x := range [][2]string{{"GET", "/banks"}, {"POST", "/link"}, {"POST", "/link/done"}, {"DELETE", "/banks/1"}, {"PUT", "/accounts/1"}} {
		if rec := h.bearer(tok, x[0], fin+x[1], `{}`); rec.Code != http.StatusForbidden {
			t.Errorf("token %s %s = %d", x[0], x[1], rec.Code)
		}
	}
	rec := h.do("GET", linkPath, "")
	if csp := rec.Header().Get("Content-Security-Policy"); rec.Code != 200 || !strings.Contains(csp, "script-src 'nonce-") || strings.Contains(csp, "script-src 'unsafe-inline'") {
		t.Fatalf("link page = %d %q", rec.Code, csp)
	}
	if rec := h.do("GET", "/", ""); strings.Contains(rec.Header().Get("Content-Security-Policy"), "plaid") {
		t.Fatal("the app itself allows Plaid's script")
	}
	h.cookie = nil
	if rec := h.do("GET", linkPath, ""); rec.Code != http.StatusFound {
		t.Fatalf("signed-out link page = %d", rec.Code)
	}
}

func TestBankWithoutTransactions(t *testing.T) {
	h := newBank(t)
	h.f.accounts = acct("chk", "depository", "2000", "2000")
	h.link() // no cursor yet
	if h.state().State != bankNew {
		t.Fatalf("at first: %+v", h.state())
	}
	if h.now = h.now.Add(2 * time.Hour); h.state().State != bankOK {
		t.Fatalf("later: %+v", h.state())
	}
}
