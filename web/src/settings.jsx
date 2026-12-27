import { useEffect, useState } from 'preact/hooks';
import { api } from './api.js';

function CopyField({ label, value }) {
  const [copied, setCopied] = useState(false);
  const id = 'copy-' + label.replace(/\W+/g, '-').toLowerCase();
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      document.getElementById(id)?.select();
    }
  };
  return (
    <div class="copy-field">
      <label for={id} class="small muted">{label}</label>
      <div class="add">
        <input id={id} type="text" value={value} readOnly onFocus={(e) => e.currentTarget.select()} />
        <button type="button" class="btn" onClick={copy}>{copied ? 'Copied' : 'Copy'}</button>
      </div>
    </div>
  );
}

function when(ts) {
  if (!ts) return 'never';
  return new Date(ts).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

export function Settings({ boards, onBack, onPlan }) {
  const mcpURL = `${location.origin}/mcp`;
  return (
    <div class="desk">
      <section class="hello">
        <p class="eyebrow">Settings</p>
        <h1>Connect Claude</h1>
      </section>
      <div class="tiles settings">
        <section class="tile" aria-labelledby="connect-h">
          <header class="tile-head">
            <h2 id="connect-h">MCP server</h2>
          </header>
          <CopyField label="MCP server URL" value={mcpURL} />
          <p class="small">
            <strong>claude.ai or a cloud routine:</strong> Settings → Connectors → Add custom connector, paste the URL,
            then approve it here and pick its boards. No token needed.
          </p>
          <p class="small">
            <strong>Claude Code:</strong> create an API token below, then run
          </p>
          <pre class="cmd">claude mcp add --transport http workdesk {mcpURL} --header "Authorization: Bearer wdk_…"</pre>
        </section>
        <Connections boards={boards} />
        {boards.map((b) => (
          <Tokens key={b.id} board={b} />
        ))}
        {boards.some((b) => b.kind === 'finance') && (
          <section class="tile" aria-labelledby="fin-h">
            <header class="tile-head">
              <h2 id="fin-h">Finance plan</h2>
            </header>
            <p>Paychecks, bills, transfers, debts, funds and rules.</p>
            <div class="day-actions actions-start">
              <button type="button" class="btn primary" onClick={onPlan}>Edit plan</button>
            </div>
          </section>
        )}
        {boards.filter((b) => b.kind === 'finance').map((b) => <Banks key={b.id} board={b} onPlan={onPlan} />)}
      </div>
      <p>
        <button type="button" class="btn ghost" onClick={onBack}>← Back to board</button>
      </p>
    </div>
  );
}

const BANK_STATE = {
  ok: ['Working', 'ok-chip'],
  new: ['Getting your data…', ''],
  login: ['Sign in again', 'warn'],
  failed: ['Last sync failed', 'warn'],
  expiring: ['Access ends soon', 'warn'],
  other: ['Other environment', 'warn'],
};

function Banks({ board, onPlan }) {
  const [data, setData] = useState(null);
  const [plan, setPlan] = useState(null);
  const [err, setErr] = useState('');
  const load = () => api.banks(board.id).then(setData, (e) => setErr(e.message));
  useEffect(() => {
    load();
    api.financePlan(board.id).then(setPlan, (e) => setErr(e.message));
  }, [board.id]);
  const waiting = data && (data.sync.running || data.sync.banks.some((b) => b.state === 'new'));
  useEffect(() => {
    if (!waiting) return;
    const t = setInterval(load, 3000);
    return () => clearInterval(t);
  }, [waiting]);

  const act = async (promise) => {
    setErr('');
    try {
      setData(await promise);
    } catch (e) {
      setErr(e.message);
      load(); // puts a refused choice back
    }
  };
  const unlink = (i, name) => {
    const what = i.env === 'sandbox'
      ? 'Its test transactions are removed too.'
      : 'Its balances stop updating. What was already recorded stays. The trial connection it used is not given back.';
    if (confirm(`Unlink ${name}? ${what}`)) act(api.unlinkBank(board.id, i.id));
  };
  const p = plan?.plan;
  const roles = (type) =>
    !p ? [] : type === 'credit' || type === 'loan'
      ? p.debts.map((d) => [d.id, d.name])
      : [['bills', 'Bills account'], ['emergency', 'Emergency fund'], ['irregular', 'Irregular fund'], ...p.funds.map((f) => [f.id, f.name])];
  const noPlan = plan && plan.version === 0;
  const unused = data?.items.some((i) => i.accounts.length > 0 && i.accounts.every((a) => !a.role));

  return (
    <section class="tile" aria-labelledby="banks-h">
      <header class="tile-head">
        <h2 id="banks-h">Bank connections</h2>
        {data?.sync.enabled && data.sync.sandbox && <span class="chip warn">test mode</span>}
      </header>
      {err && <p class="error small" role="alert">{err}</p>}
      {!data ? !err && <p class="muted">Loading…</p> : (
        <>
          {!data.sync.enabled && (
            <p class={data.sync.problem ? 'warn-text' : 'muted'}>
              {data.sync.problem ? `${data.sync.problem}.` : 'Bank linking isn’t set up. Add the Plaid settings to .env, then restart Workdesk. Until then, enter balances by hand.'}
            </p>
          )}
          {data.sync.enabled && data.items.length === 0 && <p class="muted">No bank linked. Finance uses the balances you enter by hand.</p>}
          {unused && <p class="warn-text">Choose what each account is for, so Finance can use it.</p>}
          <ul class="items">
            {data.items.map((i) => {
              const b = data.sync.banks.find((x) => x.id === i.id);
              const [label, cls] = BANK_STATE[b.state];
              return (
                <li class="bank" key={i.id}>
                  <div class="between">
                    <strong class="item-title">{b.name}</strong>
                    <span class={`chip ${cls}`}>{label}</span>
                  </div>
                  <p class="small muted flat">
                    Last sync {when(i.synced_at)}{b.expires ? ` · access until ${new Date(b.expires).toLocaleDateString()}` : ''}{b.error ? ` · ${b.error}` : ''}
                  </p>
                  {i.accounts.map((a) => (
                    <label class="field" key={a.id}>
                      <span>{a.name}{a.mask ? ` ··${a.mask}` : ''}</span>
                      <select class="inp" value={a.role} onChange={(e) => act(api.setBankAccount(board.id, a.id, e.currentTarget.value))}>
                        <option value="" selected={!a.role}>Not used</option>
                        {roles(a.type).map(([v, l]) => <option value={v} selected={v === a.role}>{l}</option>)}
                      </select>
                    </label>
                  ))}
                  <div class="day-actions actions-start">
                    {b.state !== 'other' && data.sync.enabled && (
                      <>
                        <a class={'btn' + (b.state === 'login' || b.state === 'expiring' ? ' primary' : '')} href={`/finance/link?item=${i.id}`}>Sign in again</a>
                        <a class="btn" href={`/finance/link?item=${i.id}&accounts=1`}>Change accounts</a>
                      </>
                    )}
                    <button type="button" class="btn ghost danger" onClick={() => unlink(i, b.name)}>Unlink</button>
                  </div>
                </li>
              );
            })}
          </ul>
          {data.sync.enabled && (
            <div class="day-actions actions-start">
              {noPlan
                ? <button type="button" class="btn primary" onClick={onPlan}>Set up the plan first</button>
                : <a class="btn primary" href="/finance/link">Link a bank</a>}
            </div>
          )}
          {data.sync.enabled && !data.sync.sandbox && (
            <p class="small muted">{data.trial_used} of {data.trial_max} trial connections used. Unlinking doesn’t give one back; signing in again doesn’t use one.</p>
          )}
          <p class="small muted">
            Workdesk can read balances and transactions, never move money. For a bank that can’t be linked,{' '}
            <button type="button" class="linkish" onClick={onPlan}>add the debt or fund by hand</button>.
          </p>
        </>
      )}
    </section>
  );
}

function Connections({ boards }) {
  const [grants, setGrants] = useState(null);
  const [err, setErr] = useState('');
  const load = () => api.connections().then(setGrants, (e) => setErr(e.message));
  useEffect(() => {
    load();
  }, []);
  const names = (ids) => ids.map((id) => boards.find((b) => b.id === id)?.name || `#${id}`).join(', ');
  const disconnect = async (g) => {
    if (!confirm(`Disconnect ${g.client_name}? It will lose access right away.`)) return;
    try {
      await api.disconnect(g.id);
      load();
    } catch (e) {
      setErr(e.message);
    }
  };
  return (
    <section class="tile" aria-labelledby="apps-h">
      <header class="tile-head">
        <h2 id="apps-h">Connected apps</h2>
      </header>
      {err && <p class="error small" role="alert">{err}</p>}
      {grants === null ? (
        <p class="muted">Loading…</p>
      ) : grants.length === 0 ? (
        <p class="muted">No connectors yet. Add the MCP URL as a connector in Claude to see it here.</p>
      ) : (
        <ul class="items">
          {grants.map((g) => (
            <li class="item row-item">
              <div class="row-main">
                <span class="item-title">{g.client_name}</span>
                <span class="small muted">{names(g.board_ids)} · last used {when(g.last_used_at)}</span>
              </div>
              <button type="button" class="btn ghost danger" onClick={() => disconnect(g)}>Disconnect</button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function Tokens({ board }) {
  const [tokens, setTokens] = useState(null);
  const [name, setName] = useState('');
  const [fresh, setFresh] = useState(null);
  const [err, setErr] = useState('');
  const load = () => api.tokens(board.id).then(setTokens, (e) => setErr(e.message));
  useEffect(() => {
    load();
  }, [board.id]);

  const create = async (e) => {
    e.preventDefault();
    setErr('');
    try {
      const res = await api.createToken(board.id, name.trim());
      setFresh(res.secret);
      setName('');
      load();
    } catch (e) {
      setErr(e.message);
    }
  };
  const revoke = async (t) => {
    if (!confirm(`Revoke "${t.name}"? Anything using it stops working.`)) return;
    try {
      await api.deleteToken(t.id);
      load();
    } catch (e) {
      setErr(e.message);
    }
  };

  const inputId = `token-name-${board.id}`;
  return (
    <section class="tile" aria-labelledby={`tokens-h-${board.id}`}>
      <header class="tile-head">
        <h2 id={`tokens-h-${board.id}`}>API tokens · {board.name}</h2>
      </header>
      <form class="add" onSubmit={create}>
        <label for={inputId} class="visually-hidden">Token name</label>
        <input id={inputId} type="text" placeholder="Name, e.g. Morning brief" value={name} maxLength={100}
          onInput={(e) => setName(e.currentTarget.value)} />
        <button type="submit" class="btn primary" disabled={!name.trim()}>Create</button>
      </form>
      {err && <p class="error small" role="alert">{err}</p>}
      {fresh && (
        <div class="fresh" role="status">
          <CopyField label="New token (shown once; copy it now)" value={fresh} />
          <button type="button" class="btn ghost" onClick={() => setFresh(null)}>Done</button>
        </div>
      )}
      {tokens && tokens.length > 0 && (
        <ul class="items">
          {tokens.map((t) => (
            <li class="item row-item">
              <div class="row-main">
                <span class="item-title">{t.name}</span>
                <span class="small muted"><code>{t.prefix}…</code> · last used {when(t.last_used_at)}</span>
              </div>
              <button type="button" class="btn ghost danger" onClick={() => revoke(t)}>Revoke</button>
            </li>
          ))}
        </ul>
      )}
      {tokens && tokens.length === 0 && <p class="muted small">No tokens for this board.</p>}
    </section>
  );
}
