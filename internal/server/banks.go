package server

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/paytonmurray51/workdesk/internal/db"
	"github.com/paytonmurray51/workdesk/internal/plaid"
)

// Bank connections: linking through Plaid, the daily sync and "Sync now". Logs carry only
// ids and Plaid's error codes, never tokens, names or amounts.

const (
	linkPath    = "/finance/link"
	syncWait    = 5 * time.Minute // between syncs a person starts
	syncHour    = 6               // the daily sync runs after this hour, board time
	consentWarn = 14 * 24 * time.Hour
	trialItems  = 10
	firstHour   = time.Hour // how long a new bank gets to prepare its first transactions
)

type banks struct {
	plaid *plaid.Client
	mu    sync.Mutex
	busy  bool                  // a sync is running
	links map[int64]pendingLink // by user, for when the bank sends them back
}

// pendingLink is a Link session in progress. Some banks leave the page to sign in, and the
// return trip needs the same link token.
type pendingLink struct {
	token   string
	item    int64 // signing in again to this one, or 0 for a new bank
	expires time.Time
}

func (s *Server) bankRoutes(mux *http.ServeMux) {
	// Linking and unlinking are for the signed-in person only: no token or connector can.
	mux.Handle("GET /api/boards/{board}/finance/banks", s.bankOwner(s.getBanks))
	mux.Handle("POST /api/boards/{board}/finance/link", s.bankOwner(s.postLink))
	mux.Handle("POST /api/boards/{board}/finance/link/done", s.bankOwner(s.postLinkDone))
	mux.Handle("DELETE /api/boards/{board}/finance/banks/{id}", s.bankOwner(s.deleteBank))
	mux.Handle("PUT /api/boards/{board}/finance/accounts/{id}", s.bankOwner(s.putBankAccount))
}

func (s *Server) bankOwner(h func(http.ResponseWriter, *http.Request, *principal, *db.Board)) http.Handler {
	return s.sessionOnly(func(w http.ResponseWriter, r *http.Request, p *principal) {
		b, ok := s.pathBoard(w, r, p)
		if !ok {
			return
		}
		if b.Kind != db.BoardFinance {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		h(w, r, p, b)
	})
}

// Bank states the UI shows.
const (
	bankOK      = "ok"
	bankNew     = "new"      // linked, first sync not finished
	bankLogin   = "login"    // needs signing in again
	bankFailed  = "failed"   // the last sync failed; it's retried
	bankOther   = "other"    // linked in the other Plaid environment
	bankExpires = "expiring" // works, but consent ends soon
)

type bankStatus struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Error    string `json:"error"` // Plaid's error code
	SyncedAt string `json:"synced_at"`
	Expires  string `json:"expires"`
}

type syncStatus struct {
	Enabled  bool         `json:"enabled"`
	Problem  string       `json:"problem"` // why it's off although some settings are there
	Sandbox  bool         `json:"sandbox"`
	Running  bool         `json:"running"`
	Wait     int          `json:"wait_seconds"` // until Sync now works again
	SyncedAt string       `json:"synced_at"`    // the oldest bank's last good sync
	Banks    []bankStatus `json:"banks"`
}

func (s *Server) bankState(i *db.FinanceItem) string {
	exp, err := time.Parse(time.RFC3339, i.ConsentExpires)
	created, _ := time.Parse(time.RFC3339, i.CreatedAt)
	switch {
	case i.Env != s.cfg.Plaid.Env && s.cfg.Plaid.Enabled():
		return bankOther
	case needsLogin(i.ErrorCode) || err == nil && exp.Before(s.now()):
		return bankLogin
	case i.ErrorCode != "":
		return bankFailed
	case i.SyncedAt == "" || i.Cursor == "" && s.now().Sub(created) < firstHour:
		return bankNew // a bank with only loans may never have transactions
	case err == nil && exp.Before(s.now().Add(consentWarn)):
		return bankExpires
	}
	return bankOK
}

// needsLogin reports whether only the person can fix an error, by signing in again.
func needsLogin(code string) bool {
	switch code {
	case plaid.CodeLogin, "INVALID_CREDENTIALS", "INSUFFICIENT_CREDENTIALS", "ACCESS_NOT_GRANTED", "NO_ACCOUNTS",
		"PASSWORD_RESET_REQUIRED", "USER_SETUP_REQUIRED", "ITEM_LOCKED", "INVALID_MFA", "MFA_NOT_SUPPORTED":
		return true
	}
	return false
}

func (s *Server) syncStatus(ctx context.Context, b *db.Board) (*syncStatus, error) {
	items, _, err := s.store.FinanceItems(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	return s.statusOf(items), nil
}

func (s *Server) statusOf(items []db.FinanceItem) *syncStatus {
	st := &syncStatus{Enabled: s.cfg.Plaid.Enabled(), Problem: s.cfg.Plaid.Problem, Sandbox: s.cfg.Plaid.Env == "sandbox", Banks: []bankStatus{}}
	var last string
	for i := range items {
		it := &items[i]
		bs := bankStatus{ID: it.ID, Name: it.Institution, State: s.bankState(it), Error: it.ErrorCode, SyncedAt: it.SyncedAt, Expires: it.ConsentExpires}
		if bs.Name == "" {
			bs.Name = "New bank"
		}
		st.Banks = append(st.Banks, bs)
		if i == 0 || it.SyncedAt < st.SyncedAt {
			st.SyncedAt = it.SyncedAt
		}
		last = max(last, it.TriedAt)
	}
	if t, err := time.Parse(time.RFC3339, last); err == nil {
		if left := t.Add(syncWait).Sub(s.now()); left > 0 {
			st.Wait = int(left.Seconds()) + 1
		}
	}
	s.banks.mu.Lock()
	st.Running = s.banks.busy
	s.banks.mu.Unlock()
	return st
}

// startSync begins a sync a person asked for. It returns at once; the board shows progress.
func (s *Server) startSync(ctx context.Context, b *db.Board) error {
	items, _, err := s.store.FinanceItems(ctx, b.ID)
	if err != nil {
		return err
	}
	st := s.statusOf(items)
	switch {
	case !st.Enabled:
		return db.FinanceError{Err: errors.New("bank sync isn't set up")}
	case len(items) == 0:
		return db.FinanceError{Err: errors.New("no bank is linked")}
	case st.Running:
		return nil // already on its way
	case st.Wait > 0:
		return db.FinanceError{Err: fmt.Errorf("synced less than 5 minutes ago; try again in %d:%02d", st.Wait/60, st.Wait%60)}
	}
	s.syncItems(b, items)
	return nil
}

// syncItems runs in the background, one sync at a time. It reports false when one is
// already running.
func (s *Server) syncItems(b *db.Board, items []db.FinanceItem) bool {
	s.banks.mu.Lock()
	defer s.banks.mu.Unlock()
	if s.banks.busy {
		return false
	}
	s.banks.busy = true
	go func() {
		defer func() {
			s.banks.mu.Lock()
			s.banks.busy = false
			s.banks.mu.Unlock()
		}()
		for i := range items {
			if items[i].Env == s.cfg.Plaid.Env {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				s.syncItem(ctx, b, &items[i])
				cancel()
			}
		}
	}()
	return true
}

func (s *Server) syncItem(ctx context.Context, b *db.Board, it *db.FinanceItem) {
	d, err := s.banks.plaid.Fetch(ctx, it.Token, it.ItemID, it.Cursor)
	if err != nil {
		slog.Warn("bank sync failed", "bank", it.ID, "code", plaid.Code(err))
		if err := s.store.FailFinanceSync(ctx, it.ID, plaid.Code(err)); err != nil {
			slog.Error("bank sync: save status", "bank", it.ID)
		}
		return
	}
	if err := s.store.SaveFinanceSync(ctx, b.ID, it.ID, d, s.boardToday(b)); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return // unlinked meanwhile
		}
		// Store errors could quote data, so only say that it failed.
		slog.Error("bank sync: could not save", "bank", it.ID)
		s.store.FailFinanceSync(ctx, it.ID, "not_saved")
		return
	}
	slog.Info("bank synced", "bank", it.ID)
}

// bankJob syncs banks that are due: daily after 6:00 board time, hourly after a failure,
// and every minute at first while a new bank gets its transactions ready.
func (s *Server) bankJob(ctx context.Context) {
	if !s.cfg.Plaid.Enabled() {
		return
	}
	boards, err := s.store.AllBoards(ctx)
	if err != nil {
		return // the carry-over job already logs this
	}
	for i := range boards {
		b := &boards[i]
		if b.Kind != db.BoardFinance {
			continue
		}
		items, _, err := s.store.FinanceItems(ctx, b.ID)
		if err != nil {
			slog.Error("bank sync: list banks", "board", b.ID)
			continue
		}
		var due []db.FinanceItem
		for _, it := range items {
			if s.bankDue(b, &it) {
				due = append(due, it)
			}
		}
		if len(due) > 0 {
			s.syncItems(b, due)
		}
	}
}

func (s *Server) bankDue(b *db.Board, it *db.FinanceItem) bool {
	if it.Env != s.cfg.Plaid.Env {
		return false
	}
	loc, err := time.LoadLocation(b.Timezone)
	if err != nil {
		loc = time.UTC
	}
	now := s.now()
	// A sync counts for a day once it ran after that day's sync hour.
	slot := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), syncHour, 0, 0, 0, loc)
	if now.Before(slot) {
		slot = slot.AddDate(0, 0, -1)
	}
	at := func(ts string) time.Time {
		t, _ := time.Parse(time.RFC3339, ts)
		return t
	}
	tried := at(it.TriedAt)
	switch {
	case needsLogin(it.ErrorCode):
		return tried.Before(slot) // banks sometimes fix themselves; look once a day
	case it.ErrorCode != "":
		return now.Sub(tried) >= time.Hour
	case it.Cursor == "" && now.Sub(at(it.CreatedAt)) < firstHour:
		return now.Sub(tried) >= time.Minute
	}
	return at(it.SyncedAt).Before(slot)
}

type banksOut struct {
	Sync  *syncStatus      `json:"sync"`
	Items []db.FinanceItem `json:"items"`
	Used  int              `json:"trial_used"`
	Trial int              `json:"trial_max"`
}

func (s *Server) getBanks(w http.ResponseWriter, r *http.Request, _ *principal, b *db.Board) {
	items, used, err := s.store.FinanceItems(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, banksOut{Sync: s.statusOf(items), Items: items, Used: used, Trial: trialItems})
}

func findItem(items []db.FinanceItem, id int64) *db.FinanceItem {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func writePlaidErr(w http.ResponseWriter, what string, err error) {
	slog.Warn(what, "code", plaid.Code(err))
	msg := "Plaid didn't accept that (" + plaid.Code(err) + ")"
	switch plaid.Code(err) {
	case plaid.CodeNetwork:
		msg = "Plaid didn't answer; try again"
	case plaid.CodeKey:
		msg = "WORKDESK_FINANCE_KEY changed since this bank was linked, so its access can't be opened; unlink it and link it again"
	case "INVALID_API_KEYS":
		msg = "Plaid refused PLAID_CLIENT_ID or PLAID_SECRET; check that they match PLAID_ENV"
	}
	writeErr(w, http.StatusBadGateway, msg)
}

// postLink starts Plaid Link, or with resume returns the session a bank's sign-in page
// interrupted. {item} signs in again to a linked bank; {accounts} also changes its accounts.
func (s *Server) postLink(w http.ResponseWriter, r *http.Request, p *principal, b *db.Board) {
	var in struct {
		Item     int64 `json:"item"`
		Accounts bool  `json:"accounts"`
		Resume   bool  `json:"resume"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if !s.cfg.Plaid.Enabled() {
		writeErr(w, http.StatusBadRequest, "bank linking isn't set up")
		return
	}
	if in.Resume {
		s.banks.mu.Lock()
		l, ok := s.banks.links[p.user.ID]
		s.banks.mu.Unlock()
		if !ok || l.expires.Before(s.now()) {
			writeErr(w, http.StatusGone, "this sign-in ran out; start again from Settings")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": l.token, "item": l.item})
		return
	}
	st, err := s.store.Finance(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if st.Version == 0 {
		writeErr(w, http.StatusBadRequest, "save the finance plan first")
		return
	}
	items, _, err := s.store.FinanceItems(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	var sealed []byte
	var itemID string
	if in.Item != 0 {
		it := findItem(items, in.Item)
		if it == nil || it.Env != s.cfg.Plaid.Env {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		sealed, itemID = it.Token, it.ItemID
	} else {
		for i := range items {
			if items[i].Env != s.cfg.Plaid.Env {
				writeErr(w, http.StatusBadRequest, "unlink the banks from the other Plaid environment first, so test and real data don't mix")
				return
			}
		}
	}
	token, err := s.banks.plaid.LinkToken(r.Context(), fmt.Sprintf("workdesk-%d", p.user.ID), s.cfg.BaseURL+linkPath, sealed, itemID, in.Accounts)
	if err != nil {
		writePlaidErr(w, "link token", err)
		return
	}
	s.banks.mu.Lock()
	s.banks.links[p.user.ID] = pendingLink{token: token, item: in.Item, expires: s.now().Add(4 * time.Hour)}
	s.banks.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "item": in.Item})
}

// postLinkDone finishes Link and starts the first sync. After signing in again there's
// nothing to exchange: the stored access token keeps working.
func (s *Server) postLinkDone(w http.ResponseWriter, r *http.Request, p *principal, b *db.Board) {
	var in struct {
		PublicToken string `json:"public_token"`
		Institution string `json:"institution"`
		Item        int64  `json:"item"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if !s.cfg.Plaid.Enabled() || in.Item == 0 && in.PublicToken == "" || len(in.Institution) > 200 {
		writeErr(w, http.StatusBadRequest, "invalid input")
		return
	}
	id := in.Item
	if id == 0 {
		sealed, itemID, err := s.banks.plaid.Exchange(r.Context(), in.PublicToken)
		if err != nil {
			writePlaidErr(w, "link bank", err)
			return
		}
		if id, err = s.store.AddFinanceItem(r.Context(), b.ID, s.cfg.Plaid.Env, itemID, in.Institution, sealed); err != nil {
			// Don't leave access open at Plaid that Workdesk doesn't know about.
			s.banks.plaid.Remove(r.Context(), sealed, itemID)
			slog.Error("link bank: could not save")
			writeErr(w, http.StatusInternalServerError, "couldn't save the bank; try again")
			return
		}
		slog.Info("bank linked", "bank", id, "user", p.user.ID)
	}
	s.banks.mu.Lock()
	delete(s.banks.links, p.user.ID)
	s.banks.mu.Unlock()
	items, _, err := s.store.FinanceItems(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	it := findItem(items, id)
	if it == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	s.syncItems(b, []db.FinanceItem{*it}) // if one is running, the job picks this up
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteBank(w http.ResponseWriter, r *http.Request, p *principal, b *db.Board) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	items, _, err := s.store.FinanceItems(r.Context(), b.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	it := findItem(items, id)
	if it == nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	// End access at Plaid first. If Plaid can't be reached, keep the token so it can be
	// tried again; if the token can't be used from here, erasing it is all that's left.
	if it.Env == s.cfg.Plaid.Env {
		if err := s.banks.plaid.Remove(r.Context(), it.Token, it.ItemID); err != nil {
			switch plaid.Code(err) {
			case plaid.CodeKey, "ITEM_NOT_FOUND", "INVALID_ACCESS_TOKEN":
			default:
				writePlaidErr(w, "unlink bank", err)
				return
			}
		}
	}
	if err := s.store.UnlinkFinanceItem(r.Context(), b.ID, id); err != nil {
		writeFinanceErr(w, err)
		return
	}
	slog.Info("bank unlinked", "bank", id, "user", p.user.ID)
	s.getBanks(w, r, p, b)
}

func (s *Server) putBankAccount(w http.ResponseWriter, r *http.Request, p *principal, b *db.Board) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if !decodeBody(w, r, &in) {
		return
	}
	if err := s.store.SetFinanceRole(r.Context(), b.ID, id, in.Role, s.boardToday(b)); err != nil {
		writeFinanceErr(w, err)
		return
	}
	s.getBanks(w, r, p, b)
}

//go:embed link.html
var linkHTML string

var linkTmpl = template.Must(template.New("link").Parse(linkHTML))

// linkPage hosts Plaid Link. It's separate from the app so that only this page may load
// Plaid's script, and it's where banks send people back after signing in.
func (s *Server) linkPage(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(r)
	if err != nil || p.kind != "session" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	boards, err := s.boards(r.Context(), p)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	var board int64
	for _, b := range boards {
		if b.Kind == db.BoardFinance {
			board = b.ID
			break
		}
	}
	if board == 0 || !s.cfg.Plaid.Enabled() {
		http.Redirect(w, r, "/#settings", http.StatusFound)
		return
	}
	raw := make([]byte, 16)
	rand.Read(raw)
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"' https://cdn.plaid.com/link/v2/stable/link-initialize.js; "+
		"frame-src https://cdn.plaid.com/; connect-src 'self' "+s.cfg.Plaid.BaseURL+"; style-src 'unsafe-inline'; img-src 'self' data: https://cdn.plaid.com/; "+
		"frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	linkTmpl.Execute(w, map[string]any{"Nonce": nonce, "Board": board})
}
