import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { api } from './api.js';
import { boardNow } from './tiles.jsx';
import { Field, fmt, Money, MoneyInput } from './money.jsx';

const REFRESH_MS = 60_000;

const day = (d, opts = { weekday: 'short', month: 'short', day: 'numeric' }) =>
  new Date(`${d}T12:00:00`).toLocaleDateString('en-US', opts);
const short = (d) => day(d, { month: 'short', day: 'numeric' });
const longDate = (d) => day(d, { month: 'short', day: 'numeric', year: 'numeric' });
const rate = (bp) => `${bp / 100}%`;
const daysBetween = (a, b) => Math.round((Date.parse(b) - Date.parse(a)) / 86_400_000);

export function FinanceBoard({ board, hello, onPlan }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [dialog, setDialog] = useState(null);

  const load = useCallback(async () => {
    try {
      setData(await api.finance(board.id));
    } catch (e) {
      setError(e.message);
    }
  }, [board.id]);

  useEffect(() => {
    load();
    const refresh = () => document.visibilityState === 'visible' && load();
    const t = setInterval(refresh, REFRESH_MS);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      clearInterval(t);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [load]);

  // Every write returns the recalculated board.
  const save = async (promise) => {
    setData(await promise);
    setDialog(null);
  };
  const undo = async (row) => {
    if (!confirm(`Undo "${row.name}"? Its balance changes are undone too.`)) return;
    try {
      setData(await api.deleteFinanceEntry(board.id, row.entry_id));
    } catch (e) {
      setError(e.message);
    }
  };

  const s = data?.summary;
  const today = s?.today || boardNow(board.timezone || undefined).date;
  const mark = (row) => setDialog(<MarkDialog board={board} row={row} today={today} onSave={save} onClose={() => setDialog(null)} />);
  const enter = () => setDialog(<BalancesDialog board={board} s={s} onSave={save} onClose={() => setDialog(null)} />);
  const update = (acct) => setDialog(<UpdateDialog board={board} acct={acct} onSave={save} onClose={() => setDialog(null)} />);
  const match = (row) => setDialog(<MatchDialog board={board} row={row} onSave={save} onClose={() => setDialog(null)} />);
  const syncNow = async () => {
    try {
      setData(await api.syncFinance(board.id));
    } catch (e) {
      setError(e.message);
    }
  };
  const running = data?.sync.running;
  useEffect(() => {
    if (!running) return;
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
  }, [running, load]);
  const charge = () => setDialog(<ChargeDialog board={board} today={today} onSave={save} onClose={() => setDialog(null)} />);

  return (
    <div class="desk">
      {hello}
      {error && (
        <p class="tile error" role="alert">
          {error}{' '}
          <button type="button" class="btn ghost" onClick={() => setError('')}>Dismiss</button>
        </p>
      )}
      {!data ? (
        !error && <p class="muted">Loading…</p>
      ) : !data.has_plan ? (
        <section class="tile">
          <h2 style={{ marginTop: 0 }}>Set up your plan</h2>
          <p>Add your paychecks, bills and debts, then enter today’s balances. Finance works out the rest.</p>
          <button type="button" class="btn primary" onClick={onPlan}>Set up the plan</button>
        </section>
      ) : (
        <>
          <div class="fin-bar">
            <span class="muted grow" role="status">
              {data.sync.banks.length > 0
                ? running ? 'Syncing. You’re seeing the last saved numbers.' : `Last sync: ${when(data.sync.synced_at)}`
                : s.balances_as_of ? `Balances entered by hand · Bills ${short(s.balances_as_of)}` : 'No balances entered yet'}
            </span>
            <button type="button" class="btn ghost" onClick={onPlan}>Edit plan</button>
            {data.sync.banks.length > 0 ? (
              <>
                <button type="button" class="btn" onClick={enter}>Enter balances</button>
                <SyncButton sync={data.sync} onSync={syncNow} onReady={load} />
              </>
            ) : (
              <button type="button" class="btn primary" onClick={enter}>Enter balances</button>
            )}
          </div>
          <BankBanners sync={data.sync} />
          <Banners s={s} onReview={enter} onMove={() => mark({ kind: 'move', ref: s.suggest.ref, occ: '', name: `Irregular fund to ${s.suggest.name}`, plan_cents: s.suggest.cents })} />
          <div class="tiles grid">
            <PaydayTile s={s} onSent={mark} />
            <PeriodTile s={s} />
            <GoalTile s={s} onMark={mark} onUndo={undo} onCharge={charge} onMatch={match} />
            <FundsTile s={s} onUpdate={update} onPlan={onPlan} />
            <CalendarTile board={board} s={s} />
            <DebtsTile s={s} onUpdate={update} onPlan={onPlan} />
          </div>
        </>
      )}
      {dialog}
    </div>
  );
}

function Banner({ tone, children, action }) {
  return (
    <div class={`tile banner ${tone}`}>
      <p>{children}</p>
      {action}
    </div>
  );
}

const when = (ts) => {
  if (!ts) return 'not yet';
  const d = new Date(ts);
  const time = d.toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' });
  return d.toDateString() === new Date().toDateString()
    ? `today, ${time}`
    : `${d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })}, ${time}`;
};

// Counts down the wait between syncs. The server enforces it too.
function SyncButton({ sync, onSync, onReady }) {
  const [left, setLeft] = useState(sync.wait_seconds);
  useEffect(() => {
    setLeft(sync.wait_seconds);
    if (!sync.wait_seconds) return;
    const end = Date.now() + sync.wait_seconds * 1000;
    const t = setInterval(() => {
      const n = Math.max(0, Math.ceil((end - Date.now()) / 1000));
      setLeft(n);
      if (n === 0) {
        clearInterval(t);
        onReady();
      }
    }, 1000);
    return () => clearInterval(t);
  }, [sync]);
  const text = sync.running ? 'Syncing…' : left > 0 ? `Sync again in ${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}` : 'Sync now';
  return <button type="button" class="btn primary num" disabled={sync.running || left > 0 || !sync.enabled} onClick={onSync}>{text}</button>;
}

function BankBanners({ sync }) {
  const since = (b) => (b.synced_at ? ` Its balances are from ${when(b.synced_at)}.` : '');
  const relink = (b) => <a class="btn primary" href={`/finance/link?item=${b.id}`}>Sign in again</a>;
  return (
    <>
      {sync.problem && <Banner tone="bad"><strong>Bank sync is off.</strong> {sync.problem}.</Banner>}
      {!sync.enabled && !sync.problem && sync.banks.length > 0 && (
        <Banner tone="bad"><strong>Bank sync is off.</strong> The Plaid settings are missing from .env, so bank balances don’t update.</Banner>
      )}
      {sync.enabled && sync.sandbox && sync.banks.length > 0 && (
        <Banner tone="info"><strong>Test bank linked.</strong> These bank numbers are made up. Unlink it in Settings before you rely on this page.</Banner>
      )}
      {sync.enabled && sync.banks.map((b) =>
        b.state === 'login' ? (
          <Banner key={b.id} tone="warnb" action={relink(b)}><strong>{b.name} needs you to sign in again.</strong>{since(b)}</Banner>
        ) : b.state === 'failed' ? (
          <Banner key={b.id} tone="bad">
            <strong>{b.name} didn’t sync.</strong>{since(b)} Workdesk tries again every hour. <span class="small muted">({b.error})</span>
          </Banner>
        ) : b.state === 'expiring' ? (
          <Banner key={b.id} tone="info" action={relink(b)}><strong>{b.name} access ends {longDate(b.expires.slice(0, 10))}.</strong> Sign in again to keep it.</Banner>
        ) : b.state === 'other' ? (
          <Banner key={b.id} tone="bad"><strong>{b.name} is from another Plaid environment</strong> and no longer syncs. Unlink it in Settings.</Banner>
        ) : null
      )}
    </>
  );
}

function Banners({ s, onReview, onMove }) {
  const paid = s.debts.filter((d) => d.paid_off_on && d.paid_off_on >= s.period.start.date);
  const late = s.settle.filter((r) => r.date <= s.today);
  return (
    <>
      {!s.balances_as_of && (
        <Banner tone="info" action={<button type="button" class="btn" onClick={onReview}>Enter balances</button>}>
          <strong>Enter your balances first.</strong> The amounts below are wrong until you do.
        </Banner>
      )}
      {s.balances_as_of && late.length > 0 && (
        <Banner tone="warnb" action={<button type="button" class="btn" onClick={onReview}>Review</button>}>
          <strong>{late.length === 1 ? '1 item needs' : `${late.length} items need`} confirming:</strong>{' '}
          {late.slice(0, 3).map((r) => r.name).join(', ')}
          {late.length > 3 ? ` and ${late.length - 3} more` : ''}. Until then, {late.length === 1 ? 'it counts' : 'they count'} as not done.
        </Banner>
      )}
      {paid.map((d) => (
        <Banner tone="good" key={d.id}>
          <strong>{d.name} is paid off!</strong> Its {fmt(d.payment_cents)} a month now goes to the next debt and to giving.
        </Banner>
      ))}
      {s.suggest && (
        <Banner tone="info" action={<button type="button" class="btn" onClick={onMove}>I moved it</button>}>
          <strong>Your Irregular fund reached its trigger.</strong> Consider moving {fmt(s.suggest.cents)} to {s.suggest.name}.
        </Banner>
      )}
    </>
  );
}

function PaydayTile({ s, onSent }) {
  const send = s.ready || s.next;
  const wait = daysBetween(s.today, send.payday.date);
  const chip = s.ready ? 'send now' : wait > 1 ? `in ${wait} days` : wait === 1 ? 'tomorrow' : wait === 0 ? 'today' : 'waiting for paychecks';
  const old = s.balances_as_of && daysBetween(s.balances_as_of, s.today) > 7;
  return (
    <section class="tile fin-next span-8" aria-labelledby="next-h">
      <header class="tile-head">
        <h2 id="next-h">{s.ready ? 'This payday' : 'Next payday'} · {day(send.payday.date)}</h2>
        <span class={'chip' + (s.ready ? ' ok-chip' : '')}>{chip}</span>
      </header>
      {send.shortfall_cents > 0 ? (
        <>
          <p class="muted flat">Short by</p>
          <p class="pay-amt num short">{fmt(send.shortfall_cents)}</p>
          <p>Nothing extra to send. Bills would fall this far below your floor before {short(s.period.following.date)}.</p>
        </>
      ) : (
        <>
          <p class="muted flat">{s.ready ? 'Ready to send' : 'You can send'}</p>
          <p class="pay-amt num">{fmt(send.cents)}</p>
        </>
      )}
      {old && <p class="small warn-text">⚠ The Bills balance is from {short(s.balances_as_of)}. Update it before you send money.</p>}
      {send.alloc.length > 0 && (
        <ul class="alloc">
          {send.alloc.map((a) => {
            const pct = a.whole_cents ? Math.round((a.fund ? a.after_cents : a.whole_cents - a.after_cents) * 100 / a.whole_cents) : 0;
            return (
              <li key={a.ref}>
                <div class="alloc-top">
                  <span>
                    {a.fund ? a.name : `Extra to ${a.name}`}{' '}
                    <span class="muted small">({a.fund ? 'refill to target first' : `${rate(a.rate_bp)} interest`})</span>
                  </span>
                  <Money cents={a.cents} />
                </div>
                <div class="meter" aria-hidden="true"><span style={{ width: `${Math.min(100, pct)}%` }} /></div>
                <div class="between small">
                  <span class="muted">Balance now <Money cents={a.before_cents} /></span>
                  <span>After <strong><Money cents={a.after_cents} /></strong>{!a.fund && a.after_cents === 0 ? ' · paid off' : ''}</span>
                </div>
                {s.ready && (
                  <button type="button" class="btn primary sent" onClick={() => onSent({ kind: 'extra', ref: a.ref, occ: send.payday.occ,
                    name: a.fund ? a.name : `Extra to ${a.name}`, plan_cents: a.cents })}>
                    Mark sent
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
      <p class="nextline">
        <span class="muted">{send.alloc.length ? 'Next debt in line:' : 'First in line when there’s extra:'}</span>{' '}
        <strong>{send.next_debt ? send.next_debt.name : 'none'}</strong>
        {send.next_debt && <> · <Money cents={send.next_debt.cents} /> at {rate(send.next_debt.rate_bp)}</>}
      </p>
      {s.ready && (
        <p class="small muted">
          Next payday, {day(s.next.payday.date)}: {s.next.shortfall_cents > 0 ? `short by ${fmt(s.next.shortfall_cents)}` : `about ${fmt(s.next.cents)}`}
        </p>
      )}
      <details class="math">
        <summary>How this is worked out</summary>
        <ul class="mathlist">
          {send.lines.map((l) => <li><span>{l.label}</span><Money cents={l.cents} /></li>)}
          <li class="total">
            <span>{send.shortfall_cents > 0 ? 'Shortfall' : 'Amount to send'}</span>
            <Money cents={send.shortfall_cents || send.cents} />
          </li>
        </ul>
        {s.period.held_rent_cents > 0 && (
          <p class="small muted">
            {fmt(s.period.held_rent_cents)} of rent has arrived and is kept for the bill it’s held for, so it isn’t treated as extra.
          </p>
        )}
      </details>
    </section>
  );
}

function PeriodTile({ s }) {
  const p = s.period;
  return (
    <section class="tile fin-period span-4" aria-labelledby="period-h">
      <header class="tile-head">
        <h2 id="period-h">This pay period</h2>
        <span class="chip">{short(p.start.date)} to {short(p.next.date)}</span>
      </header>
      <dl class="facts">
        <div><dt>Extra debt sent so far</dt><dd class="num">{fmt(p.extra_sent_cents)}</dd></div>
        <div>
          <dt>Bills balance</dt>
          <dd class="num">{fmt(p.bills_cents)}{p.bank && <small>{p.available ? 'available at' : 'from'} {p.bank}</small>}
            {p.awaiting_cents !== 0 && <small>includes {fmt(p.awaiting_cents)} you marked done that the bank doesn’t show yet</small>}
            {p.held_rent_cents > 0 && <small>{fmt(p.held_rent_cents)} is held rent</small>}</dd>
        </div>
        <div>
          <dt>Lowest projected balance</dt>
          <dd class="num">
            {fmt(p.low_cents)}
            <small>
              {day(p.low_on)}, if you send the amount shown
              {p.low_below_floor && <span class="warn-text"> · below your floor</span>}
            </small>
          </dd>
        </div>
      </dl>
    </section>
  );
}

const STATUS = { ok: 'on plan', over: 'over plan', under: 'under plan', missing: 'missing', due: 'due', upcoming: 'upcoming', unplanned: 'unplanned' };
const ACTION = { paycheck: 'Mark received', rent: 'Mark received', bill: 'Mark paid', transfer: 'Mark done', extra: 'Mark sent' };

function GoalTile({ s, onMark, onUndo, onCharge, onMatch }) {
  const rows = s.groups.flatMap((g) => g.rows);
  const count = (k) => rows.filter((r) => r.status === k).length;
  return (
    <section class="tile fin-goal span-8" aria-labelledby="goal-h">
      <header class="tile-head">
        <h2 id="goal-h">Goal vs actual</h2>
        <span class="chip">{short(s.period.start.date)} to {short(s.period.next.date)}</span>
      </header>
      <div class="gva-sum">
        {['over', 'under', 'missing', 'unplanned', 'due', 'upcoming'].filter(count).map((k) => (
          <span class={`chip st-${k}`}>{count(k)} {STATUS[k]}</span>
        ))}
      </div>
      {rows.length === 0 && <p class="muted">Nothing planned for this period yet.</p>}
      <div role="table" aria-labelledby="goal-h">
        {rows.length > 0 && (
          <div class="gva-row head" role="row">
            <span role="columnheader">Item</span><span role="columnheader">Plan</span>
            <span role="columnheader">Actual</span><span role="columnheader">Difference</span>
          </div>
        )}
        {s.groups.map((g) => (
          <div role="rowgroup" aria-label={g.title} key={g.title}>
            <div role="row" class="section"><span role="cell">{g.title}</span></div>
            {g.rows.map((r) => (
              <div role="row" key={`${r.kind}|${r.ref}|${r.occ}|${r.entry_id}`}
                class={'gva-row' + (['over', 'missing', 'unplanned'].includes(r.status) ? ` flag ${r.status}` : '')}>
                <span role="cell" class="gva-name">
                  <span>{r.name}</span>
                  <span class="small muted">{short(r.date)}{r.note ? ` · ${r.note}` : ''}</span>
                  {r.status !== 'ok' && <span class={`chip st-${r.status}`}>{STATUS[r.status]}</span>}
                  {r.tx_id ? (
                    <button type="button" class={'btn' + (r.status === 'unplanned' ? '' : ' ghost')} onClick={() => onMatch(r)}
                      aria-label={`${r.status === 'unplanned' ? 'Match' : 'Change match'}: ${r.name}`}>{r.status === 'unplanned' ? 'Match' : 'Change'}</button>
                  ) : r.entry_id ? (
                    <button type="button" class="btn ghost" onClick={() => onUndo(r)} aria-label={`Undo ${r.name}`}>Undo</button>
                  ) : (
                    <button type="button" class="btn" onClick={() => onMark(r)} aria-label={`${ACTION[r.kind]}: ${r.name}`}>{ACTION[r.kind]}</button>
                  )}
                </span>
                <span role="cell"><span class="lab">Plan</span>{r.plan_cents === null ? '—' : <Money cents={r.plan_cents} />}</span>
                <span role="cell"><span class="lab">Actual</span>{r.actual_cents === null ? '—' : <Money cents={r.actual_cents} />}</span>
                <span role="cell" class={r.status === 'over' || r.status === 'unplanned' ? 'st-over' : ''}>
                  <span class="lab">Difference</span>
                  {r.diff_cents === null ? '—' : <>{r.diff_cents > 0 ? '+' : ''}<Money cents={r.diff_cents} /></>}
                </span>
              </div>
            ))}
          </div>
        ))}
      </div>
      <button type="button" class="btn" style={{ marginTop: '12px' }} onClick={onCharge}>+ Add an unplanned charge</button>
    </section>
  );
}

function AsOf({ v, onUpdate }) {
  if (v.bank) return <p class={'small note ' + (v.stale ? 'warn-text' : 'muted')}>{v.stale ? '⚠ ' : ''}{v.available ? 'Available at' : 'From'} {v.bank}, {short(v.as_of)}</p>;
  return (
    <div class="between note as-of">
      <span class={'small ' + (v.stale ? 'warn-text' : 'muted')}>
        {v.as_of ? `${v.stale ? '⚠ Over 30 days old: ' : ''}Updated ${short(v.as_of)}` : '⚠ No balance entered'}
      </span>
      <button type="button" class="btn" onClick={() => onUpdate(v)} aria-label={`Update ${v.name}`}>Update</button>
    </div>
  );
}

function FundsTile({ s, onUpdate, onPlan }) {
  const main = s.funds.filter((f) => !f.tracked);
  const other = s.funds.filter((f) => f.tracked);
  const card = (f) => {
    const pct = f.target_cents ? Math.min(100, Math.floor((f.cents * 100) / f.target_cents)) : 0;
    const under = f.id === 'emergency' && f.cents < f.target_cents;
    return (
      <div class="fund" key={f.id}>
        <h3>{f.name}</h3>
        <p>
          <strong class="num fund-amt">{fmt(f.cents)}</strong>{' '}
          {f.target_cents > 0 && <span class="muted">of <Money cents={f.target_cents} /></span>}
          {f.kind && <span class="muted small"> {f.kind}</span>}
        </p>
        {f.target_cents > 0 && (
          <div class={'meter' + (under ? ' warnm' : '')} role="img" aria-label={`${pct}% of target`}><span style={{ width: `${pct}%` }} /></div>
        )}
        {f.id === 'emergency' && f.target_cents > 0 && (
          <p class="small muted">{under ? <span class="warn-text">{fmt(f.target_cents - f.cents)} below target.</span> : 'At target.'}</p>
        )}
        {f.trigger_cents > 0 && (
          <p class="small muted">
            {f.cents >= f.trigger_cents ? `At the ${fmt(f.trigger_cents)} trigger.` : `${fmt(f.trigger_cents - f.cents)} until the ${fmt(f.trigger_cents)} trigger.`}
          </p>
        )}
        <AsOf v={f} onUpdate={onUpdate} />
      </div>
    );
  };
  return (
    <section class="tile fin-funds span-4" aria-labelledby="funds-h">
      <header class="tile-head"><h2 id="funds-h">Funds</h2></header>
      {main.map(card)}
      {other.length > 0 && (
        <>
          <p class="section sub">Tracked only · {fmt(other.reduce((t, f) => t + f.cents, 0))}</p>
          {other.map(card)}
        </>
      )}
      <button type="button" class="btn" style={{ marginTop: '14px' }} onClick={onPlan}>+ Add a fund</button>
    </section>
  );
}

// Calendar: each type has its own shape, symbol and label, not just a color.
const TYPES = {
  in: { one: 'money in', many: 'deposits', mark: '+' },
  move: { one: 'transfer to make', many: 'transfers', mark: '→' },
  bill: { one: 'bill', many: 'bills', mark: '−' },
};

const Mark = ({ type }) => <span class={`mk ${type}`} aria-hidden="true"><span>{TYPES[type].mark}</span></span>;

function CalendarTile({ board, s }) {
  const [ym, setYm] = useState(s.today.slice(0, 7));
  const [sel, setSel] = useState(s.today);
  const [days, setDays] = useState(null);
  const [err, setErr] = useState('');

  useEffect(() => {
    let live = true;
    api.financeCalendar(board.id, ym).then(
      (d) => live && (setDays(d), setErr('')),
      (e) => live && setErr(e.message)
    );
    return () => (live = false);
  }, [board.id, ym, s]);

  const [y, m] = ym.split('-').map(Number);
  const move = (by) => {
    const d = new Date(y, m - 1 + by, 1);
    const next = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`;
    setDays(null);
    setYm(next);
    setSel(next === s.today.slice(0, 7) ? s.today : `${next}-01`);
  };
  const byDay = {};
  for (const it of days || []) (byDay[it.date] ||= []).push(it);
  const items = byDay[sel] || [];
  const pad = new Date(y, m - 1, 1).getDay();
  const count = new Date(y, m, 0).getDate();

  return (
    <section class="tile cal-tile span-12" aria-labelledby="mcal-h">
      <header class="tile-head">
        <h2 id="mcal-h">Money calendar</h2>
        <div class="cal-nav">
          <button type="button" class="btn ghost" onClick={() => move(-1)} aria-label="Previous month">‹</button>
          <strong aria-live="polite">{day(`${ym}-01`, { month: 'long', year: 'numeric' })}</strong>
          <button type="button" class="btn ghost" onClick={() => move(1)} aria-label="Next month">›</button>
        </div>
      </header>
      {err && <p class="error small" role="alert">{err}</p>}
      <div class="cal-wrap">
        <div>
          <div class="cal-grid" aria-hidden="true">
            {['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].map((d) => <span class="cal-dow">{d}</span>)}
          </div>
          <div class="cal-grid">
            {Array.from({ length: pad }, () => <span class="cal-pad" />)}
            {Array.from({ length: count }, (_, i) => {
              const date = `${ym}-${String(i + 1).padStart(2, '0')}`;
              const its = byDay[date] || [];
              const types = Object.keys(TYPES).map((t) => [t, its.filter((x) => x.type === t)]).filter(([, xs]) => xs.length);
              const label = types.map(([t, xs]) => `${xs.length} ${xs.length > 1 ? TYPES[t].many : TYPES[t].one}`).join(', ');
              return (
                <button type="button" key={date} class={'cal-day' + (date === s.today ? ' is-today' : '')} aria-pressed={date === sel}
                  aria-label={`${day(date)}${date === s.today ? ', today' : ''}: ${label || 'nothing'}`} onClick={() => setSel(date)}>
                  <span class="d">{i + 1}</span>
                  {types.map(([t, xs]) => (
                    <span class="ev">
                      <Mark type={t} />
                      {xs.length > 1 && <span class="c">{xs.length}</span>}
                      <span class="t">{xs.length > 1 ? `${xs.length} ${TYPES[t].many}` : xs[0].name}</span>
                    </span>
                  ))}
                </button>
              );
            })}
          </div>
          <p class="legend">
            <span><Mark type="in" /> Money in</span>
            <span><Mark type="move" /> Transfer I make</span>
            <span><Mark type="bill" /> Bill</span>
          </p>
        </div>
        <div class="cal-side" aria-live="polite">
          <h3>{day(sel, { weekday: 'long', month: 'long', day: 'numeric' })}</h3>
          {days === null && !err ? (
            <p class="muted">Loading…</p>
          ) : items.length === 0 ? (
            <p class="muted">Nothing on this day.</p>
          ) : (
            <ul class="daylist">
              {items.map((x) => (
                <li>
                  <Mark type={x.type} />
                  <span>{x.name}<br /><span class="small muted">{TYPES[x.type].one} · {x.note}</span></span>
                  <span class="num">{x.cents === null ? '—' : `${{ in: '+', bill: '−', move: '' }[x.type]}${fmt(x.cents)}`}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </section>
  );
}

const DEBT_KIND = { card: 'Card', promo: 'Card, 0% promo', loan: 'Loan', mortgage: 'Mortgage' };

function DebtsTile({ s, onUpdate, onPlan }) {
  const inPlan = s.debts.filter((d) => d.extra || d.kind === 'promo');
  const other = s.debts.filter((d) => !inPlan.includes(d));
  const card = (d) => {
    const pct = Math.max(0, Math.min(100, d.pct));
    const paid = d.as_of && d.cents <= 0;
    return (
      <li class="debt" key={d.id}>
        <h3>
          {d.name}
          {paid ? <span class="chip ok-chip">✓ paid off</span> : d.target ? <span class="chip ok-chip">target now</span> : null}
        </h3>
        <p class="small muted flat">{DEBT_KIND[d.kind]}</p>
        <div class="meter" role="img" aria-label={`${pct}% paid`}><span style={{ width: `${pct}%` }} /></div>
        <span class="small muted">{pct}% paid of <Money cents={d.original_cents} /></span>
        <dl>
          <div><dt>Balance</dt><dd class="num">{fmt(d.cents)}</dd></div>
          <div><dt>Rate</dt><dd>{rate(d.rate_bp)}</dd></div>
          <div><dt>{d.kind === 'mortgage' ? 'Principal + interest' : 'Monthly payment'}</dt><dd class="num">{fmt(d.payment_cents)}</dd></div>
          <div>
            <dt>{paid ? 'Paid off' : 'Projected payoff'}</dt>
            <dd>{paid ? longDate(d.paid_off_on) : d.payoff ? day(d.payoff, { month: 'short', year: 'numeric' }) : d.as_of ? 'Payment too low' : '—'}</dd>
          </div>
        </dl>
        {d.promo && d.promo.left_cents > 0 && (
          <p class="small note warn-text">
            <strong>⚠ Promo ends {longDate(d.promo.ends)}.</strong> At {fmt(d.payment_cents)} a month, {fmt(d.promo.left_cents)} is still owed then.
            {d.promo.payments > 0 && ` ${fmt(d.promo.needed_cents)} a month clears it in time.`}
          </p>
        )}
        {!paid && d.bill && (
          <p class="small muted note">
            Paid by <strong>{d.bill.name}</strong>{d.bill.due ? ` · next ${short(d.bill.due)}` : ''}.{' '}
            {d.bank
              ? ''
              : !d.bill.auto
              ? 'The balance changes only when you update it.'
              : d.bill.principal_cents >= 0
                ? `Marking it paid lowers the balance by about ${fmt(d.bill.principal_cents)}.`
                : 'The payment is less than the interest, so the balance grows.'}
          </p>
        )}
        {!d.bill && !paid && <p class="small note warn-text">Not linked to a calendar bill. Link one in the plan.</p>}
        <AsOf v={d} onUpdate={onUpdate} />
      </li>
    );
  };
  return (
    <section class="tile span-12" aria-labelledby="debts-h">
      <header class="tile-head">
        <h2 id="debts-h">Debts</h2>
        <span class="chip"><Money cents={inPlan.reduce((t, d) => t + d.cents, 0)} /> in payoff plan</span>
      </header>
      {s.debts.length === 0 && <p class="muted">No debts in the plan.</p>}
      <ul class="debts">{inPlan.map(card)}</ul>
      {other.length > 0 && (
        <>
          <p class="section sub">Tracked only · no extra payments sent here</p>
          <ul class="debts">{other.map(card)}</ul>
        </>
      )}
      <div class="between as-of" style={{ marginTop: '12px' }}>
        <p class="small muted flat">Payoff dates are estimates. They assume your plan stays the same and no new charges.</p>
        <button type="button" class="btn" onClick={onPlan}>+ Add a debt</button>
      </div>
    </section>
  );
}

// Dialogs

function Dialog({ title, submit, onSubmit, onClose, children }) {
  const ref = useRef(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  useEffect(() => {
    ref.current.showModal();
  }, []);
  const go = async (e) => {
    e.preventDefault();
    setBusy(true);
    setErr('');
    try {
      await onSubmit();
    } catch (e) {
      setErr(e.message);
      setBusy(false);
    }
  };
  return (
    <dialog ref={ref} class="tile feedback-dialog fin-dialog" aria-labelledby="fin-dlg-h" onClose={onClose}>
      <form onSubmit={go}>
        <h2 id="fin-dlg-h">{title}</h2>
        {children}
        {err && <p class="error small" role="alert">{err}</p>}
        <div class="feedback-actions">
          <button type="button" class="btn ghost" onClick={() => ref.current.close()}>Cancel</button>
          <button type="submit" class="btn primary" disabled={busy}>{busy ? 'Saving…' : submit}</button>
        </div>
      </form>
    </dialog>
  );
}

function MarkDialog({ board, row, today, onSave, onClose }) {
  const [cents, setCents] = useState(row.plan_cents);
  const [date, setDate] = useState(row.date && row.date < today ? row.date : today);
  const [adjust, setAdjust] = useState(true);
  const submit = () =>
    onSave(api.financeEntries(board.id, [{ kind: row.kind, ref: row.ref, occ: row.occ, date, cents, planned_cents: row.plan_cents || 0 }], adjust));
  return (
    <Dialog title={row.name} submit="Save" onSubmit={submit} onClose={onClose}>
      <div class="form-grid">
        <Field label="Amount"><MoneyInput value={cents} onChange={setCents} /></Field>
        <Field label="Date"><input class="inp" type="date" required value={date} onInput={(e) => setDate(e.currentTarget.value)} /></Field>
      </div>
      <label class="check">
        <input type="checkbox" checked={adjust} onChange={(e) => setAdjust(e.currentTarget.checked)} />
        <span>Change my balances to match<br /><span class="small muted">Untick if the balances you entered already include this.</span></span>
      </label>
    </Dialog>
  );
}

const MONEY_IN = ['paycheck', 'rent', 'deposit'];

// Says what a bank transaction was. The server finds the right month or payday.
function MatchDialog({ board, row, onSave, onClose }) {
  const [plan, setPlan] = useState(null);
  const [bankName, setBankName] = useState('');
  const [pick, setPick] = useState(['charge', 'deposit'].includes(row.kind) ? '' : `${row.kind}|${row.ref}`);
  const [remember, setRemember] = useState(false);
  const [text, setText] = useState('');
  const [err, setErr] = useState('');
  useEffect(() => {
    Promise.all([api.financePlan(board.id), api.financeTxns(board.id)]).then(([p, ts]) => {
      const name = ts.find((t) => t.id === row.tx_id)?.name || row.name;
      setPlan(p.plan);
      setBankName(name);
      // Stop at the first number: banks often change those every time.
      const start = name.split(/\d/)[0].replace(/[\s#*:-]+$/, '').trim();
      setText((start.length >= 3 ? start : name).slice(0, 80));
    }, (e) => setErr(e.message));
  }, []);
  const income = MONEY_IN.includes(row.kind);
  const oneOff = income ? 'deposit|' : 'charge|';
  const groups = !plan ? [] : income
    ? [['Money in', [...plan.paychecks.map((x) => [`paycheck|${x.id}`, x.name]), ...(plan.rent.cents ? [['rent|', 'Rental income']] : [])]]]
    : [
        ['Bills', plan.bills.map((x) => [`bill|${x.id}`, x.name])],
        ['Transfers', plan.transfers.map((x) => [`transfer|${x.id}`, x.name])],
        ['Extra payments', [...plan.debts.map((x) => [`extra|${x.id}`, `Extra to ${x.name}`]), ['extra|emergency', 'Extra to Emergency fund']]],
      ];
  const [kind, ref] = pick.split('|');
  const canRemember = ['paycheck', 'rent', 'bill', 'transfer'].includes(kind) || (kind === 'extra' && !!plan?.debts.find((d) => d.id === ref)?.bill_id);
  const submit = () => onSave(api.matchFinanceTxn(board.id, row.tx_id, { kind, ref, remember: canRemember && remember ? text.trim() : '' }));
  return (
    <Dialog title={`Match “${row.name}”`} submit="Save" onSubmit={submit} onClose={onClose}>
      <p class="muted flat">{fmt(row.actual_cents)} {income ? 'in' : 'out'} on {short(row.date)}{bankName && bankName !== row.name ? ` · ${bankName}` : ''}</p>
      {err && <p class="error small" role="alert">{err}</p>}
      <Field label="What was it?">
        <select class="inp" required value={pick} onChange={(e) => setPick(e.currentTarget.value)}>
          <option value="">{plan ? 'Choose' : 'Loading…'}</option>
          {groups.map(([label, opts]) => opts.length > 0 && (
            <optgroup label={label}>{opts.map(([v, l]) => <option value={v} selected={v === pick}>{l}</option>)}</optgroup>
          ))}
          <optgroup label="Not in the plan">
            <option value={oneOff}>A one-off</option>
            <option value="ignore|">Don’t show it</option>
          </optgroup>
        </select>
      </Field>
      {canRemember && (
        <label class="check">
          <input type="checkbox" checked={remember} onChange={(e) => setRemember(e.currentTarget.checked)} />
          <span>Always match transactions like this</span>
        </label>
      )}
      {canRemember && remember && (
        <Field label="Bank name contains">
          <input class="inp" type="text" required minLength={3} maxLength={80} value={text} onInput={(e) => setText(e.currentTarget.value)} />
        </Field>
      )}
    </Dialog>
  );
}

function ChargeDialog({ board, today, onSave, onClose }) {
  const [name, setName] = useState('');
  const [cents, setCents] = useState(null);
  const [date, setDate] = useState(today);
  const [adjust, setAdjust] = useState(true);
  const submit = () => onSave(api.financeEntries(board.id, [{ kind: 'charge', name: name.trim(), date, cents }], adjust));
  return (
    <Dialog title="Unplanned charge" submit="Add" onSubmit={submit} onClose={onClose}>
      <Field label="What was it?"><input class="inp" type="text" required maxLength={80} value={name} onInput={(e) => setName(e.currentTarget.value)} /></Field>
      <div class="form-grid">
        <Field label="Amount"><MoneyInput onChange={setCents} /></Field>
        <Field label="Date"><input class="inp" type="date" required value={date} onInput={(e) => setDate(e.currentTarget.value)} /></Field>
      </div>
      <label class="check">
        <input type="checkbox" checked={adjust} onChange={(e) => setAdjust(e.currentTarget.checked)} />
        <span>Take it out of the Bills balance</span>
      </label>
    </Dialog>
  );
}

function UpdateDialog({ board, acct, onSave, onClose }) {
  const [cents, setCents] = useState(acct.cents);
  return (
    <Dialog title={`Update ${acct.name}`} submit="Save" onSubmit={() => onSave(api.financeBalances(board.id, { [acct.id]: cents }))} onClose={onClose}>
      <Field label="Balance today"><MoneyInput value={cents} onChange={setCents} /></Field>
      {acct.as_of && <p class="muted small">Last entered {longDate(acct.as_of)}.</p>}
    </Dialog>
  );
}

// Entering balances also asks which bills and paychecks are already in them, so nothing
// is subtracted twice.
function BalancesDialog({ board, s, onSave, onClose }) {
  const [bills, setBills] = useState(s.period.bills_cents);
  const [changed, setChanged] = useState({});
  const [ticked, setTicked] = useState(() => s.settle.map((r) => r.date <= s.today && (r.kind === 'bill' || r.kind === 'transfer')));
  const accounts = [...s.funds, ...s.debts].filter((a) => !a.bank);
  const linked = s.period.bank;
  const submit = () =>
    onSave(
      api.financeBalances(
        board.id,
        linked ? changed : { ...changed, bills },
        s.settle.filter((_, i) => ticked[i]).map((r) => ({ kind: r.kind, ref: r.ref, occ: r.occ, date: r.date > s.today ? s.today : r.date, cents: r.plan_cents }))
      )
    );
  return (
    <Dialog title={linked ? 'Review' : 'Enter balances'} submit="Save" onSubmit={submit} onClose={onClose}>
      {linked
        ? <p class="muted flat">Your Bills balance, {fmt(bills)}, comes from {linked}.</p>
        : <Field label="Bills account today"><MoneyInput value={bills} allowNegative onChange={setBills} /></Field>}
      {s.settle.length > 0 && (
        <fieldset class="settle">
          <legend>Already in that Bills balance?</legend>
          {s.settle.map((r, i) => (
            <label class="check">
              <input type="checkbox" checked={ticked[i]} onChange={(e) => setTicked(ticked.map((v, j) => (j === i ? e.currentTarget.checked : v)))} />
              <span class="grow">{r.name} <span class="small muted">{{ bill: 'paid', transfer: 'done' }[r.kind] || 'received'}, {short(r.date)}</span></span>
              <Money cents={r.plan_cents} />
            </label>
          ))}
          <p class="small muted">For a different amount, leave it unticked and mark it in Goal vs actual.</p>
        </fieldset>
      )}
      {accounts.length > 0 && (
        <details class="math" open={!s.balances_as_of}>
          <summary>Funds and debts</summary>
          <div class="form-grid">
            {accounts.map((a) => (
              <Field label={a.name}><MoneyInput value={a.cents} onChange={(c) => setChanged((x) => ({ ...x, [a.id]: c }))} /></Field>
            ))}
          </div>
          <p class="small muted">Only the ones you change are updated.</p>
        </details>
      )}
    </Dialog>
  );
}
