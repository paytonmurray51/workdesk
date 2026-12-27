import { useEffect, useRef, useState } from 'preact/hooks';
import { api } from './api.js';
import { Field, fmt, MoneyInput } from './money.jsx';

// Unsaved edits live only in the editor, so leaving it asks first.
let dirty = false;
export function okToLeave() {
  if (dirty && !confirm('Leave without saving your plan changes?')) return false;
  dirty = false;
  return true;
}

const newID = () => 'x' + crypto.getRandomValues(new Uint32Array(2)).reduce((s, n) => s + n.toString(36), '');

const DEBT_KINDS = [['card', 'Credit card'], ['promo', '0% promo card'], ['loan', 'Loan'], ['mortgage', 'Mortgage']];

function TextInput({ value, onChange, ...rest }) {
  return <input class="inp" type="text" required maxLength={80} value={value} onInput={(e) => onChange(e.currentTarget.value)} {...rest} />;
}

function DayInput({ value, onChange, min = 1, max = 31 }) {
  const input = (e) => {
    const n = e.currentTarget.valueAsNumber;
    if (Number.isInteger(n)) onChange(n);
  };
  return <input class="inp" type="number" inputMode="numeric" required min={min} max={max} step="1" value={value} onInput={input} />;
}

function Select({ value, onChange, options }) {
  return (
    <select class="inp" value={value} onChange={(e) => onChange(e.currentTarget.value)}>
      {options.map(([v, l]) => <option value={v} selected={v === value}>{l}</option>)}
    </select>
  );
}

function Check({ checked, onChange, children }) {
  return (
    <label class="check">
      <input type="checkbox" checked={checked} onChange={(e) => onChange(e.currentTarget.checked)} />
      <span>{children}</span>
    </label>
  );
}

function Tile({ id, title, chip, children }) {
  return (
    <section class="tile" aria-labelledby={id}>
      <header class="tile-head"><h2 id={id}>{title}</h2>{chip && <span class="chip">{chip}</span>}</header>
      {children}
    </section>
  );
}

export function PlanEditor({ board, onDone, onCancel }) {
  const [plan, setPlan] = useState(null);
  const [version, setVersion] = useState(0);
  const [preview, setPreview] = useState(null);
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const seq = useRef(0);

  useEffect(() => {
    api.financePlan(board.id).then((r) => {
      setPlan(r.plan);
      setVersion(r.version);
    }, (e) => setErr(e.message));
    const warn = (e) => dirty && e.preventDefault();
    addEventListener('beforeunload', warn);
    return () => {
      dirty = false;
      removeEventListener('beforeunload', warn);
    };
  }, [board.id]);

  // The server works out the preview, with the same code as the board.
  useEffect(() => {
    if (!plan || !dirty) return;
    const n = ++seq.current;
    const t = setTimeout(() => {
      api.previewFinancePlan(board.id, plan, version).then(
        (r) => n === seq.current && setPreview(r),
        (e) => n === seq.current && setPreview({ error: e.message })
      );
    }, 400);
    return () => clearTimeout(t);
  }, [plan]);

  if (!plan) return <p class={err ? 'error' : 'muted'}>{err || 'Loading…'}</p>;

  const change = (patch) => {
    dirty = true;
    setPlan((p) => ({ ...p, ...patch }));
  };
  const edit = (list, id, patch) => change({ [list]: plan[list].map((x) => (x.id === id ? { ...x, ...patch } : x)) });
  const add = (list, item) => change({ [list]: [...plan[list], { id: newID(), name: '', ...item }] });
  const remove = (list, x) => {
    if (x.name && !confirm(`Remove "${x.name}" from the plan?`)) return;
    const patch = { [list]: plan[list].filter((y) => y.id !== x.id) };
    if (list === 'bills') {
      patch.debts = plan.debts.map((d) => (d.bill_id === x.id ? { ...d, bill_id: '' } : d));
      if (plan.rent.bill_id === x.id) patch.rent = { ...plan.rent, bill_id: '' };
    }
    change(patch);
  };
  const sub = (key, patch) => change({ [key]: { ...plan[key], ...patch } });

  const isLoan = (d) => d.extra && (d.kind === 'loan' || d.kind === 'mortgage');
  const loans = plan.debts.filter(isLoan);
  const moveLoan = (i, by) => {
    const a = plan.debts.indexOf(loans[i]);
    const b = plan.debts.indexOf(loans[i + by]);
    const debts = [...plan.debts];
    [debts[a], debts[b]] = [debts[b], debts[a]];
    change({ debts });
  };

  const submit = async (e) => {
    e.preventDefault();
    setBusy(true);
    setErr('');
    try {
      await api.saveFinancePlan(board.id, plan, version);
      dirty = false;
      onDone();
    } catch (e) {
      setErr(e.message);
      setBusy(false);
    }
  };

  const billOptions = [['', 'Not linked'], ...plan.bills.map((b) => [b.id, `${b.name || 'New bill'} · day ${b.day}`])];
  const amount = (x) => (x.shortfall_cents ? `short by ${fmt(x.shortfall_cents)}` : fmt(x.cents));
  const removeBtn = (list, x) => (
    <button type="button" class="btn ghost danger" onClick={() => remove(list, x)} aria-label={`Remove ${x.name || 'this entry'}`}>Remove</button>
  );

  return (
    <form class="desk" onSubmit={submit}>
      <section class="hello">
        <p class="eyebrow">Settings · Finance</p>
        <h1>Finance plan</h1>
      </section>
      <div class="tiles settings">
        <Tile id="pl-pay" title="Paydays and paychecks">
          <div class="form-grid">
            <Field label="First payday, day of month"><DayInput value={plan.paydays.first_day} min={5} max={20} onChange={(v) => sub('paydays', { first_day: v })} /></Field>
            <Field label="Second payday">
              <Select value={plan.paydays.second} onChange={(v) => sub('paydays', { second: v })}
                options={[['last_business_day', 'Last business day'], ['day', 'A set day']]} />
            </Field>
            {plan.paydays.second === 'day' && (
              <Field label="Second payday, day of month"><DayInput value={plan.paydays.second_day} min={25} max={31} onChange={(v) => sub('paydays', { second_day: v })} /></Field>
            )}
          </div>
          <p class="small muted">Moves earlier when that isn’t a business day.</p>
          {plan.paychecks.map((x) => (
            <div class="rowf" key={x.id}>
              <Field label="Name"><TextInput value={x.name} onChange={(v) => edit('paychecks', x.id, { name: v })} /></Field>
              <Field label="Each payday"><MoneyInput value={x.cents} onChange={(v) => edit('paychecks', x.id, { cents: v })} /></Field>
              {removeBtn('paychecks', x)}
              <div class="bank-name"><Field label="Bank name contains"><TextInput value={x.match || ''} required={false} minLength={3} placeholder="Optional" onChange={(v) => edit('paychecks', x.id, { match: v })} /></Field></div>
            </div>
          ))}
          <button type="button" class="btn" onClick={() => add('paychecks', { cents: 0 })}>+ Add a paycheck</button>
        </Tile>

        <Tile id="pl-move" title="Each payday">
          {plan.transfers.map((x) => (
            <div class="rowf" key={x.id}>
              <Field label="Name"><TextInput value={x.name} onChange={(v) => edit('transfers', x.id, { name: v })} /></Field>
              <Field label="Amount"><MoneyInput value={x.cents} onChange={(v) => edit('transfers', x.id, { cents: v })} /></Field>
              {x.kind === 'other' ? removeBtn('transfers', x) : <span />}
              <div class="bank-name"><Field label="Bank name contains"><TextInput value={x.match || ''} required={false} minLength={3} placeholder="Optional" onChange={(v) => edit('transfers', x.id, { match: v })} /></Field></div>
            </div>
          ))}
          <button type="button" class="btn" onClick={() => add('transfers', { kind: 'other', cents: 0 })}>+ Add a transfer</button>
          <p class="small muted">You make these yourself. Workdesk only reminds you.</p>
        </Tile>

        <Tile id="pl-bills" title="Bills" chip={`${plan.bills.length} monthly`}>
          {plan.bills.map((b) => (
            <div class="rowf bill" key={b.id}>
              <Field label="Name"><TextInput value={b.name} onChange={(v) => edit('bills', b.id, { name: v })} /></Field>
              <Field label="Amount"><MoneyInput value={b.cents} onChange={(v) => edit('bills', b.id, { cents: v })} /></Field>
              <Field label="Day"><DayInput value={b.day} onChange={(v) => edit('bills', b.id, { day: v })} /></Field>
              {removeBtn('bills', b)}
              <div class="bank-name"><Field label="Bank name contains"><TextInput value={b.match || ''} required={false} minLength={3} placeholder="Optional" onChange={(v) => edit('bills', b.id, { match: v })} /></Field></div>
            </div>
          ))}
          <button type="button" class="btn" onClick={() => add('bills', { cents: 0, day: 1 })}>+ Add a bill</button>
          <p class="small muted">
            Include debt payments here, then link each one to its debt. When a bank is linked, “Bank name contains” is the text that
            identifies the payment, so it’s marked paid by itself.
          </p>
        </Tile>

        <Tile id="pl-debts" title="Debts" chip={`${plan.debts.length}`}>
          {plan.debts.map((d) => (
            <fieldset class="debt-edit" key={d.id}>
              <legend>{d.name || 'New debt'}</legend>
              <div class="form-grid">
                <Field label="Name"><TextInput value={d.name} onChange={(v) => edit('debts', d.id, { name: v })} /></Field>
                <Field label="Type">
                  <Select value={d.kind} options={DEBT_KINDS}
                    onChange={(v) => edit('debts', d.id, { kind: v, extra: v === 'card' || v === 'loan' })} />
                </Field>
                <Field label="Original amount"><MoneyInput value={d.original_cents} onChange={(v) => edit('debts', d.id, { original_cents: v })} /></Field>
                <Field label="Rate %"><MoneyInput percent value={d.rate_bp} onChange={(v) => edit('debts', d.id, { rate_bp: v })} /></Field>
                <Field label={d.kind === 'mortgage' ? 'Principal + interest, no escrow' : 'Monthly payment'}>
                  <MoneyInput value={d.payment_cents} onChange={(v) => edit('debts', d.id, { payment_cents: v })} />
                </Field>
                <Field label="Calendar bill that pays it"><Select value={d.bill_id} options={billOptions} onChange={(v) => edit('debts', d.id, { bill_id: v })} /></Field>
                {d.kind === 'promo' && (
                  <Field label="Promo ends">
                    <input class="inp" type="date" required value={d.promo_end} onInput={(e) => edit('debts', d.id, { promo_end: e.currentTarget.value })} />
                  </Field>
                )}
              </div>
              {d.kind !== 'promo' && <Check checked={d.extra} onChange={(v) => edit('debts', d.id, { extra: v })}>Include in the extra payment order</Check>}
              {d.bill_id && <Check checked={d.auto} onChange={(v) => edit('debts', d.id, { auto: v })}>Lower the balance when its bill is paid</Check>}
              {removeBtn('debts', d)}
            </fieldset>
          ))}
          <button type="button" class="btn" onClick={() => add('debts', { kind: 'card', original_cents: 0, rate_bp: 0, payment_cents: 0, bill_id: '', extra: true, auto: true, promo_end: '' })}>
            + Add a debt
          </button>
          <p class="small muted">Keep paid-off debts here, so half of their payment keeps going to giving.</p>
        </Tile>

        <Tile id="pl-order" title="Extra payment order">
          <p class="small muted">Credit cards go first, highest rate first. Then loans, in this order:</p>
          {loans.length === 0 ? <p class="muted">No loans take extra payments.</p> : (
            <ol class="order">
              {loans.map((d, i) => (
                <li key={d.id}>
                  <span>{i + 1}. {d.name || 'New debt'}</span>
                  <button type="button" class="btn" disabled={i === 0} onClick={() => moveLoan(i, -1)} aria-label={`Move ${d.name} up`}>↑</button>
                  <button type="button" class="btn" disabled={i === loans.length - 1} onClick={() => moveLoan(i, 1)} aria-label={`Move ${d.name} down`}>↓</button>
                </li>
              ))}
            </ol>
          )}
        </Tile>

        <Tile id="pl-funds" title="Funds">
          <div class="form-grid">
            <Field label="Emergency target"><MoneyInput value={plan.emergency.target_cents} onChange={(v) => sub('emergency', { target_cents: v })} /></Field>
            <Field label="Irregular target"><MoneyInput value={plan.irregular.target_cents} onChange={(v) => sub('irregular', { target_cents: v })} /></Field>
            <Field label="Irregular trigger"><MoneyInput value={plan.irregular.trigger_cents} onChange={(v) => sub('irregular', { trigger_cents: v })} /></Field>
            <Field label="Suggest moving"><MoneyInput value={plan.irregular.move_cents} onChange={(v) => sub('irregular', { move_cents: v })} /></Field>
          </div>
          <p class="section sub">Tracked only, like a 401(k)</p>
          {plan.funds.map((f) => (
            <div class="rowf fund-row" key={f.id}>
              <Field label="Name"><TextInput value={f.name} onChange={(v) => edit('funds', f.id, { name: v })} /></Field>
              <Field label="Target (or 0)"><MoneyInput value={f.target_cents} onChange={(v) => edit('funds', f.id, { target_cents: v })} /></Field>
              <Field label="Type"><TextInput value={f.kind} required={false} maxLength={40} onChange={(v) => edit('funds', f.id, { kind: v })} /></Field>
              {removeBtn('funds', f)}
            </div>
          ))}
          <button type="button" class="btn" onClick={() => add('funds', { kind: 'Retirement', target_cents: 0 })}>+ Add a fund</button>
        </Tile>

        <Tile id="pl-rent" title="Rental income">
          <div class="form-grid">
            <Field label="Amount, 0 for none"><MoneyInput value={plan.rent.cents} onChange={(v) => sub('rent', { cents: v })} /></Field>
            <Field label="Expected day"><DayInput value={plan.rent.day} onChange={(v) => sub('rent', { day: v })} /></Field>
            <Field label="Held for"><Select value={plan.rent.bill_id} options={[['', 'Pick a bill'], ...billOptions.slice(1)]} onChange={(v) => sub('rent', { bill_id: v })} /></Field>
            <Field label="Bank name contains"><TextInput value={plan.rent.match || ''} required={false} minLength={3} placeholder="Optional" onChange={(v) => sub('rent', { match: v })} /></Field>
          </div>
          <p class="small muted">Counted only after it arrives, then held until that bill is paid.</p>
        </Tile>

        <Tile id="pl-rules" title="Rules">
          <div class="form-grid">
            <Field label="Floor kept in Bills"><MoneyInput value={plan.rules.floor_cents} onChange={(v) => sub('rules', { floor_cents: v })} /></Field>
            <Field label="Ignore differences up to"><MoneyInput value={plan.rules.tolerance_cents} onChange={(v) => sub('rules', { tolerance_cents: v })} /></Field>
            <Field label="Paid-off debt: % to the next debt"><DayInput value={plan.rules.split_pct} min={0} max={100} onChange={(v) => sub('rules', { split_pct: v })} /></Field>
          </div>
          <p class="small muted">The rest of a paid-off debt’s payment goes to giving.</p>
          <Check checked={plan.rules.emergency_first} onChange={(v) => sub('rules', { emergency_first: v })}>Refill Emergency before extra debt</Check>
        </Tile>
      </div>

      <div class="tile savebar">
        <p role="status">
          {err ? <span class="error">{err}</span>
            : preview?.error ? <span class="warn-text">{preview.error}</span>
            : preview ? <>Next payday: {amount(preview.now)} → <strong>{amount(preview.draft)}</strong></>
            : <span class="muted">Changes apply when you save.</span>}
        </p>
        <button type="button" class="btn ghost" onClick={onCancel}>Cancel</button>
        <button type="submit" class="btn primary" disabled={busy}>{busy ? 'Saving…' : 'Save plan'}</button>
      </div>
    </form>
  );
}
