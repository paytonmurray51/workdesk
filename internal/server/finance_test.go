package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/paytonmurray51/workdesk/internal/db"
	"github.com/paytonmurray51/workdesk/internal/finance"
)

const fin = "/api/boards/4/finance"

// Made-up numbers only.
const testPlan = `{"plan":{
 "paydays":{"first_day":15,"second":"last_business_day","second_day":30},
 "paychecks":[{"id":"p1","name":"Pay A","cents":260000},{"id":"p2","name":"Pay B","cents":160000}],
 "transfers":[{"id":"sp","name":"Spending","kind":"spending","cents":90000}],
 "bills":[{"id":"net","name":"Internet","cents":7500,"day":26},{"id":"loanpay","name":"Loan payment","cents":31000,"day":30}],
 "debts":[{"id":"loan","name":"Loan","kind":"loan","original_cents":1400000,"rate_bp":600,"payment_cents":31000,"bill_id":"loanpay","extra":true,"auto":true}],
 "rules":{"floor_cents":50000,"split_pct":50,"emergency_first":true}},"version":0}`

func newFinance(t *testing.T) *harness {
	h := newHarness(t)
	h.srv.now = func() time.Time { return time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC) }
	h.login("admin@example.com")
	return h
}

func (h *harness) summary(body []byte) finance.Summary {
	h.t.Helper()
	var out financeOut
	if err := json.Unmarshal(body, &out); err != nil || out.Summary == nil {
		h.t.Fatalf("summary: %v %s", err, body)
	}
	return *out.Summary
}

func (h *harness) finOK(method, path, body string) finance.Summary {
	h.t.Helper()
	rec := h.do(method, fin+path, body)
	if rec.Code != 200 {
		h.t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
	}
	return h.summary(rec.Body.Bytes())
}

func debtCents(s finance.Summary) int64 { return s.Debts[0].Cents }

func TestFinanceFlow(t *testing.T) {
	h := newFinance(t)
	if rec := h.do("GET", fin, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"has_plan":false`) {
		t.Fatalf("empty board = %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", fin+"/balances", `{"balances":{"bills":1}}`); rec.Code != 400 {
		t.Fatalf("balance before a plan = %d", rec.Code)
	}
	if rec := h.do("PUT", fin+"/plan", testPlan); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"start":"2026-12-24"`) {
		t.Fatalf("save plan = %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("PUT", fin+"/plan", testPlan); rec.Code != http.StatusConflict {
		t.Fatalf("stale version = %d", rec.Code)
	}

	s := h.finOK("POST", "/balances", `{"balances":{"bills":200000,"loan":1000000}}`)
	// 2000 + 4200 - 900 - (75 + 310) - 500
	if s.Next.Cents != 441500 || s.Period.Next.Date != "2026-12-31" {
		t.Fatalf("next = %+v", s.Next)
	}

	// Paying the linked bill lowers the loan by the principal: 310 - 10000 x 6% / 12 = 260.
	s = h.finOK("POST", "/entries", `{"entries":[{"kind":"bill","ref":"loanpay","occ":"2026-12","date":"2026-12-24","cents":31000}]}`)
	if debtCents(s) != 974000 || s.Period.Bills != 169000 || s.Next.Cents != 441500 {
		t.Fatalf("after bill: loan %d bills %d next %d", debtCents(s), s.Period.Bills, s.Next.Cents)
	}
	if rec := h.do("POST", fin+"/entries", `{"entries":[{"kind":"bill","ref":"loanpay","occ":"2026-12","date":"2026-12-24","cents":31000}]}`); rec.Code != http.StatusConflict {
		t.Fatalf("same bill twice = %d", rec.Code)
	}
	if s = h.finOK("GET", "", ""); s.Period.Bills != 169000 {
		t.Fatalf("refused entry still moved the balance: %d", s.Period.Bills)
	}

	// Undo puts both balances back, except one typed in since.
	var id int64
	for _, g := range s.Groups {
		for _, r := range g.Rows {
			if r.Name == "Loan payment" {
				id = r.EntryID
			}
		}
	}
	h.finOK("POST", "/balances", `{"balances":{"loan":970000}}`)
	s = h.finOK("DELETE", "/entries/"+itoa(id), "")
	if s.Period.Bills != 200000 || debtCents(s) != 970000 {
		t.Fatalf("after undo: bills %d loan %d", s.Period.Bills, debtCents(s))
	}

	// Settled items are recorded without moving the balances that already include them.
	s = h.finOK("POST", "/balances", `{"balances":{"bills":192500},"settled":[{"kind":"bill","ref":"net","occ":"2026-12","date":"2026-12-24","cents":7500}]}`)
	if s.Period.Bills != 192500 || s.Next.Cents != 441500 {
		t.Fatalf("settled: bills %d next %d", s.Period.Bills, s.Next.Cents)
	}

	// Paying the debt to zero marks it paid off; owing again clears that.
	s = h.finOK("POST", "/entries", `{"entries":[{"kind":"extra","ref":"loan","occ":"2026-12/2","date":"2026-12-24","cents":970000}],"adjust":true}`)
	if s.Debts[0].PaidOffOn != "2026-12-24" {
		t.Fatalf("paid off on %q", s.Debts[0].PaidOffOn)
	}
	if s = h.finOK("POST", "/balances", `{"balances":{"loan":5000}}`); s.Debts[0].PaidOffOn != "" {
		t.Fatal("still paid off")
	}

	rec := h.do("GET", fin+"/calendar?month=2026-12", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pay A") {
		t.Fatalf("calendar = %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"", "2026-13", "2026-1", "x"} {
		if rec := h.do("GET", fin+"/calendar?month="+bad, ""); rec.Code != 400 {
			t.Errorf("month %q = %d", bad, rec.Code)
		}
	}
	for _, bad := range []string{
		`{"entries":[]}`, `{"entries":[{"kind":"bill","ref":"nope","occ":"2026-12","date":"2026-12-24","cents":1}]}`,
		`{"entries":[{"kind":"bill","ref":"net","occ":"2026-12/1","date":"2026-12-24","cents":1}]}`,
		`{"entries":[{"kind":"charge","name":"x","date":"2026-12-24","cents":-1}]}`,
	} {
		if rec := h.do("POST", fin+"/entries", bad); rec.Code != 400 {
			t.Errorf("%s = %d", bad, rec.Code)
		}
	}
	if rec := h.do("POST", fin+"/balances", `{"balances":{"nope":1}}`); rec.Code != 400 {
		t.Errorf("unknown account = %d", rec.Code)
	}
}

func TestFinancePreviewStoresNothing(t *testing.T) {
	h := newFinance(t)
	h.do("PUT", fin+"/plan", testPlan)
	h.finOK("POST", "/balances", `{"balances":{"bills":200000,"loan":1000000}}`)
	rec := h.do("POST", fin+"/preview", strings.Replace(testPlan, `"floor_cents":50000`, `"floor_cents":60000`, 1))
	got := decode[map[string]finance.Send](t, rec)
	if rec.Code != 200 || got["now"].Cents != 441500 || got["draft"].Cents != 431500 {
		t.Fatalf("preview = %d %+v", rec.Code, got)
	}
	if s := h.finOK("GET", "", ""); s.Next.Cents != 441500 {
		t.Fatal("preview changed the plan")
	}
}

func TestFinanceAccess(t *testing.T) {
	h := newFinance(t)
	h.do("PUT", fin+"/plan", testPlan)
	work := h.newToken("1", "work")
	_, tokens := h.oauthConnect("1", "2", "3")
	oauth := tokens["access_token"].(string)
	for _, tok := range []string{work, oauth} {
		for _, c := range [][3]string{{"GET", "", ""}, {"GET", "/plan", ""}, {"GET", "/calendar?month=2026-12", ""}, {"PUT", "/plan", testPlan},
			{"POST", "/preview", testPlan}, {"POST", "/balances", `{"balances":{"bills":1}}`}, {"POST", "/entries", `{}`}, {"DELETE", "/entries/1", ""}} {
			if rec := h.bearer(tok, c[0], fin+c[1], c[2]); rec.Code != http.StatusNotFound {
				t.Errorf("%s %s without the board = %d", c[0], c[1], rec.Code)
			}
		}
		if bs := decode[[]db.Board](t, h.bearer(tok, "GET", "/api/boards", "")); len(bs) > 3 {
			t.Errorf("connection sees %d boards", len(bs))
		}
	}
	// Finance routes exist only on the finance board.
	if rec := h.do("GET", "/api/boards/1/finance", ""); rec.Code != http.StatusNotFound {
		t.Errorf("finance on Work = %d", rec.Code)
	}
	if rec := h.bearer(h.newToken("4", "finance"), "GET", fin, ""); rec.Code != 200 {
		t.Errorf("finance token = %d", rec.Code)
	}
	h.cookie = nil
	if rec := h.do("GET", fin, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d", rec.Code)
	}
}

// The consent page ticks every board except Finance.
func TestConsentLeavesFinanceOff(t *testing.T) {
	h := newFinance(t)
	cb := "https://claude.ai/api/mcp/auth_callback"
	reg := decode[map[string]any](t, h.do("POST", "/oauth/register", `{"client_name":"Claude","redirect_uris":["`+cb+`"],"token_endpoint_auth_method":"none"}`))
	_, challenge := pkcePair()
	q := url.Values{"response_type": {"code"}, "client_id": {reg["client_id"].(string)}, "redirect_uri": {cb}, "state": {"s"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	body := h.do("GET", "/oauth/authorize?"+q.Encode(), "").Body.String()
	if !strings.Contains(body, `value="1" checked>`) || !strings.Contains(body, `value="4">`) || strings.Contains(body, `value="4" checked`) {
		t.Fatalf("consent = %s", body)
	}
}

func TestClearBoardRefusesFinance(t *testing.T) {
	h := newFinance(t)
	h.do("PUT", fin+"/plan", testPlan)
	h.finOK("POST", "/balances", `{"balances":{"bills":200000}}`)
	if rec := h.do("POST", "/api/boards/4/clear", `{"confirm":"Finance"}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "can't be cleared") {
		t.Fatalf("REST clear = %d %s", rec.Code, rec.Body)
	}
	_, tokens := h.oauthConnect("4")
	cs := mcpSession(t, h, tokens["access_token"].(string))
	if out, ok := callTool(t, cs, "clear_board", map[string]any{"board": "Finance", "confirm": "Finance"}); ok {
		t.Fatalf("MCP clear = %v", out)
	}
	if s := h.finOK("GET", "", ""); s.Period.Bills != 200000 {
		t.Fatal("finance data was erased")
	}
}

func TestFinanceIsNotLogged(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	h := newFinance(t)
	h.do("PUT", fin+"/plan", testPlan)
	h.do("POST", fin+"/balances", `{"balances":{"bills":200000}}`)
	h.do("POST", fin+"/entries", `{"entries":[{"kind":"charge","name":"Secret shop","date":"2026-12-24","cents":1234}]}`)
	for _, s := range []string{"Secret shop", "1234", "200000", "Internet"} {
		if strings.Contains(buf.String(), s) {
			t.Errorf("log contains %q", s)
		}
	}
}
