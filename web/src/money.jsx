import { useState } from 'preact/hooks';

// Money is integer cents everywhere; text is only parsed and formatted here.

export function fmt(cents) {
  const a = Math.abs(cents);
  return `${cents < 0 ? '−' : ''}$${Math.floor(a / 100).toLocaleString('en-US')}.${String(a % 100).padStart(2, '0')}`;
}

export const plain = (cents) => `${cents < 0 ? '-' : ''}${Math.floor(Math.abs(cents) / 100)}.${String(Math.abs(cents) % 100).padStart(2, '0')}`;

// "1,234.5" -> 123450. Works on the digits, so no floating point. Null when not an amount.
export function toCents(text) {
  const m = /^(-?)(\d{1,9})?(?:\.(\d{0,2}))?$/.exec(String(text).replace(/[$,\s]/g, ''));
  if (!m || (m[2] === undefined && !m[3])) return null;
  const c = Number(m[2] || 0) * 100 + Number((m[3] || '').padEnd(2, '0'));
  return m[1] ? -c : c;
}

export function Money({ cents }) {
  return <span class="num">{fmt(cents)}</span>;
}

export function Field({ label, children }) {
  return (
    <label class="field">
      <span>{label}</span>
      {children}
    </label>
  );
}

// A text box for an amount or a rate (both have two decimals). Calls onChange only with
// valid values; anything else blocks the form from submitting.
export function MoneyInput({ value, onChange, allowNegative, percent, ...rest }) {
  const [text, setText] = useState(value === undefined || value === null ? '' : plain(value));
  const input = (e) => {
    const el = e.currentTarget;
    setText(el.value);
    const c = toCents(el.value);
    const ok = c !== null && (allowNegative || c >= 0);
    el.setCustomValidity(ok || el.value === '' ? '' : percent ? 'Enter a rate like 6.25' : 'Enter an amount like 120.50');
    if (ok) onChange(c);
  };
  return <input class="inp" type="text" inputMode={allowNegative ? 'text' : 'decimal'} autocomplete="off" required value={text} onInput={input} {...rest} />;
}
