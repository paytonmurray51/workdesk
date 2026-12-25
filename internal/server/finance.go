package server

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/paytonmurray51/workdesk/internal/db"
	"github.com/paytonmurray51/workdesk/internal/finance"
)

// Finance board API. Every handler needs access to a board of kind "finance"; any other
// board is a 404. Responses are never cached and amounts are never logged.

func (s *Server) financeRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/boards/{board}/finance", s.finance(s.getFinance))
	mux.Handle("GET /api/boards/{board}/finance/calendar", s.finance(s.getFinanceCalendar))
	mux.Handle("GET /api/boards/{board}/finance/plan", s.finance(s.getFinancePlan))
	mux.Handle("PUT /api/boards/{board}/finance/plan", s.finance(s.putFinancePlan))
	mux.Handle("POST /api/boards/{board}/finance/preview", s.finance(s.previewFinancePlan))
	mux.Handle("POST /api/boards/{board}/finance/balances", s.finance(s.postFinanceBalances))
	mux.Handle("POST /api/boards/{board}/finance/entries", s.finance(s.postFinanceEntries))
	mux.Handle("DELETE /api/boards/{board}/finance/entries/{id}", s.finance(s.deleteFinanceEntry))
	mux.Handle("GET /api/boards/{board}/finance/transactions", s.finance(s.getFinanceTxns))
	mux.Handle("POST /api/boards/{board}/finance/transactions/{id}/match", s.finance(s.postFinanceMatch))
	mux.Handle("POST /api/boards/{board}/finance/sync", s.finance(s.postFinanceSync))
	s.bankRoutes(mux)
}

type financeHandler func(http.ResponseWriter, *http.Request, *db.Board)

func (s *Server) finance(h financeHandler) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, p *principal) {
		b, ok := s.pathBoard(w, r, p)
		if !ok {
			return
		}
		if b.Kind != db.BoardFinance {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		h(w, r, b)
	})
}

// boardToday is the date in the board's time zone.
func (s *Server) boardToday(b *db.Board) string {
	loc, err := time.LoadLocation(b.Timezone)
	if err != nil {
		loc = time.UTC
	}
	return s.now().In(loc).Format("2006-01-02")
}

func writeFinanceErr(w http.ResponseWriter, err error) {
	var fe db.FinanceError
	switch {
	case errors.As(err, &fe):
		writeErr(w, http.StatusBadRequest, fe.Error())
	default:
		writeStoreErr(w, err)
	}
}

// financeInput loads what the money rules need. ok is false once an error is written.
func (s *Server) financeInput(w http.ResponseWriter, r *http.Request, b *db.Board) (in finance.Input, version int64, ok bool) {
	st, err := s.store.Finance(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return in, 0, false
	}
	return finance.Input{Plan: st.Plan, Balances: st.Balances, Entries: st.Entries, Today: s.boardToday(b)}, st.Version, true
}

type financeOut struct {
	HasPlan bool             `json:"has_plan"`
	Summary *finance.Summary `json:"summary"`
	Sync    *syncStatus      `json:"sync"`
}

func (s *Server) getFinance(w http.ResponseWriter, r *http.Request, b *db.Board) {
	in, version, ok := s.financeInput(w, r, b)
	if !ok {
		return
	}
	out := financeOut{HasPlan: version > 0}
	var err error
	if out.Sync, err = s.syncStatus(r.Context(), b); err != nil {
		writeStoreErr(w, err)
		return
	}
	if out.HasPlan {
		sum := finance.Compute(in)
		out.Summary = &sum
	}
	writeJSON(w, http.StatusOK, out)
}

var yearMonth = regexp.MustCompile(`^20\d\d-(0[1-9]|1[0-2])$`)

func (s *Server) getFinanceCalendar(w http.ResponseWriter, r *http.Request, b *db.Board) {
	ym := r.URL.Query().Get("month")
	if !yearMonth.MatchString(ym) {
		writeErr(w, http.StatusBadRequest, "month must be YYYY-MM")
		return
	}
	in, version, ok := s.financeInput(w, r, b)
	if !ok {
		return
	}
	days := []finance.Day{}
	if version > 0 {
		days = finance.Calendar(in, ym)
	}
	writeJSON(w, http.StatusOK, days)
}

type financePlanBody struct {
	Plan    finance.Plan `json:"plan"`
	Version int64        `json:"version"`
}

func (s *Server) getFinancePlan(w http.ResponseWriter, r *http.Request, b *db.Board) {
	in, version, ok := s.financeInput(w, r, b)
	if ok {
		writeJSON(w, http.StatusOK, financePlanBody{in.Plan, version})
	}
}

func (s *Server) putFinancePlan(w http.ResponseWriter, r *http.Request, b *db.Board) {
	var in financePlanBody
	if !decodeBody(w, r, &in) {
		return
	}
	err := s.store.SaveFinancePlan(r.Context(), b.ID, in.Plan, in.Version, s.boardToday(b))
	if errors.Is(err, db.ErrConflict) {
		writeErr(w, http.StatusConflict, "the plan was changed somewhere else; reload and try again")
		return
	}
	if err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinancePlan(w, r, b)
}

// previewFinancePlan works out the next payday with an unsaved plan. It stores nothing.
func (s *Server) previewFinancePlan(w http.ResponseWriter, r *http.Request, b *db.Board) {
	var body financePlanBody
	if !decodeBody(w, r, &body) {
		return
	}
	in, version, ok := s.financeInput(w, r, b)
	if !ok {
		return
	}
	prev := &in.Plan
	if version == 0 {
		prev = nil
	}
	draft, err := finance.Prepare(body.Plan, prev, in.Today)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	now := finance.Compute(in).Next
	in.Plan = draft
	writeJSON(w, http.StatusOK, map[string]finance.Send{"now": now, "draft": finance.Compute(in).Next})
}

func (s *Server) postFinanceBalances(w http.ResponseWriter, r *http.Request, b *db.Board) {
	var in struct {
		Balances map[string]int64 `json:"balances"`
		Settled  []finance.Entry  `json:"settled"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if len(in.Balances) == 0 && len(in.Settled) == 0 || len(in.Settled) > 500 {
		writeErr(w, http.StatusBadRequest, "send at least one balance")
		return
	}
	if err := s.store.SetFinanceBalances(r.Context(), b.ID, in.Balances, s.boardToday(b), in.Settled); err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinance(w, r, b)
}

// postFinanceEntries records what happened. adjust (default true) also moves balances.
func (s *Server) postFinanceEntries(w http.ResponseWriter, r *http.Request, b *db.Board) {
	var in struct {
		Entries []finance.Entry `json:"entries"`
		Adjust  *bool           `json:"adjust"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if len(in.Entries) == 0 || len(in.Entries) > 100 {
		writeErr(w, http.StatusBadRequest, "send 1-100 entries")
		return
	}
	err := s.store.AddFinanceEntries(r.Context(), b.ID, in.Entries, in.Adjust == nil || *in.Adjust, s.boardToday(b))
	if errors.Is(err, db.ErrConflict) {
		writeErr(w, http.StatusConflict, "that's already recorded")
		return
	}
	if err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinance(w, r, b)
}

func (s *Server) deleteFinanceEntry(w http.ResponseWriter, r *http.Request, b *db.Board) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteFinanceEntry(r.Context(), b.ID, id); err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinance(w, r, b)
}

// getFinanceTxns lists bank transactions, by default the last 60 days.
func (s *Server) getFinanceTxns(w http.ResponseWriter, r *http.Request, b *db.Board) {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" {
		from = s.now().AddDate(0, 0, -60).Format("2006-01-02")
	}
	if to == "" {
		to = "9999-12-31"
	}
	if !db.ValidDate(from) || !db.ValidDate(to) {
		writeErr(w, http.StatusBadRequest, "from and to must be YYYY-MM-DD")
		return
	}
	txns, err := s.store.FinanceTxns(r.Context(), b.ID, from, to, 500)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, txns)
}

// postFinanceMatch says what a bank transaction was.
func (s *Server) postFinanceMatch(w http.ResponseWriter, r *http.Request, b *db.Board) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Kind     string `json:"kind"`
		Ref      string `json:"ref"`
		Remember string `json:"remember"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if err := s.store.MatchFinanceTxn(r.Context(), b.ID, id, in.Kind, in.Ref, in.Remember, s.boardToday(b)); err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinance(w, r, b)
}

func (s *Server) postFinanceSync(w http.ResponseWriter, r *http.Request, b *db.Board) {
	if err := s.startSync(r.Context(), b); err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getFinance(w, r, b)
}
