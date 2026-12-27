// Package plaid is a small read-only Plaid client. It can link a bank, read account
// balances and transactions, and unlink. It never asks for a product that moves money,
// and it uses only endpoints that aren't billed per request.
package plaid

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Settings come from .env. The zero value means Plaid is off.
type Settings struct {
	Env      string // "sandbox" or "production"
	ClientID string
	Secret   string
	Key      []byte // encrypts access tokens at rest
	Problem  string // why Plaid is off although some settings are filled in
	BaseURL  string
}

// NewSettings checks the values from .env. A mistake turns Plaid off and explains why,
// instead of stopping the rest of the app. The text never includes a value.
func NewSettings(env, clientID, secret, key string) Settings {
	env = strings.ToLower(strings.TrimSpace(env))
	clientID, secret, key = strings.TrimSpace(clientID), strings.TrimSpace(secret), strings.TrimSpace(key)
	if clientID == "" && secret == "" {
		return Settings{}
	}
	raw, err := hex.DecodeString(key)
	switch {
	case clientID == "" || secret == "":
		return Settings{Problem: "PLAID_CLIENT_ID and PLAID_SECRET must both be set in .env"}
	case env != "sandbox" && env != "production":
		return Settings{Problem: "PLAID_ENV in .env must be sandbox or production"}
	case err != nil || len(raw) != 32:
		return Settings{Problem: "WORKDESK_FINANCE_KEY in .env must be 64 hex characters (openssl rand -hex 32)"}
	}
	return Settings{Env: env, ClientID: clientID, Secret: secret, Key: raw, BaseURL: "https://" + env + ".plaid.com"}
}

func (s *Settings) Enabled() bool { return s.BaseURL != "" }

// Seal encrypts an access token for storage. The item id is bound to it, so a stored
// token can't be moved to another row.
func (s *Settings) Seal(token, itemID string) ([]byte, error) {
	g, err := s.gcm()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	rand.Read(nonce)
	return g.Seal(nonce, nonce, []byte(token), []byte(itemID)), nil
}

func (s *Settings) open(sealed []byte, itemID string) (string, error) {
	g, err := s.gcm()
	if err != nil {
		return "", err
	}
	if len(sealed) < g.NonceSize() {
		return "", errKey
	}
	b, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], []byte(itemID))
	if err != nil {
		return "", errKey
	}
	return string(b), nil
}

var errKey = &Error{Code: CodeKey}

func (s *Settings) gcm() (cipher.AEAD, error) {
	b, err := aes.NewCipher(s.Key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Error codes the app acts on. The ones in lower case are its own.
const (
	CodeLogin   = "ITEM_LOGIN_REQUIRED"
	codeMutated = "TRANSACTIONS_SYNC_MUTATION_DURING_PAGINATION"
	CodeKey     = "wrong_key" // the stored token doesn't open with WORKDESK_FINANCE_KEY
	CodeNetwork = "no_answer"
)

// Error carries only Plaid's error code, which is safe to log and show.
type Error struct{ Code string }

func (e *Error) Error() string { return "plaid: " + e.Code }

// Code returns the safe code for any error from this package.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeNetwork
}

type Client struct {
	Settings
	HTTP *http.Client
}

func New(s Settings) *Client {
	return &Client{Settings: s, HTTP: &http.Client{Timeout: 40 * time.Second}}
}

var codeRE = regexp.MustCompile(`^[A-Z0-9_]{3,80}$`)

func (c *Client) call(ctx context.Context, path string, in map[string]any, out any) error {
	in["client_id"], in["secret"] = c.ClientID, c.Secret
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return &Error{CodeNetwork}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return &Error{CodeNetwork}
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Code string `json:"error_code"`
		}
		json.Unmarshal(raw, &e)
		if !codeRE.MatchString(e.Code) {
			e.Code = fmt.Sprintf("HTTP_%d", res.StatusCode)
		}
		return &Error{e.Code}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{"BAD_RESPONSE"}
	}
	return nil
}

// LinkToken starts Plaid Link: a new bank when sealed is nil, else signing in again to a
// linked one. With accounts, it also lets the person change which accounts are shared.
func (c *Client) LinkToken(ctx context.Context, userID, redirectURI string, sealed []byte, itemID string, accounts bool) (string, error) {
	in := map[string]any{
		"client_name": "Workdesk", "language": "en", "country_codes": []string{"US"},
		"user": map[string]any{"client_user_id": userID},
	}
	if strings.HasPrefix(redirectURI, "https://") {
		in["redirect_uri"] = redirectURI
	}
	if sealed == nil {
		in["products"] = []string{"transactions"}
	} else {
		token, err := c.open(sealed, itemID)
		if err != nil {
			return "", err
		}
		in["access_token"] = token
		if accounts {
			in["update"] = map[string]any{"account_selection_enabled": true}
		}
	}
	var out struct {
		LinkToken string `json:"link_token"`
	}
	err := c.call(ctx, "/link/token/create", in, &out)
	return out.LinkToken, err
}

// Exchange turns Link's public token into an access token, returned already encrypted.
func (c *Client) Exchange(ctx context.Context, publicToken string) (sealed []byte, itemID string, err error) {
	var out struct {
		AccessToken string `json:"access_token"`
		ItemID      string `json:"item_id"`
	}
	if err := c.call(ctx, "/item/public_token/exchange", map[string]any{"public_token": publicToken}, &out); err != nil {
		return nil, "", err
	}
	sealed, err = c.Seal(out.AccessToken, out.ItemID)
	return sealed, out.ItemID, err
}

// Remove ends the bank connection at Plaid.
func (c *Client) Remove(ctx context.Context, sealed []byte, itemID string) error {
	token, err := c.open(sealed, itemID)
	if err != nil {
		return err
	}
	return c.call(ctx, "/item/remove", map[string]any{"access_token": token}, &struct{}{})
}

type Account struct {
	ID, Name, Mask, Type, Subtype string
	Current, Available            *int64
}

type Transaction struct {
	ID, AccountID, PendingID string
	Date, Name, Merchant     string
	Cents                    int64 // positive is money out of the account
	Pending                  bool
}

// Data is everything new at one bank since the last cursor.
type Data struct {
	Institution    string
	ConsentExpires string // RFC 3339, empty when it doesn't expire
	Accounts       []Account
	Changed        []Transaction // added and modified
	Removed        []string
	Cursor         string // empty until the bank's first transactions are ready
}

// Fetch reads transactions, balances and consent. It never triggers a paid refresh.
func (c *Client) Fetch(ctx context.Context, sealed []byte, itemID, cursor string) (*Data, error) {
	token, err := c.open(sealed, itemID)
	if err != nil {
		return nil, err
	}
	d := &Data{}
	for try := 0; ; try++ {
		err = c.transactions(ctx, token, cursor, d)
		if err == nil {
			break
		}
		// The data changed while paging: start over from the saved cursor.
		if Code(err) != codeMutated || try == 2 {
			return nil, err
		}
	}
	var acc struct {
		Accounts []struct {
			ID       string `json:"account_id"`
			Name     string `json:"name"`
			Mask     string `json:"mask"`
			Type     string `json:"type"`
			Subtype  string `json:"subtype"`
			Balances struct {
				Current   *json.Number `json:"current"`
				Available *json.Number `json:"available"`
			} `json:"balances"`
		} `json:"accounts"`
	}
	if err := c.call(ctx, "/accounts/get", map[string]any{"access_token": token}, &acc); err != nil {
		return nil, err
	}
	for _, a := range acc.Accounts {
		x := Account{ID: a.ID, Name: a.Name, Mask: a.Mask, Type: a.Type, Subtype: a.Subtype}
		if x.Current, err = optCents(a.Balances.Current); err != nil {
			return nil, err
		}
		if x.Available, err = optCents(a.Balances.Available); err != nil {
			return nil, err
		}
		d.Accounts = append(d.Accounts, x)
	}
	var item struct {
		Item struct {
			Institution *string `json:"institution_name"`
			Consent     *string `json:"consent_expiration_time"`
			Error       *struct {
				Code string `json:"error_code"`
			} `json:"error"`
		} `json:"item"`
	}
	if err := c.call(ctx, "/item/get", map[string]any{"access_token": token}, &item); err != nil {
		return nil, err
	}
	// The other calls can answer from Plaid's copy while the bank connection is broken.
	if e := item.Item.Error; e != nil && codeRE.MatchString(e.Code) {
		return nil, &Error{e.Code}
	}
	if s := item.Item.Institution; s != nil {
		d.Institution = *s
	}
	if s := item.Item.Consent; s != nil {
		if t, err := time.Parse(time.RFC3339, *s); err == nil {
			d.ConsentExpires = t.UTC().Format(time.RFC3339)
		}
	}
	return d, nil
}

func (c *Client) transactions(ctx context.Context, token, cursor string, d *Data) error {
	d.Changed, d.Removed, d.Cursor = nil, nil, cursor
	for page := 0; page < 200; page++ {
		in := map[string]any{"access_token": token, "count": 500}
		if d.Cursor != "" {
			in["cursor"] = d.Cursor
		}
		type txn struct {
			ID         string      `json:"transaction_id"`
			AccountID  string      `json:"account_id"`
			PendingID  *string     `json:"pending_transaction_id"`
			Date       string      `json:"date"`
			Authorized *string     `json:"authorized_date"`
			Name       string      `json:"name"`
			Merchant   *string     `json:"merchant_name"`
			Amount     json.Number `json:"amount"`
			Pending    bool        `json:"pending"`
		}
		var out struct {
			Added    []txn `json:"added"`
			Modified []txn `json:"modified"`
			Removed  []struct {
				ID string `json:"transaction_id"`
			} `json:"removed"`
			Next string `json:"next_cursor"`
			More bool   `json:"has_more"`
		}
		if err := c.call(ctx, "/transactions/sync", in, &out); err != nil {
			return err
		}
		for _, t := range append(out.Added, out.Modified...) {
			x := Transaction{ID: t.ID, AccountID: t.AccountID, Date: t.Date, Name: t.Name, Pending: t.Pending}
			if t.PendingID != nil {
				x.PendingID = *t.PendingID
			}
			if t.Merchant != nil {
				x.Merchant = *t.Merchant
			}
			if t.Authorized != nil && *t.Authorized != "" {
				x.Date = *t.Authorized // the day it happened, not the day it posted
			}
			var err error
			if x.Cents, err = Cents(t.Amount); err != nil {
				return err
			}
			d.Changed = append(d.Changed, x)
		}
		for _, t := range out.Removed {
			d.Removed = append(d.Removed, t.ID)
		}
		d.Cursor = out.Next
		if !out.More {
			return nil
		}
	}
	return &Error{"TOO_MANY_PAGES"}
}

func optCents(n *json.Number) (*int64, error) {
	if n == nil {
		return nil, nil
	}
	c, err := Cents(*n)
	return &c, err
}

// Cents converts a JSON amount exactly, without floating point. Fractions of a cent are
// rounded half away from zero.
func Cents(n json.Number) (int64, error) {
	bad := &Error{"BAD_AMOUNT"}
	if len(n) > 30 {
		return 0, bad
	}
	r, ok := new(big.Rat).SetString(string(n))
	if !ok {
		return 0, bad
	}
	r.Mul(r, big.NewRat(100, 1))
	half := big.NewRat(1, 2)
	if r.Sign() < 0 {
		half.Neg(half)
	}
	r.Add(r, half)
	q := new(big.Int).Quo(r.Num(), r.Denom()) // truncates toward zero
	if !q.IsInt64() || q.CmpAbs(big.NewInt(1e13)) > 0 {
		return 0, bad
	}
	return q.Int64(), nil
}
