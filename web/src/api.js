// Thin fetch wrapper for the Workdesk API (session cookie auth).
export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function request(method, url, body) {
  const opts = { method, headers: {}, credentials: 'same-origin' };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(url, opts);
  if (res.status === 204) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, data.error || res.statusText);
  return data;
}

export const api = {
  me: () => request('GET', '/api/me'),
  feedback: (body) => request('POST', '/api/feedback', body),
  boards: () => request('GET', '/api/boards'),
  lists: (boardId) => request('GET', `/api/boards/${boardId}/lists`),
  items: (listId) => request('GET', `/api/lists/${listId}/items`),
  addItem: (listId, title) => request('POST', `/api/lists/${listId}/items`, { title }),
  setDone: (id, done) => request('PATCH', `/api/items/${id}`, { done }),
  deleteItem: (id) => request('DELETE', `/api/items/${id}`),
  timeboxes: (boardId, date) => request('GET', `/api/boards/${boardId}/days/${date}/timeboxes`),
  acceptTimeboxes: (boardId, date, accepted) =>
    request('PATCH', `/api/boards/${boardId}/days/${date}/timeboxes`, { accepted }),
  widgets: (boardId) => request('GET', `/api/boards/${boardId}/widgets`),
  inbox: (boardId) => request('GET', `/api/boards/${boardId}/inbox?status=new`),
  inboxStatus: (id, status) => request('PATCH', `/api/inbox/${id}`, { status }),
  inboxAdd: (id) => request('POST', `/api/inbox/${id}/add`),
  latestBriefing: (boardId) => request('GET', `/api/boards/${boardId}/briefings/latest`),
  tokens: (boardId) => request('GET', `/api/boards/${boardId}/tokens`),
  createToken: (boardId, name) => request('POST', `/api/boards/${boardId}/tokens`, { name }),
  deleteToken: (id) => request('DELETE', `/api/tokens/${id}`),
  connections: () => request('GET', '/api/connections'),
  disconnect: (id) => request('DELETE', `/api/connections/${id}`),
  finance: (boardId) => request('GET', `/api/boards/${boardId}/finance`),
  financeCalendar: (boardId, month) => request('GET', `/api/boards/${boardId}/finance/calendar?month=${month}`),
  financePlan: (boardId) => request('GET', `/api/boards/${boardId}/finance/plan`),
  saveFinancePlan: (boardId, plan, version) => request('PUT', `/api/boards/${boardId}/finance/plan`, { plan, version }),
  previewFinancePlan: (boardId, plan, version) => request('POST', `/api/boards/${boardId}/finance/preview`, { plan, version }),
  financeBalances: (boardId, balances, settled) =>
    request('POST', `/api/boards/${boardId}/finance/balances`, { balances, settled }),
  financeEntries: (boardId, entries, adjust) =>
    request('POST', `/api/boards/${boardId}/finance/entries`, { entries, adjust }),
  deleteFinanceEntry: (boardId, id) => request('DELETE', `/api/boards/${boardId}/finance/entries/${id}`),
  financeTxns: (boardId) => request('GET', `/api/boards/${boardId}/finance/transactions`),
  matchFinanceTxn: (boardId, id, body) => request('POST', `/api/boards/${boardId}/finance/transactions/${id}/match`, body),
  syncFinance: (boardId) => request('POST', `/api/boards/${boardId}/finance/sync`),
  banks: (boardId) => request('GET', `/api/boards/${boardId}/finance/banks`),
  unlinkBank: (boardId, id) => request('DELETE', `/api/boards/${boardId}/finance/banks/${id}`),
  setBankAccount: (boardId, id, role) => request('PUT', `/api/boards/${boardId}/finance/accounts/${id}`, { role }),
  logout: () => request('POST', '/auth/logout'),
};
