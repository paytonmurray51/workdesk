# Workdesk — build plan

Self-hosted dashboard where Claude routines post briefings, to-dos, timeboxes and
calendar/Jira snapshots, and people check things off. Design reference:
the "Chosen direction · Option C, outdoors" artboards in the Workdesk design canvas.

## Decisions so far

- Boards (Work, Personal, …), each with its own lists. Whole boards are shared per person.
- Sign-in with Google. Only invited emails can sign in.
- The app stores **no** email/calendar/Jira credentials. Claude reads those through its own
  connectors and posts results here. Items keep a link back (Jira issue, email, event).
- API for Claude: REST + an MCP server. Two ways in (decided 2026-10-10):
  - **Board API tokens** (`wdk_…`) for Claude Code / scripts: one board each, created and
    revoked in Settings, stored as SHA-256 hashes, secret shown once.
  - **OAuth 2.1** so workdesk can be added as a claude.ai custom connector (claude.ai can't
    send a fixed bearer header). Built into the binary: dynamic client registration, code +
    S256 PKCE, 1 h access / rotating 30-day refresh tokens, all hashed. Consent needs Google
    sign-in, and the person **picks which boards** the connector gets (can be several).
    Revoke under Settings → Connected apps. Client ID Metadata Documents aren't supported
    yet (DCR only).
  - Tokens and grants can never create or list other tokens (session-only endpoints).
- Timeboxes live on the dashboard only (never written to Google Calendar).
- Unfinished "Today" items carry over at midnight and keep a carried-days count.
- Work board has the "Your day" timebox schedule; Personal does not.
- Light ("trail day") and dark ("forest night") themes.
- Drag-and-drop layout per user.
- Hosted on Proxmox, as light as possible.
- A third seeded board, **Homelab** (2026-11-01, migration 006), for the homelab fleet's
  briefings and incidents (repo `paytonmurray51/homelab-fleet`). There is no "new board" UI;
  boards are added by migration.

- A fourth board, **Finance** (2026-12-24, migration 007, `boards.kind = 'finance'`), has its own
  screens instead of lists. See [Finance board](#finance-board).

## Stack (lightweight)

| Part | Choice | Why |
|---|---|---|
| Server | One Go binary (`net/http`), Go 1.26 | ~15 MB file, ~20–40 MB RAM, no runtime to install |
| Database | SQLite (pure-Go `modernc.org/sqlite`, WAL mode) | One file, no DB server |
| Frontend | Preact + Vite, embedded in the binary | ~30 KB JS; same CSS variables as the mockup |
| Drag & drop | SortableJS | Small, touch-friendly |
| Sign-in | Google OpenID Connect | Only invited emails allowed |
| MCP | Streamable HTTP at `/mcp` in the same binary | One process serves the UI, the API and MCP |

## Data model

- `users` (google sub, email, name)
- `boards` (name, color, timezone, has_schedule)
- `board_members` (board, user, role: owner / editor / checker / viewer)
- `api_tokens` (board, name, hashed token, prefix, last_used) — one per Claude routine
- `oauth_clients`, `oauth_grants` (+ `oauth_grant_boards`), `oauth_tokens` (codes, access and
  refresh tokens, hashed) — for MCP connectors
- `lists` (board, name, kind: daily | standing, sections)
- `items` (list, title, section, done, done_at, due, carried_days, source_type, source_id, source_url, position)
  - `done_at` lets a daily list show open items plus those checked since local midnight
  - `source_id` makes posts idempotent, so re-runs don't duplicate items
- `briefings` (board, markdown, stats JSON, source_id, created_at) — upsert by source_id
- `inbox_items` (board, type, title, snippet, url, reason, status: new / added / snoozed / dismissed,
  source_id) — re-push keeps status
- `widgets` (board, name, JSON payload) — calendar events, Jira issues snapshot
- `timeboxes` (board, date, start, end, kind: task / meeting / break, title, item_ids, accepted)
- `layouts` (user, board, JSON of box order and sizes)
- `finance_plans` (board, plan JSON, version), `finance_balances` (board, account, cents, as_of,
  paid_off_on), `finance_entries` (what happened: paychecks, rent, bills, transfers, extra
  payments, unplanned charges, with the balance changes each one made so it can be undone)
- `finance_items` (linked banks: encrypted access token, sync cursor, status), `finance_accounts`
  (balances, and which plan account each feeds), `finance_transactions` (and the entry each
  became)

## API (REST, bearer token or session cookie)

`{board}`, `{list}`, `{id}` are numeric ids. Built in milestone 2.

```
GET    /api/me
GET    /api/boards
GET    /api/boards/{board}/lists
POST   /api/boards/{board}/lists                 {name, kind}; same name returns existing (200)
GET    /api/lists/{list}/items?open=true
POST   /api/lists/{list}/items                   one or many, upsert by source_id
PATCH  /api/items/{id}                           {done, title, list_id}
POST   /api/boards/{board}/briefings             {markdown, stats, source_id}
GET    /api/boards/{board}/briefings/latest
POST   /api/boards/{board}/inbox                 one or many, upsert by source_id
GET    /api/boards/{board}/inbox?status=new
PATCH  /api/inbox/{id}                           {status: new|snoozed|dismissed, until}
POST   /api/inbox/{id}/add                       {list_id}; default Today, same board only
PUT    /api/boards/{board}/widgets/{name}        body = JSON payload
GET    /api/boards/{board}/widgets
PUT    /api/boards/{board}/days/{date}/timeboxes array or {boxes: [...]}, replaces the day
GET    /api/boards/{board}/days/{date}/timeboxes
PATCH  /api/boards/{board}/days/{date}/timeboxes {accepted}; accept or un-accept the day's plan
POST   /api/feedback                            {kind bug|idea|other, message, board, view, page}; files a GitHub issue (session only)
# finance boards only (404 elsewhere); amounts are integer cents
GET    /api/boards/{board}/finance               the calculated board
GET    /api/boards/{board}/finance/calendar?month=YYYY-MM
GET    /api/boards/{board}/finance/plan
PUT    /api/boards/{board}/finance/plan          {plan, version}; 409 if it changed meanwhile
POST   /api/boards/{board}/finance/preview       {plan}; next payday with an unsaved plan
POST   /api/boards/{board}/finance/balances      {balances: {account: cents}, settled: [entries]}
POST   /api/boards/{board}/finance/entries       {entries, adjust}; adjust also moves balances
DELETE /api/boards/{board}/finance/entries/{id}  undo
GET    /api/boards/{board}/finance/transactions?from&to
POST   /api/boards/{board}/finance/transactions/{id}/match  {kind, ref, remember}
POST   /api/boards/{board}/finance/sync          runs in the background; 5-minute wait
# session only (Settings UI)
GET      /api/boards/{board}/finance/banks       DELETE .../finance/banks/{id}
POST     /api/boards/{board}/finance/link        and .../link/done (used by the /finance/link page)
PUT      /api/boards/{board}/finance/accounts/{id}  {role}
GET|POST /api/boards/{board}/tokens   DELETE /api/tokens/{id}
GET      /api/connections             DELETE /api/connections/{id}
```

OAuth endpoints: `/.well-known/oauth-protected-resource[/mcp]`,
`/.well-known/oauth-authorization-server`, `/oauth/register`, `/oauth/authorize`, `/oauth/token`.

## MCP tools (same logic as the API)

`list_boards`, `post_briefing`, `list_lists`, `create_list`, `list_open_items`,
`add_items`, `update_item`, `push_inbox`, `set_widget`, `propose_timeboxes`,
`clear_board` (added 2026-10-10: erases a board's items, briefings, inbox, widgets and
timeboxes; keeps the board, lists, tokens and connections; `confirm` must be the exact board
name; annotated destructive; no undo; logged with who did it. REST:
`POST /api/boards/{board}/clear {confirm}`).

Streamable HTTP at `/mcp` (official Go SDK, stateless, JSON responses). Boards can be named
by name or id; with a single-board token the board may be omitted. Lists default to the
board's "Today". Unauthenticated calls get `401` with `WWW-Authenticate: Bearer
resource_metadata=…` so connectors discover OAuth. Sample routine prompt:
[docs/routines/morning-brief.md](routines/morning-brief.md).

`clear_board` always refuses the Finance board.

Finance tools are listed only for connections granted the Finance board. Read:
`finance_summary`, `finance_next_payday`, `finance_goal_vs_actual`, `finance_upcoming_bills`,
`finance_transactions`, `finance_debts`, `finance_funds`, `finance_get_plan`,
`finance_bank_accounts`. Sync: `finance_sync`. Write (labelled as such): `finance_update_plan`
(needs the current version and refuses to drop items unless told to), `finance_set_balances`,
`finance_set_bank_account`, `finance_match_transaction` and `finance_record`. No tool can link or
unlink a bank: only the signed-in person can.

## Finance board

All rules are in `internal/finance`, a pure package with tests. Nothing is estimated by AI.

- **Paydays:** the 15th and the 30th by default (the second can be the last business day
  instead), moved earlier when that isn't a business day. Bank holidays follow the Federal Reserve calendar.
- **Pay period:** switches when every paycheck for a payday has been recorded. Until that
  payday's extra payment is recorded, the board shows it as "ready to send".
- **Amount to send** = Bills balance + paychecks not yet received - transfers not yet made
  - unpaid bills due before the following payday (overdue ones included) - floor. Never
  negative; a shortfall is shown instead.
- **Rent** counts only once it arrives, then stays reserved until the bill it's held for is paid.
- **Order:** Emergency fund up to its target, credit cards by highest rate, then loans in the
  plan's order. A 0% promo card keeps its fixed payment and warns if it won't clear in time.
- **Paid-off debts:** the split percentage of the payment stays in the amount to send and the
  rest is added to giving, half on each payday, starting the payday after it's paid off.
- **Tracked only:** other debts (such as a mortgage) and funds (such as a 401(k)) can be added
  by hand and don't affect the amount to send.
- **Linked bills:** marking a debt's bill paid lowers its balance by the estimated principal.
- **Occurrences** are keyed by month (`2026-12`) or payday (`2026-12/2`), so changing a due day
  later doesn't make old items look unpaid. New items count from the day they're added.
- **Access:** connections and tokens list their boards by id, so existing ones don't get
  Finance, and the consent page leaves it unticked.

### Bank sync (Plaid, optional)

- **Read-only.** The only product requested is `transactions`. Endpoints used: link/token/create,
  public_token/exchange, accounts/get, transactions/sync, item/get, item/remove. The paid refresh
  and real-time balance endpoints are not used, so data is as fresh as Plaid's own updates.
- **Off until configured** in `.env` (`PLAID_ENV`, `PLAID_CLIENT_ID`, `PLAID_SECRET`,
  `WORKDESK_FINANCE_KEY`). A wrong setting turns it off with a message; the app still runs.
- **Tokens** are encrypted with AES-256-GCM. Logs hold only row ids and Plaid error codes.
- **Linking** happens on `/finance/link`, the only page whose CSP allows Plaid's script. It's
  also the redirect URI for banks that sign in on their own site.
- **When:** daily after 6:00 board time, hourly after a failure, daily while a bank needs signing
  in again. "Sync now" waits 5 minutes between syncs, enforced by the server.
- **Balances:** Bills and the funds use the available balance (pending charges already out), or the
  current one when the bank gives no available balance. Debts use what's owed. Linked balances can't be typed over. Something marked done by hand counts
  against the bank's balance until the bank shows it, for up to 7 days.
- **Matching** (`internal/finance/match.go`), for the Bills account from the plan's start date:
  a hand-made entry with the same amount; then the item whose "bank name contains" text appears;
  then the only open item with that exact amount; else unplanned. On a bill that pays a debt, a
  second or much larger payment is an extra payment. A choice made by a person is kept.
- **Pending charges** that post keep their row through `pending_transaction_id`, so nothing is
  counted twice.
- **Environments don't mix:** sandbox banks must be unlinked before linking real ones, and
  unlinking a sandbox bank removes its data. Unlinking a real one keeps the history and the last
  balances. The trial allows 10 production connections in total, including unlinked ones.

Phases: 1. board, plan editor and rules, with balances entered by hand; 2. MCP tools; 3. Plaid
and Sync now. **All built 2026-12-24.**

## Background jobs (inside the binary)

- Midnight per board timezone: move unchecked Today items to the next day (skip weekends on
  boards marked work-days-only), increment `carried_days`.
- Daily after 6:00: sync linked banks (see [Bank sync](#bank-sync-plaid-optional)).
- Not built yet: nightly SQLite backup to `/var/lib/workdesk/backups` (keep 14).

## Deploy on Proxmox

- Target: existing Docker VM `docker-host` at `192.168.50.85` (AMD64), alongside other
  containers. Proxmox host is `192.168.50.115`.
- One small container: a static linux/amd64 Go binary in a distroless/scratch image
  (~20 MB image, ~30 MB RAM), run with `docker compose`. Data in a named volume
  (`workdesk-data:/data`, SQLite file `/data/workdesk.db`). Settings via `.env`
  (Google OAuth client, session secret, base URL, time zone).
- Public hostname `workdesk.voodootechlabs.com` as a new public-hostname route on the
  existing `cloudflared` container on docker-host. Needed so cloud Claude routines can reach
  the API and MCP.
  - cloudflared (token mode, plain `docker run`) is only on Docker's default `bridge`
    network, which has no container-name DNS, and the other services on docker-host are
    reached by host port. So workdesk does the same: compose publishes
    `172.17.0.1:8080` (docker0 gateway) and `127.0.0.1:8080`, not the LAN, and the tunnel
    route is `http://172.17.0.1:8080`. No `TUNNEL_NETWORK` setting; cloudflared is untouched.
- Container: `gcr.io/distroless/static-debian12:nonroot` (built image ~14 MB),
  `container_name: workdesk`, read-only root fs, all capabilities dropped, 128 MB memory
  limit, healthcheck via `/workdesk healthcheck` (→ `GET /healthz`).
  `no-new-privileges` is off because on docker-host it makes exec fail.
- Updates: GitHub Actions builds and pushes the image to GHCR (private) on each tag;
  `docker compose pull && docker compose up -d` on the VM.
- Backups: Proxmox vzdump of the VM, plus (not built yet) nightly SQLite copies inside the data volume.

## Work board schedule defaults

- Time zone America/Chicago. Workday 7:00 – 3:30 (some days to 4:00), lunch hour, 15 min buffer after meetings,
  last 15 min = wrap-up and carry-over. Editable per board.

## Feedback

A small Feedback button (top right, signed-in people only) files a GitHub issue in
`WORKDESK_FEEDBACK_REPO` with a fine-grained token (`WORKDESK_FEEDBACK_GITHUB_TOKEN`, Issues
read/write on that one repo, kept in `.env`). The issue adds who sent it, the board/page and
the running version (`VERSION` build arg, the git commit). 10 per person per hour. With no token
the button is hidden.

## Milestones

1. Skeleton: Go server, SQLite migrations, Google sign-in, boards and lists, Today list UI.
   **Done 2026-10-10.** Only `WORKDESK_ADMIN_EMAILS` can sign in (rechecked on every
   request) until invites land in milestone 5; admins see every board. Seeds Work
   (`has_schedule`) and Personal, each with a daily "Today" list. API so far (session cookie
   only): `GET /api/me`, `GET /api/boards`, `GET /api/boards/{board}/lists`,
   `GET|POST /api/lists/{list}/items`, `PATCH /api/items/{id}` (done, title), `DELETE /api/items/{id}` (added 2026-10-11 for the Home Assistant to-do sync; since 2026-10-14 also the × on each to-do. Removing an item with a source_id records it in `removed_items`, so `add_items` skips that source_id on that list and reports it in `skipped`; adding the same entry from the inbox clears it).
2. API + tokens + MCP server; a sample Claude routine prompt that posts a briefing.
   **Done 2026-10-10.** Also: OAuth for claude.ai connectors (see Decisions), Settings page
   (MCP URL, tokens, connected apps), and the Morning brief tile shows the latest briefing.
3. Outdoors tile UI: brief, progress, lists, Jira/calendar widgets, inbox triage, themes.
   **Done 2026-10-10.** 12-column tile grid (single column on phones), refresh every minute
   and on tab focus. Inbox triage: Add to Today / Snooze (until 7:00 tomorrow, board time
   zone; `inbox_items.snoozed_until`) / Dismiss, via `PATCH /api/inbox/{id}` and
   `POST /api/inbox/{id}/add`. Widget payloads the UI understands:
   - `calendar`: `{date, events: [{title, start "HH:MM", end, location, url, id}]}`
   - `jira`: `{issues: [{key, summary, status, priority, due "YYYY-MM-DD", url}]}`
   Calendar/Jira tiles appear once a routine has posted them.
4. Timeboxes ("Your day"), carry-over job, carry-over review.
   **Done 2026-10-11.** "Your day" tile on `has_schedule` boards: Claude's proposed blocks
   with the linked to-dos as checkboxes, "now" marker, Accept plan / Back to proposed
   (`PATCH .../timeboxes {accepted}`). Carry-over job runs every minute in the server and,
   once per board-local day, bumps `carried_days` on open items in daily lists created before
   today (`boards.rolled_over_on`; weekends don't count on work boards). `set_widget`
   validates `jira`/`calendar` payloads, accepts common variants (Jira's `fields.*`,
   `items`/`tickets`, ISO datetimes) and rewrites them to the tile shape; bad payloads and
   timeboxes get a 400 / tool error that says exactly what to fix.
5. Sharing and roles, drag-and-drop layouts, phone layout.
6. Proxmox install script, systemd unit, release workflow, backups.
