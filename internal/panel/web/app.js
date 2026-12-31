/* LiveMirror web panel. Vanilla JS, no dependencies.
 * Every node is built with h()/svg(): no innerHTML, so names and paths that
 * come from origins or users can never inject markup, and no inline styles
 * (the CSP forbids them; sizes are set through the CSSOM). */
'use strict';
(() => {

// ================================================================ DOM helpers

const PROPS = new Set(['value', 'checked', 'disabled', 'selected', 'indeterminate', 'readOnly', 'multiple']);

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  setAttrs(el, attrs);
  append(el, kids);
  if (tag === 'select' && attrs && attrs.value !== undefined) el.value = attrs.value;
  return el;
}

function svg(tag, attrs, ...kids) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  setAttrs(el, attrs);
  append(el, kids);
  return el;
}

function setAttrs(el, attrs) {
  if (!attrs) return;
  for (const [k, v] of Object.entries(attrs)) {
    if (v === null || v === undefined || v === false) continue;
    if (k === 'class') el.setAttribute('class', Array.isArray(v) ? v.filter(Boolean).join(' ') : v);
    else if (k === 'text') el.textContent = v;
    else if (k === 'css') Object.assign(el.style, v);
    else if (k === 'ref') v(el);
    else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (PROPS.has(k)) el[k] = v;
    else el.setAttribute(k, v === true ? '' : String(v));
  }
}

function append(el, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k === null || k === undefined || k === false || k === '') continue;
    el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}

function clear(el) { while (el.firstChild) el.firstChild.remove(); return el; }
function replace(el, ...kids) { clear(el); append(el, kids); return el; }

const ICONS = {
  grid: 'M3 3h7v7H3zM14 3h7v7h-7zM14 14h7v7h-7zM3 14h7v7H3z',
  server: 'M4 3h16a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM4 13h16a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-6a1 1 0 0 1 1-1zM7 7h.01M7 17h.01',
  download: 'M12 3v12M7 10l5 5 5-5M5 21h14',
  folder: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
  file: 'M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8zM14 3v5h5',
  up: 'M12 20V5M6 11l6-6 6 6',
  list: 'M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01',
  activity: 'M22 12h-4l-3 9L9 3l-3 9H2',
  shield: 'M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z',
  sliders: 'M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6',
  logout: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9',
  plus: 'M12 5v14M5 12h14',
  refresh: 'M21 12a9 9 0 1 1-3-6.7L21 8M21 3v5h-5',
  trash: 'M3 6h18M8 6V4h8v2M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6M10 11v6M14 11v6',
  edit: 'M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z',
  x: 'M18 6 6 18M6 6l12 12',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zM12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
  lock: 'M5 11h14v10H5zM8 11V7a4 4 0 0 1 8 0v4',
  unlock: 'M5 11h14v10H5zM8 11V7a4 4 0 0 1 7.7-1.5',
  moon: 'M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z',
  sun: 'M12 17a5 5 0 1 0 0-10 5 5 0 0 0 0 10zM12 1v2M12 21v2M4.2 4.2l1.4 1.4M18.4 18.4l1.4 1.4M1 12h2M21 12h2M4.2 19.8l1.4-1.4M18.4 5.6l1.4-1.4',
  auto: 'M12 3a9 9 0 1 0 0 18zM12 3a9 9 0 0 1 0 18',
  menu: 'M3 6h18M3 12h18M3 18h18',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  check: 'M20 6 9 17l-5-5',
  zap: 'M13 2 3 14h9l-1 8 10-12h-9z',
  disk: 'M22 12H2M5.5 5h13l3.5 7v6a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-6zM6 16h.01M10 16h.01',
  table: 'M3 3h18v18H3zM3 9h18M3 15h18M9 3v18',
  scan: 'M3 7V3h4M17 3h4v4M21 17v4h-4M7 21H3v-4M7 12h10',
  external: 'M15 3h6v6M10 14 21 3M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6',
  code: 'M16 18l6-6-6-6M8 6l-6 6 6 6',
  copy: 'M9 9h12v12H9zM5 15H3V3h12v2',
  key: 'M21 2l-2 2M15.5 7.5l3 3L22 7l-3-3M11.4 11.6a5.5 5.5 0 1 1-7.8 7.8 5.5 5.5 0 0 1 7.8-7.8zM11.4 11.6 19 4',
  clock: 'M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 6v6l4 2',
  bell: 'M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10.3 21a1.94 1.94 0 0 0 3.4 0',
  bellOff: 'M13.7 21a2 2 0 0 1-3.4 0M18.6 13A17.9 17.9 0 0 1 18 8M6.3 6.3A5.9 5.9 0 0 0 6 8c0 7-3 9-3 9h14M18 8a6 6 0 0 0-9.3-5M2 2l20 20',
  send: 'M22 2 11 13M22 2l-7 20-4-9-9-4z',
  search: 'M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM20 20l-4-4',
  back: 'M9 6l6 6-6 6',
  swap: 'M20 8H5M9 4 5 8l4 4M4 16h15M15 12l4 4-4 4',
  nodes: 'M9 2h6v6H9zM2 16h6v6H2zM16 16h6v6h-6zM12 8v4M5 16v-4h14v4',
  bars: 'M4 20V12M10 20V4M16 20v-9M22 20H2',
};

function icon(name) {
  return svg('svg', { viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.5,
    'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' },
  svg('path', { d: ICONS[name] || '' }));
}

function btn(label, opts = {}) {
  const cls = ['btn', opts.kind, opts.size, !label && 'icon'];
  return h('button', { type: opts.type || 'button', class: cls, onclick: opts.onclick, disabled: opts.disabled,
    title: opts.title, 'aria-label': opts.title || null },
  opts.icon && icon(opts.icon), label);
}

// Runs an async action while showing a spinner in the button.
async function busy(button, fn) {
  if (button.disabled) return;
  const saved = [...button.childNodes];
  button.disabled = true;
  replace(button, h('span', { class: 'spinner', 'aria-hidden': 'true' }), saved.filter(n => n.nodeType === 3));
  try { return await fn(); } finally { button.disabled = false; replace(button, saved); }
}

// ================================================================ formatting

// Numbers inside Persian text use Persian digits; technical values (sizes,
// rates, IPs, paths, versions) stay Latin and are bidi-isolated so "24.8 MiB"
// never flips to "MiB 24.8" inside right-to-left text.
// Latin digits everywhere (sizes, IPs, versions are Latin anyway); Jalali dates.
const LOC = 'fa-IR-u-nu-latn';
const nf = new Intl.NumberFormat(LOC);
const pf = new Intl.NumberFormat(LOC, { style: 'percent', maximumFractionDigits: 1 });
const rtf = new Intl.RelativeTimeFormat('fa-u-nu-latn', { numeric: 'auto' });
const LRI = '\u2066', PDI = '\u2069';

function fmtNum(n) { return nf.format(n || 0); }

function ltr(s) { return LRI + s + PDI; }

// bidiText isolates the Latin runs (hosts, versions, dates, commands) of a
// Persian sentence that came from the server, like alerts.bidi in Go.
const LTR_RUN = /[A-Za-z0-9(/@~$<-][\x20-\x7e]*[A-Za-z0-9)/\]>%]|[A-Za-z0-9]/g;
function bidiText(s) { return String(s || '').replace(LTR_RUN, m => LRI + m + PDI); }

function fmtBytes(n, digits = 1) {
  n = Number(n) || 0;
  if (n < 1024) return ltr(n + ' B');
  const units = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return ltr(n.toFixed(n >= 100 ? 0 : digits) + ' ' + units[i]);
}

function fmtRate(bps) { return bps > 0 ? ltr(fmtBytes(bps) + '/s') : '—'; }

function fmtPct(x) { return pf.format(x >= 0.995 && x < 1 ? 0.99 : x); }

function toDate(v) { return v instanceof Date ? v : new Date(v); }
function validDate(v) { const d = toDate(v); return v && !isNaN(d) && d.getFullYear() > 1971; }

function fmtDate(v) {
  if (!validDate(v)) return '—';
  return toDate(v).toLocaleString(LOC, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
}

function fmtTime(v) {
  return validDate(v) ? toDate(v).toLocaleTimeString(LOC, { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : '—';
}

function fmtRel(v) {
  if (!validDate(v)) return '—';
  const s = (toDate(v).getTime() - Date.now()) / 1000;
  const a = Math.abs(s);
  if (a < 45) return s < 0 ? 'لحظاتی پیش' : 'چند لحظه دیگر';
  if (a < 3600) return rtf.format(Math.round(s / 60), 'minute');
  if (a < 86400) return rtf.format(Math.round(s / 3600), 'hour');
  if (a < 86400 * 30) return rtf.format(Math.round(s / 86400), 'day');
  if (a < 86400 * 365) return rtf.format(Math.round(s / (86400 * 30)), 'month');
  return rtf.format(Math.round(s / (86400 * 365)), 'year');
}

function timeEl(v) {
  return h('time', { datetime: validDate(v) ? toDate(v).toISOString() : null, title: fmtDate(v), class: 'nowrap' }, fmtRel(v));
}

function fmtSeconds(sec, maxParts = 2) {
  sec = Math.max(0, Math.round(sec));
  const parts = [[86400, 'روز'], [3600, 'ساعت'], [60, 'دقیقه'], [1, 'ثانیه']];
  const out = [];
  for (const [n, w] of parts) {
    if (sec >= n || (n === 1 && !out.length)) {
      out.push(fmtNum(Math.floor(sec / n)) + ' ' + w);
      sec %= n;
    }
    if (out.length === maxParts) break;
  }
  return out.join(' و ');
}

// parseSize mirrors units.ParseSize: "0", "1048576", "512K", "1.5G" (base 1024).
function parseSize(s) {
  s = String(s ?? '').trim().replace(/\s+/g, '');
  if (s === '' || s === '0') return 0;
  const m = /^(\d+(?:\.\d+)?)([KMGTP])?(?:I?B)?$/i.exec(s);
  if (!m) return NaN;
  const mul = { '': 1, K: 1024, M: 1024 ** 2, G: 1024 ** 3, T: 1024 ** 4, P: 1024 ** 5 }[(m[2] || '').toUpperCase()];
  return Math.round(parseFloat(m[1]) * mul);
}

function sizeText(n) {
  n = Number(n) || 0;
  if (!n) return '0';
  for (const [u, m] of [['T', 1024 ** 4], ['G', 1024 ** 3], ['M', 1024 ** 2], ['K', 1024]]) {
    if (n >= m && (n % m === 0 || (n / m) * 10 % 1 === 0)) return String(n / m) + u;
  }
  return String(n);
}

const STATUS = {
  queued: ['در صف', 'info'],
  running: ['در حال دانلود', 'accent running'],
  done: ['کامل', 'good'],
  failed: ['ناموفق', 'bad'],
};
const REASON = { miss: 'درخواست کاربر', manual: 'دستی', refresh: 'به‌روزرسانی', update: 'به‌روزرسانی دستی' };
const OUTCOME = {
  created: 'به صف اضافه شد', requeued: 'دوباره در صف', already_queued: 'از قبل در صف',
  suppressed: 'اخیراً ناموفق (رد شد)', exists: 'از قبل روی دیسک', excluded: 'مشمول قانون عدم ذخیره',
  deleted: 'حذف شد', check_scheduled: 'بازبینی زمان‌بندی شد',
  locked: 'قفل شد', unlocked: 'قفل باز شد', kept_locked: 'قفل است و دست نخورد',
};

function statusBadge(st) {
  const [label, cls] = STATUS[st] || [st, ''];
  return h('span', { class: ['badge', cls] }, label);
}

function countBy(list, key) {
  const out = {};
  for (const x of list) { const k = key(x); out[k] = (out[k] || 0) + 1; }
  return out;
}

function outcomeSummary(results) {
  const errs = results.filter(r => r.error);
  const ok = countBy(results.filter(r => !r.error), r => r.outcome || 'ok');
  const parts = Object.entries(ok).map(([k, n]) => `${OUTCOME[k] || k}: ${fmtNum(n)}`);
  if (errs.length) parts.push(`خطا: ${fmtNum(errs.length)}`);
  return { text: parts.join(' · ') || 'انجام شد', errors: errs };
}

// ================================================================ API

class ApiError extends Error {
  constructor(status, message, detail, body) {
    super(message);
    this.status = status;
    this.detail = detail || '';
    this.body = body;
  }
}

const ERR_FA = [
  [/^unauthorized$/, 'نشست شما به پایان رسیده است؛ دوباره وارد شوید'],
  [/^csrf check failed/, 'بررسی امنیتی درخواست ناموفق بود؛ صفحه را دوباره بارگذاری کنید'],
  [/^too many failed logins, try again in (\d+) minutes/, (m) => `به دلیل تلاش‌های ناموفق زیاد، ورود تا ${m[1]} دقیقه دیگر مسدود است`],
  [/^invalid username, password or code$/, 'نام کاربری، رمز عبور یا کد نادرست است'],
  [/^two-factor code required$/, 'کد ورود دومرحله‌ای را وارد کنید'],
  [/^panel admin is not configured/, 'حساب مدیر هنوز تنظیم نشده است. روی سرور اجرا کنید: sudo livemirror panel passwd'],
  [/^current password is wrong$/, 'رمز فعلی نادرست است'],
  [/^password is wrong$/, 'رمز عبور نادرست است'],
  [/^password must be at least (\d+) characters$/, (m) => `رمز عبور باید دست‌کم ${m[1]} نویسه باشد`],
  [/^password must be at most 72 bytes$/, 'رمز عبور بیش از حد طولانی است'],
  [/^the code is not valid/, 'کد معتبر نیست؛ ساعت گوشی را بررسی کنید'],
  [/^start the setup first$/, 'ابتدا راه‌اندازی را شروع کنید'],
  [/^nginx (\w+) failed, previous configuration restored$/, 'آزمون/بارگذاری nginx ناموفق بود و پیکربندی قبلی بازگردانده شد'],
  [/^the custom nginx configuration of this mirror does not fit/, 'پیکربندی nginx سفارشی این میرور با تنظیمات جدید نمی‌خواند؛ اول آن را ویرایش کنید یا به پیکربندی خودکار برگردانید'],
  [/^certbot failed/, 'صدور گواهی با certbot ناموفق بود'],
  [/^forbidden(?:: (\S+) is not allowed)?/, (m) => m[1] ? `IP شما (${ltr(m[1])}) اجازهٔ باز کردن پنل را ندارد. روی سرور اجرا کنید: ${ltr('sudo livemirror panel allow ' + m[1])}` : 'دسترسی از این نشانی مجاز نیست'],
  [/^this would lock you out: your own address (\S+)/, (m) => `با این تغییر دسترسی خودتان قطع می‌شود؛ IP شما (${ltr(m[1])}) در فهرست نیست`],
  [/^invalid IP (?:address|range) "(.*)"/, (m) => `${ltr(m[1])} یک IP یا رنج درست نیست؛ نمونه: ${ltr('203.0.113.7')} یا ${ltr('203.0.113.0/24')}`],
  [/covers every address/, 'این رنج همهٔ IPها را در بر می‌گیرد؛ برای باز کردن پنل روی همه، فهرست را خالی کنید'],
  [/^the note must be one line/, 'توضیح باید یک خط و حداکثر 80 نویسه باشد'],
  [/^mirror \S+ is disabled$/, 'این میرور غیرفعال است؛ اول آن را فعال کنید'],
  [/^the file is not UTF-8 text$/, 'این فایل متنی (UTF-8) نیست و در پنل ویرایش نمی‌شود'],
  [/^the file is larger than (\d+) KiB/, (m) => `فایل بزرگ‌تر از ${ltr(m[1] + ' KiB')} است و در پنل ویرایش نمی‌شود`],
  [/^the file changed since it was opened$/, 'این فایل بعد از باز شدن در ویرایشگر عوض شده است'],
  [/^the file is being downloaded$/, 'این فایل همین حالا در حال دانلود است؛ چند لحظه بعد دوباره ذخیره کنید'],
  [/^this panel is open over plain HTTP/, 'پنل با HTTP باز شده است؛ برای فرستادن رمز سرور آن را با HTTPS باز کنید'],
];

function translateError(msg) {
  for (const [re, fa] of ERR_FA) {
    const m = re.exec(msg || '');
    if (m) return typeof fa === 'function' ? fa(m) : fa;
  }
  return null;
}

function csrfToken() {
  const m = /(?:^|;\s*)lm_csrf=([^;]+)/.exec(document.cookie);
  return m ? decodeURIComponent(m[1]) : '';
}

async function api(method, path, body, opts = {}) {
  const init = { method, credentials: 'same-origin', headers: { Accept: 'application/json', 'X-CSRF-Token': csrfToken() } };
  if (body !== undefined) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch('/api/v1' + path, init);
  } catch (e) {
    setOnline(false);
    throw new ApiError(0, 'ارتباط با سرور برقرار نشد');
  }
  setOnline(true);
  const isJSON = (res.headers.get('content-type') || '').includes('json');
  const data = isJSON ? await res.json().catch(() => null) : await res.text();
  if (!res.ok) {
    const raw = (data && data.error) || (typeof data === 'string' && data.trim()) || res.statusText;
    if (res.status === 401 && !opts.auth) sessionExpired();
    throw new ApiError(res.status, raw, data && data.detail, data);
  }
  return data;
}

const GET = (p, o) => api('GET', p, undefined, o);
const POST = (p, b, o) => api('POST', p, b, o);
const qs = (o) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(o)) if (v !== '' && v !== null && v !== undefined) p.set(k, v);
  const s = p.toString();
  return s ? '?' + s : '';
};

// ================================================================ toasts & dialogs

function toast(msg, opts = {}) {
  const box = document.getElementById('toasts');
  const t = h('div', { class: ['toast', opts.error && 'error'], role: opts.error ? 'alert' : 'status' },
    msg, opts.detail && h('span', { class: 'detail' }, opts.detail));
  box.append(t);
  setTimeout(() => t.remove(), opts.error ? 9000 : 4000);
}

function showError(err, title = 'عملیات ناموفق بود') {
  if (!(err instanceof ApiError)) { console.error(err); err = new ApiError(0, String(err && err.message || err)); }
  if (err.status === 401) return;
  const fa = translateError(err.message) || (err.body && err.body.code ? bidiText(err.message) : null);
  if (err.detail && err.detail.length > 160) {
    dialog({ title, wide: true, body: [
      h('p', { class: 'alert bad' }, fa || err.message),
      h('pre', { class: 'code wrap' }, err.detail),
    ] });
    return;
  }
  toast(fa || title, { error: true, detail: [fa ? '' : err.message, err.detail].filter(Boolean).join(' — ') || null });
}

function dialog({ title, body, wide, actions }) {
  return new Promise((resolve) => {
    const dlg = h('dialog', { class: ['modal', wide && 'wide'], 'aria-label': title });
    const close = (v) => { dlg.close(); dlg.remove(); resolve(v); };
    const foot = actions || [btn('بستن', { onclick: () => close(false) })];
    append(dlg, [
      h('div', { class: 'modal-head' }, h('h3', null, title), h('span', { class: 'spacer' }),
        btn('', { icon: 'x', kind: 'ghost', size: 'sm', title: 'بستن', onclick: () => close(false) })),
      h('div', { class: 'modal-body' }, body),
      h('div', { class: 'modal-foot' }, typeof foot === 'function' ? foot(close) : foot),
    ]);
    dlg.addEventListener('cancel', (e) => { e.preventDefault(); close(false); });
    document.body.append(dlg);
    dlg.showModal();
  });
}

function confirmDialog({ title, body, ok = 'تأیید', danger = false }) {
  return dialog({ title, body: typeof body === 'string' ? h('p', null, body) : body, actions: (close) => [
    btn(ok, { kind: danger ? 'danger solid' : 'primary', onclick: () => close(true) }),
    btn('انصراف', { onclick: () => close(false) }),
  ] });
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('کپی شد');
  } catch {
    const ta = h('textarea', { class: 'sr-only' });
    ta.value = text;
    document.body.append(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
    toast('کپی شد');
  }
}

// ================================================================ app state, theme, router

const state = { me: null, mirrors: [], online: true, failed: 0, alerts: 0 };
let current = null; // active page context

// The page always carries the resolved theme, so the styles need one dark block.
const darkMode = matchMedia('(prefers-color-scheme: dark)');
function theme() { const t = localStorage.getItem('lm_theme'); return t === 'light' || t === 'dark' ? t : 'auto'; }
function applyTheme() {
  const t = theme();
  document.documentElement.setAttribute('data-theme', t === 'auto' ? (darkMode.matches ? 'dark' : 'light') : t);
}
applyTheme();
darkMode.addEventListener('change', applyTheme);

function setOnline(on) {
  if (state.online === on) return;
  state.online = on;
  const dot = document.querySelector('.live-dot');
  if (dot) dot.classList.toggle('off', !on);
  const txt = document.getElementById('live-text');
  if (txt) txt.textContent = on ? 'متصل' : 'قطع ارتباط';
}

const NAV = [
  { path: '/', label: 'داشبورد', icon: 'grid' },
  { label: 'سرویس' },
  { path: '/mirrors', label: 'میرورها', icon: 'server' },
  { path: '/files', label: 'فایل‌ها', icon: 'folder' },
  { path: '/checks', label: 'بازبینی', icon: 'clock' },
  { path: '/jobs', label: 'صف دانلود', icon: 'download', badge: ['nav-failed', 'دانلودهای ناموفق'] },
  { path: '/nodes', label: 'Node', icon: 'nodes' },
  { label: 'پایش' },
  { path: '/requests', label: 'لاگ درخواست‌ها', icon: 'list' },
  { path: '/alerts', label: 'هشدارها', icon: 'bell', badge: ['nav-alerts', 'هشدارهای فعال'] },
  { path: '/events', label: 'رویدادها', icon: 'activity' },
  { label: 'مدیریت' },
  { path: '/audit', label: 'گزارش ممیزی', icon: 'shield' },
  { path: '/settings', label: 'تنظیمات', icon: 'sliders' },
];

const ROUTES = [
  [/^\/$/, () => pageDashboard, '/'],
  [/^\/mirrors$/, () => pageMirrors, '/mirrors'],
  [/^\/mirrors\/new$/, () => pageMirrorEdit, '/mirrors'],
  [/^\/mirrors\/([^/]+)\/stats$/, () => pageMirrorStats, '/mirrors'],
  [/^\/mirrors\/([^/]+)\/nginx$/, () => pageMirrorNginx, '/mirrors'],
  [/^\/mirrors\/([^/]+)\/files$/, () => pageFiles, '/mirrors'],
  [/^\/mirrors\/([^/]+)\/files\/edit$/, () => pageFileEdit, '/mirrors'],
  [/^\/mirrors\/([^/]+)$/, () => pageMirrorEdit, '/mirrors'],
  [/^\/jobs$/, () => pageJobs, '/jobs'],
  [/^\/requests$/, () => pageRequests, '/requests'],
  [/^\/files$/, () => pageFiles, '/files'],
  [/^\/checks$/, () => pageChecks, '/checks'],
  [/^\/nodes$/, () => pageNodes, '/nodes'],
  [/^\/nodes\/new$/, () => pageNodeNew, '/nodes'],
  [/^\/nodes\/([^/]+)$/, () => pageNode, '/nodes'],
  [/^\/alerts$/, () => pageAlerts, '/alerts'],
  [/^\/events$/, () => pageEvents, '/events'],
  [/^\/audit$/, () => pageAudit, '/audit'],
  [/^\/settings$/, () => pageSettings, '/settings'],
];

function parseHash() {
  const raw = location.hash.replace(/^#/, '') || '/';
  const [path, query] = raw.split('?');
  return { path: path || '/', query: new URLSearchParams(query || '') };
}

function go(path, query) {
  const q = query ? qs(query) : '';
  const target = '#' + path + q;
  if (location.hash === target) route(); else location.hash = target;
}

// setQuery updates the URL of the current page without re-rendering it. With
// push the back button returns to the previous one.
function setQuery(query, push) {
  const target = '#' + parseHash().path + qs(query);
  if (push && target !== location.hash) history.pushState(null, '', target); else history.replaceState(null, '', target);
}

function route() {
  if (!state.me) return;
  if (current) current.dispose();
  const { path, query } = parseHash();
  let match = null;
  for (const [re, page, nav] of ROUTES) {
    const m = re.exec(path);
    if (m) { match = { page: page(), params: m.slice(1).map(decodeURIComponent), nav }; break; }
  }
  if (!match) { go('/'); return; }
  document.querySelectorAll('.nav a').forEach(a => {
    if (a.dataset.path === match.nav) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  });
  document.querySelector('.shell')?.classList.remove('nav-open');
  const el = clear(document.getElementById('page'));
  const ctx = makeContext(el, match.params, query);
  current = ctx;
  scroller().scrollTop = 0;
  Promise.resolve(match.page(ctx)).catch((e) => {
    if (!ctx.alive) return;
    if (e instanceof ApiError && e.status === 401) return;
    replace(el, h('div', { class: 'alert bad' }, 'بارگذاری صفحه ناموفق بود: ', translateError(e.message) || e.message));
  });
}

function makeContext(el, params, query) {
  const cleanups = [];
  const ctx = {
    el, params, query, alive: true,
    onDispose(fn) { cleanups.push(fn); },
    dispose() { ctx.alive = false; cleanups.forEach(fn => { try { fn(); } catch { /* ignore */ } }); },
    title(t) { document.title = t + ' · LiveMirror'; },
    // poll runs fn now and then every ms while the page is open; hidden tabs pause.
    poll(fn, ms) {
      let timer = null;
      const tick = async () => {
        if (!ctx.alive) return;
        if (!document.hidden) {
          try { await fn(); } catch (e) { if (!(e instanceof ApiError) || e.status !== 401) console.warn(e); }
        }
        if (ctx.alive) timer = setTimeout(tick, ms);
      };
      tick();
      ctx.onDispose(() => clearTimeout(timer));
      return { now() { clearTimeout(timer); tick(); } };
    },
  };
  return ctx;
}

function sessionExpired() {
  if (!state.me) return;
  state.me = null;
  if (current) current.dispose();
  current = null;
  renderLogin('نشست شما به پایان رسیده است؛ دوباره وارد شوید.');
}

async function loadMirrors() {
  state.mirrors = await GET('/mirrors');
  return state.mirrors;
}

function debounce(fn, ms) {
  let t;
  return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); };
}

// ================================================================ login

function renderLogin(notice) {
  const app = document.getElementById('app');
  app.className = '';
  app.removeAttribute('aria-busy');
  let msg, userIn, passIn, codeField, codeIn, submit;
  const form = h('form', { novalidate: true, onsubmit: async (e) => {
    e.preventDefault();
    msg.className = 'hidden';
    await busy(submit, async () => {
      try {
        await POST('/auth/login', { username: userIn.value.trim(), password: passIn.value, code: codeIn.value.trim() }, { auth: true });
        scene.dispose();
        await boot();
      } catch (err) {
        const needCode = err.body && err.body.totp_required;
        if (needCode && codeField.classList.contains('hidden')) {
          codeField.classList.remove('hidden');
          codeIn.focus();
          msg.className = 'alert';
          msg.textContent = 'ورود دومرحله‌ای فعال است؛ کد 6 رقمی برنامه احراز هویت را وارد کنید.';
          return;
        }
        msg.className = 'alert bad';
        msg.textContent = translateError(err.message) || err.message;
        if (needCode) { codeIn.value = ''; codeIn.focus(); } else passIn.select();
      }
    });
  } },
  msg = h('div', { class: notice ? 'alert warn' : 'hidden', role: 'alert' }, notice || ''),
  h('label', { class: 'field' }, h('span', null, 'نام کاربری'),
    userIn = h('input', { class: 'input ltr', name: 'username', autocomplete: 'username', required: true, autofocus: true, spellcheck: 'false' })),
  h('label', { class: 'field' }, h('span', null, 'رمز عبور'),
    passIn = h('input', { class: 'input ltr', type: 'password', name: 'password', autocomplete: 'current-password', required: true })),
  codeField = h('label', { class: 'field hidden' }, h('span', null, 'کد ورود دومرحله‌ای'),
    codeIn = h('input', { class: 'input ltr', name: 'code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: 6, pattern: '[0-9]*' })),
  submit = btn('ورود', { kind: 'primary', type: 'submit' }));

  const scene = loginScene();
  replace(app, h('div', { class: 'login' },
    h('main', { class: 'login-panel' }, brand(),
      h('div', { class: 'login-form' }, h('h1', null, 'ورود به پنل مدیریت'),
        h('p', null, 'با حساب مدیر همین سرور وارد شوید'), form)),
    scene));
  document.title = 'ورود · LiveMirror';
  userIn.focus();
}

// The login picture explains the product: the first request comes from the
// origin, the next ones from this server. It is a drawing, not live data.
function loginScene() {
  const flow = flowMap({ height: 380 });
  flow.set({ plain: true, share: 0.86,
    origins: [5, 9, 3].map((v, i) => ({ id: 'o' + i, value: v })),
    users: [4, 7, 9, 5, 3].map((v, i) => ({ id: 'u' + i, value: v })) });
  let n = 0;
  const timer = setInterval(() => {
    if (document.hidden) return;
    n++;
    flow.pulse({ origin: 'o' + (n % 3), user: 'u' + ((n * 2) % 5), hit: n % 4 !== 0 });
  }, 900);
  const el = h('div', { class: 'login-scene on-dark', 'aria-hidden': 'true' },
    h('p', { class: 'say' }, 'بار اول از ', h('i', null, 'مبدأ'), '، دفعه‌های بعد از ', h('em', null, 'همین سرور')), flow);
  el.dispose = () => { clearInterval(timer); flow.dispose(); };
  return el;
}

// Two roads in from the origin, one road out to the users.
function brand() {
  return h('div', { class: 'brand' },
    svg('svg', { class: 'brand-mark', viewBox: '0 0 34 34', fill: 'none', 'stroke-width': 3, 'stroke-linecap': 'round', 'aria-hidden': 'true' },
      svg('path', { class: 'bm-in', d: 'M31 6c-7 0-6 11-14 11' }),
      svg('path', { class: 'bm-out', d: 'M31 28c-7 0-6-11-14-11M17 17H3' }),
      svg('circle', { class: 'bm-core', cx: 17, cy: 17, r: 4.5 })),
    h('div', null, h('b', null, 'LiveMirror'), h('small', null, 'پنل مدیریت میرور')));
}

// ================================================================ shell

function renderShell() {
  const app = document.getElementById('app');
  app.className = '';
  app.removeAttribute('aria-busy');
  const nav = h('nav', { class: 'nav', 'aria-label': 'منوی اصلی' }, NAV.map(n => n.label && !n.path
    ? h('div', { class: 'nav-label' }, n.label)
    : h('a', { href: '#' + n.path, 'data-path': n.path }, icon(n.icon), n.label,
      n.badge && h('span', { class: 'count hidden', id: n.badge[0], title: n.badge[1] }))));
  const themeSeg = segmented([['light', 'روشن', 'sun'], ['auto', 'خودکار', 'auto'], ['dark', 'تیره', 'moon']], theme(), (t) => {
    localStorage.setItem('lm_theme', t);
    applyTheme();
  }, 'پوستهٔ پنل');
  const toggle = (open) => shell.classList.toggle('nav-open', open);
  const user = state.me.user || '';
  const shell = h('div', { class: 'shell' },
    h('div', { class: 'mbar on-dark' }, btn('', { icon: 'menu', kind: 'ghost', title: 'منو', onclick: () => toggle(true) }), brand(),
      h('span', { class: 'spacer' }), btn('', { icon: 'search', kind: 'ghost', title: 'جستجو', onclick: openPalette })),
    h('div', { class: 'scrim', onclick: () => toggle(false) }),
    h('aside', { class: 'sidebar on-dark' }, brand(),
      h('button', { class: 'finder', type: 'button', onclick: openPalette }, icon('search'), 'رفتن به…', h('kbd', null, 'Ctrl K')),
      nav,
      h('div', { class: 'side-foot' }, themeSeg,
        h('div', { class: 'me' },
          h('a', { class: 'avatar', href: '#/settings', title: 'حساب کاربری' }, user.slice(0, 1) || '?'),
          h('div', { class: 'who' }, h('span', { class: 'ltr' }, user),
            h('div', null, h('span', { class: 'live-dot', 'aria-hidden': 'true' }), h('span', { id: 'live-text' }, 'متصل'),
              h('span', { class: 'ltr' }, 'v' + (state.me.version || '').replace(/^v/, '')))),
          btn('', { icon: 'logout', kind: 'ghost', size: 'sm', title: 'خروج', onclick: logout })))),
    h('div', { class: 'main', id: 'scroller' }, managedBar(), h('main', { class: 'content', id: 'page', tabindex: '-1' })));
  replace(app, shell);
}

function primaryName(m) { try { return new URL(m.panel_url).hostname; } catch { return m.primary || m.primary_ip; } }

// managedBar tells on every page of a node where its settings come from.
function managedBar() {
  const m = state.me.node;
  return m && h('div', { class: 'managed-bar' }, icon('nodes'), h('span', null, 'این سرور یک Node است و میرورها و گواهی‌هایش از ', h('span', { class: 'ltr mono' }, primaryName(m)), ' می‌آید'),
    h('a', { href: '#/nodes' }, 'جزئیات'));
}

function scroller() { return document.getElementById('scroller') || document.documentElement; }

// ---- finder: every page and every mirror, from the keyboard

function openPalette() {
  if (!state.me || document.querySelector('dialog[open]')) return;
  document.querySelector('.shell')?.classList.remove('nav-open');
  const items = NAV.filter(n => n.path).map(n => ({ label: n.label, icon: n.icon, path: n.path, note: 'صفحه' }));
  const addMirrors = () => {
    for (const m of state.mirrors) {
      const p = '/mirrors/' + encodeURIComponent(m.id);
      const keys = [m.id, ...m.domains, m.origin].join(' ');
      items.push({ label: m.id, icon: 'bars', path: p + '/stats', note: 'آمار میرور', keys },
        { label: m.id, icon: 'sliders', path: p, note: 'تنظیمات میرور', keys },
        { label: m.id, icon: 'code', path: p + '/nginx', note: 'پیکربندی nginx', keys });
    }
  };
  if (!state.me.node) {
    items.push({ label: 'میرور جدید', icon: 'plus', path: '/mirrors/new', note: 'ساخت' },
      { label: 'Node جدید', icon: 'plus', path: '/nodes/new', note: 'نصب روی سرور دیگر', keys: 'server نود' });
  }
  let shown = [], at = 0;
  const list = h('ul', { role: 'listbox', id: 'pal-list', 'aria-label': 'نتیجه‌ها' });
  const input = h('input', { type: 'text', placeholder: 'نام صفحه، میرور یا دامنه', 'aria-label': 'رفتن به', role: 'combobox',
    'aria-expanded': 'true', 'aria-controls': 'pal-list', autocomplete: 'off', spellcheck: 'false' });
  const dlg = h('dialog', { class: 'modal palette', 'aria-label': 'رفتن به' }, h('div', { class: 'pal-in' }, icon('search'), input), list);
  const close = () => { dlg.close(); dlg.remove(); };
  const pick = (it) => { if (!it) return; close(); go(it.path); };
  const mark = (i) => {
    at = Math.max(0, Math.min(shown.length - 1, i));
    [...list.children].forEach((li, k) => li.setAttribute('aria-selected', String(k === at)));
    if (shown.length) { list.children[at].scrollIntoView({ block: 'nearest' }); input.setAttribute('aria-activedescendant', 'pal-' + at); }
  };
  const render = () => {
    const words = input.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
    shown = items.filter(it => { const t = (it.label + ' ' + it.note + ' ' + (it.keys || '')).toLowerCase(); return words.every(w => t.includes(w)); }).slice(0, 40);
    replace(list, shown.length ? shown.map((it, i) => h('li', { role: 'option', id: 'pal-' + i, onclick: () => pick(it), onmousemove: () => at !== i && mark(i) },
      icon(it.icon), h('span', null, it.label), h('small', null, it.note))) : h('div', { class: 'empty slim' }, 'چیزی پیدا نشد'));
    mark(0);
  };
  input.addEventListener('input', render);
  dlg.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); mark(at + 1); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); mark(at - 1); }
    else if (e.key === 'Enter') { e.preventDefault(); pick(shown[at]); }
  });
  dlg.addEventListener('cancel', (e) => { e.preventDefault(); close(); });
  dlg.addEventListener('click', (e) => { if (e.target === dlg) close(); });
  document.body.append(dlg);
  dlg.showModal();
  if (state.mirrors.length) addMirrors(); else loadMirrors().then(() => { addMirrors(); if (dlg.open) render(); }).catch(() => {});
  render();
  input.focus();
}

document.addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.code === 'KeyK' && state.me) { e.preventDefault(); openPalette(); }
  else if (e.key === 'Escape') document.querySelector('.shell')?.classList.remove('nav-open');
});

async function logout() {
  try { await POST('/auth/logout'); } catch { /* ignore */ }
  state.me = null;
  if (current) current.dispose();
  current = null;
  location.hash = '';
  renderLogin();
}

// Background status for the sidebar: connectivity and failed-job count.
let statusTimer = null;
function startStatusPoll() {
  clearTimeout(statusTimer);
  const tick = async () => {
    if (!state.me) return;
    if (!document.hidden) {
      try {
        const live = await GET('/live');
        updateFailedBadge(live.jobs && live.jobs.failed);
        updateAlertBadge(live.alerts_firing);
      } catch { /* shown via setOnline */ }
    }
    statusTimer = setTimeout(tick, 15000);
  };
  tick();
}

function updateFailedBadge(n) {
  state.failed = n || 0;
  const el = document.getElementById('nav-failed');
  if (!el) return;
  el.textContent = fmtNum(state.failed);
  el.classList.toggle('hidden', !state.failed);
}

async function boot() {
  try {
    state.me = await GET('/auth/me', { auth: true });
  } catch (e) {
    if (e.status === 401 || e.status === 403) { renderLogin(e.status === 403 ? translateError(e.message) : ''); return; }
    replace(document.getElementById('app'), h('div', { class: 'on-dark' },
      h('div', { class: 'alert bad' }, 'ارتباط با سرور برقرار نشد. ', btn('تلاش دوباره', { size: 'sm', onclick: boot }))));
    return;
  }
  renderShell();
  startStatusPoll();
  route();
}

window.addEventListener('hashchange', route);
document.addEventListener('visibilitychange', () => { if (!document.hidden && state.me) startStatusPoll(); });

// ================================================================ small builders

function card(title, opts, ...body) {
  opts = opts || {};
  return h('section', { class: ['card', opts.class] },
    title && h('div', { class: 'card-head' }, h('h3', null, title), opts.sub && h('span', { class: 'sub' }, opts.sub),
      h('span', { class: 'spacer' }), opts.actions),
    opts.toolbar,
    h('div', { class: ['card-body', opts.flush && 'flush'] }, body));
}

// section is one block of a settings page: its name and what it does on one
// side, the controls on the other.
function section(title, opts, ...body) {
  opts = opts || {};
  return h('section', { class: 'fsec' },
    h('div', { class: 'fsec-side' }, h('h2', null, title), opts.sub && h('p', null, opts.sub), opts.actions),
    card(null, { flush: opts.flush }, body));
}

function table(cols, rows, empty = 'موردی یافت نشد') {
  if (!rows.length) return h('div', { class: 'empty' }, empty);
  return h('div', { class: 'table-wrap' }, h('table', { class: 'table' },
    h('thead', null, h('tr', null, cols.map(c => h('th', { scope: 'col', class: c.cls, 'aria-sort': c.sort && (c.sort === 'asc' ? 'ascending' : 'descending') }, c.label)))),
    h('tbody', null, rows)));
}

function field(label, input, hint, opts = {}) {
  return h('label', { class: ['field', opts.full && 'full'] }, h('span', null, label), input,
    hint && h('span', { class: 'hint' }, hint));
}

// segmented shows a few choices side by side: [value, label, icon?]. With an
// icon the label becomes the tooltip. count(value, n) puts a number on one.
function segmented(options, value, onchange, label) {
  const el = h('div', { class: 'seg', role: 'group', 'aria-label': label });
  const set = (v) => { for (const b of el.children) b.setAttribute('aria-pressed', String(b.dataset.v === v)); };
  for (const [v, l, ic] of options) {
    el.append(h('button', { type: 'button', 'data-v': v, title: ic && l, 'aria-label': ic && l, onclick: () => { set(v); onchange(v); } },
      ic ? icon(ic) : l, h('span', { class: 'n' })));
  }
  el.set = set;
  el.count = (v, n, hot) => {
    const b = [...el.children].find(x => x.dataset.v === v);
    if (!b) return;
    b.lastChild.textContent = n ? fmtNum(n) : '';
    b.lastChild.classList.toggle('hot', !!(hot && n));
  };
  set(value);
  return el;
}

// mirrorHead is the shared top of every page about one mirror.
function mirrorHead(m, active, ...actions) {
  const q = encodeURIComponent(m.id);
  const tab = (key, label, ic, href) => {
    const a = h('a', { href, 'aria-current': key === active ? 'page' : null }, icon(ic), label);
    if (key === active) requestAnimationFrame(() => a.scrollIntoView({ inline: 'center', block: 'nearest' })); // narrow screens
    return a;
  };
  return h('div', null,
    h('div', { class: 'page-head' },
      h('div', null, h('a', { class: 'crumb', href: '#/mirrors' }, 'میرورها', icon('back')),
        h('h1', null, h('span', { class: 'ltr' }, m.id)),
        h('p', { class: 'route' }, m.domains.map(d => h('span', { class: 'ltr' }, d)), icon('swap'), h('span', { class: 'ltr faint' }, m.origin))),
      h('span', { class: 'spacer' }), actions),
    h('nav', { class: 'tabs', 'aria-label': 'بخش‌های میرور' },
      tab('stats', 'آمار', 'bars', `#/mirrors/${q}/stats`),
      tab('edit', 'تنظیمات', 'sliders', `#/mirrors/${q}`),
      tab('nginx', 'پیکربندی nginx', 'code', `#/mirrors/${q}/nginx`),
      h('span', { class: 'cut', 'aria-hidden': 'true' }),
      tab('files', 'فایل‌ها', 'folder', `#/mirrors/${q}/files`),
      tab('', 'صف دانلود', 'download', `#/jobs?mirror=${q}`),
      tab('', 'درخواست‌ها', 'list', `#/requests?mirror=${q}`)));
}

function pager(total, offset, limit, onPage) {
  const from = total ? offset + 1 : 0;
  const to = Math.min(offset + limit, total);
  return h('div', { class: 'pager' },
    h('span', null, `${fmtNum(from)}–${fmtNum(to)} از ${fmtNum(total)}`),
    h('span', { class: 'spacer' }),
    btn('قبلی', { size: 'sm', disabled: offset <= 0, onclick: () => onPage(Math.max(0, offset - limit)) }),
    btn('بعدی', { size: 'sm', disabled: to >= total, onclick: () => onPage(offset + limit) }));
}

function mirrorSelect(value, onchange, allLabel) {
  const sel = h('select', { class: 'input sm', 'aria-label': 'میرور', value: value || '', onchange: () => onchange(sel.value) },
    allLabel && h('option', { value: '' }, allLabel),
    state.mirrors.map(m => h('option', { value: m.id, selected: m.id === value }, m.id)));
  return sel;
}

function progressBar(done, total) {
  const bar = h('i');
  const wrap = h('div', { class: ['progress', !(total > 0) && 'indet'], role: 'progressbar',
    'aria-valuemin': 0, 'aria-valuemax': 100 }, bar);
  if (total > 0) {
    const p = Math.min(100, (done / total) * 100);
    bar.style.transform = `scaleX(${(p / 100).toFixed(4)})`;
    wrap.setAttribute('aria-valuenow', p.toFixed(0));
  }
  return wrap;
}

function mirrorURL(m, path) {
  if (!m || !m.domains || !m.domains.length) return null;
  return (m.tls_cert ? 'https://' : 'http://') + m.domains[0] + path;
}

// ================================================================ live flow map

// flowMap draws origins on the right, this server's disk in the middle and
// users on the left. Ribbon widths follow bytes; pulse() sends one light along
// the road a real request took.
let flowSeq = 0;
function flowMap({ height = 330 } = {}) {
  const wrap = h('div', { class: 'flow' });
  const uid = 'flow' + (++flowSeq);
  const calm = matchMedia('(prefers-reduced-motion: reduce)');
  let data = null, width = 0, geo = null, key = '';

  const draw = () => {
    if (!data) return;
    const W = Math.floor(wrap.clientWidth - 2 * parseFloat(getComputedStyle(wrap).paddingLeft || 0));
    if (W < 200 || W === width) return;
    width = W;
    const small = W < 640;
    const plain = data.plain;
    const H = small ? 270 : height;
    const R = small ? 56 : 84, sw = small ? 9 : 12;
    const lab = plain ? 12 : small ? 86 : Math.min(230, W * 0.2);
    const cx = W / 2, cy = H / 2 + (plain ? 0 : 8);
    const lim = small ? 4 : 6;
    const origins = data.origins.slice(0, lim), users = data.users.slice(0, lim);
    const chars = Math.floor((lab - 14) / 7.4);
    const cut = (s) => s.length > chars ? s.slice(0, chars - 1) + '…' : s;
    const root = svg('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': data.label || 'جریان ترافیک' });
    const grad = (id, x1, x2, a, b) => svg('linearGradient', { id, gradientUnits: 'userSpaceOnUse', x1, x2, y1: 0, y2: 0 },
      svg('stop', { offset: 0, class: a }), svg('stop', { offset: 1, class: b }));
    root.append(svg('defs', null, grad(uid + 'i', W - lab, cx + R, 's-in-0', 's-in-1'), grad(uid + 'o', cx - R, lab, 's-out-0', 's-out-1')));
    const layer = svg('g');
    geo = { layer, in: new Map(), out: new Map(), H };

    const side = (list, dir) => {
      const n = list.length, x = dir > 0 ? W - lab : lab;
      const step = Math.min(plain ? 74 : 50, (H - 64) / Math.max(1, n));
      const fan = Math.min(20, 104 / Math.max(1, n)) * Math.PI / 180;
      const max = Math.max(1, ...list.map(d => d.value));
      list.forEach((d, i) => {
        const k = i - (n - 1) / 2;
        const y = cy + k * step;
        const ex = cx + dir * Math.cos(k * fan) * (R + sw / 2 + 5), ey = cy + Math.sin(k * fan) * (R + sw / 2 + 5);
        const mid = (x + ex) / 2;
        const p = dir > 0 ? `M${x},${y}C${mid},${y} ${mid},${ey} ${ex},${ey}` : `M${ex},${ey}C${mid},${ey} ${mid},${y} ${x},${y}`;
        root.append(svg('path', { class: 'rib', d: p, stroke: `url(#${uid}${dir > 0 ? 'i' : 'o'})`, 'stroke-width': (1.5 + 16 * d.value / max).toFixed(1) }));
        const node = svg('circle', { class: ['node', dir > 0 ? 'in' : 'out'], cx: x, cy: y, r: 5 });
        const g = svg(d.href ? 'a' : 'g', { href: d.href }, node);
        if (!plain) {
          const tx = x + dir * 14, anchor = dir > 0 ? 'start' : 'end';
          g.append(svg('text', { class: ['lbl', !d.fa && 'mono'], x: tx, y: y - (d.sub ? 3 : -4), 'text-anchor': anchor }, cut(d.label || d.id), svg('title', null, d.label || d.id)));
          if (d.sub) g.append(svg('text', { class: 'sub', x: tx, y: y + 13, 'text-anchor': anchor }, d.sub));
        }
        (dir > 0 ? geo.in : geo.out).set(d.id, { p, node, len: 0 });
        geo.nodes = (geo.nodes || []).concat(g);
      });
      if (!plain) root.append(svg('text', { class: 'cols', x: x + dir * 14, y: cy - (n - 1) / 2 * step - 28, 'text-anchor': dir > 0 ? 'start' : 'end' }, dir > 0 ? 'مبدأها' : 'کاربران اخیر'));
    };
    side(origins, 1);
    side(users, -1);
    root.append(layer);
    root.append(...(geo.nodes || []));

    // Ring: the share of traffic that did not need the origin.
    const share = data.share;
    root.append(svg('circle', { class: 'ring-bg', cx, cy, r: R, 'stroke-width': sw }));
    if (share !== null && share !== undefined) {
      const len = 2 * Math.PI * R, gap = share > 0 && share < 1 ? 4 : 0;
      const arc = (cls, from, part) => part > 0 && svg('circle', { class: cls, cx, cy, r: R, 'stroke-width': sw, transform: `rotate(${-90 + from * 360} ${cx} ${cy})`,
        'stroke-dasharray': `${Math.max(1.5, part * len - gap)} ${len}` });
      append(root, [arc('ring-hit', 0, share), arc('ring-miss', share, 1 - share)]);
    }
    if (plain) root.append(svg('g', { transform: `translate(${cx - 22} ${cy - 22}) scale(1.85)`, fill: 'none', stroke: 'currentColor', 'stroke-width': 1.2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }, svg('path', { d: ICONS.server })));
    else {
      root.append(svg('text', { class: 'big', x: cx, y: cy + (small ? 2 : 4), 'text-anchor': 'middle', 'font-size': small ? 22 : 34 }, share === null || share === undefined ? '—' : fmtPct(share)));
      root.append(svg('text', { class: 'sub', x: cx, y: cy + (small ? 20 : 28), 'text-anchor': 'middle' }, share === null || share === undefined ? 'بدون ترافیک' : 'از دیسک تحویل شد'));
    }
    replace(wrap, root);
  };

  const beam = (d, cls, delay, ms) => {
    const p = svg('path', { class: ['beam', cls], d, pathLength: 100 });
    geo.layer.append(p);
    const an = p.animate([{ strokeDashoffset: 14 }, { strokeDashoffset: -102 }], { duration: ms, delay, easing: 'cubic-bezier(.45,.05,.35,1)', fill: 'both' });
    an.onfinish = () => p.remove();
  };

  wrap.set = (next) => {
    const k = JSON.stringify(next);
    if (k === key) return;
    key = k; data = next; width = 0;
    draw();
  };
  wrap.pulse = ({ origin, user, hit, err, delay = 0 }) => {
    if (!geo || calm.matches || geo.layer.childElementCount > 40) return;
    const from = geo.in.get(origin) || geo.in.get('other'), to = geo.out.get(user);
    const cls = err ? 'err' : hit ? 'hit' : 'miss';
    if (!hit && from) beam(from.p, cls, delay, 800);
    if (to) beam(to.p, cls, delay + (!hit && from ? 620 : 0), 900);
  };
  const ro = new ResizeObserver(() => draw());
  ro.observe(wrap);
  wrap.dispose = () => ro.disconnect();
  return wrap;
}

// ================================================================ chart

// smoothPath is a monotone cubic through the points: it never overshoots, so
// a quiet day next to a busy one is not drawn below zero.
function smoothPath(pts) {
  const n = pts.length;
  if (!n) return '';
  if (n === 1) return `M${pts[0][0]},${pts[0][1]}`;
  const dx = [], m = [], t = [];
  for (let i = 0; i < n - 1; i++) { dx[i] = pts[i + 1][0] - pts[i][0]; m[i] = (pts[i + 1][1] - pts[i][1]) / dx[i]; }
  t[0] = m[0]; t[n - 1] = m[n - 2];
  for (let i = 1; i < n - 1; i++) t[i] = m[i - 1] * m[i] <= 0 ? 0 : 2 * m[i - 1] * m[i] / (m[i - 1] + m[i]);
  let d = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
  for (let i = 0; i < n - 1; i++) {
    const w = dx[i] / 3;
    d += `C${(pts[i][0] + w).toFixed(1)},${(pts[i][1] + t[i] * w).toFixed(1)} ${(pts[i + 1][0] - w).toFixed(1)},${(pts[i + 1][1] - t[i + 1] * w).toFixed(1)} ${pts[i + 1][0].toFixed(1)},${pts[i + 1][1].toFixed(1)}`;
  }
  return d;
}

function fadeGradient(id, cls, y1, y2, from = 0.42, to = 0.03) {
  return svg('linearGradient', { id, gradientUnits: 'userSpaceOnUse', x1: 0, x2: 0, y1, y2 },
    svg('stop', { offset: 0, class: cls, 'stop-opacity': from }), svg('stop', { offset: 1, class: cls, 'stop-opacity': to }));
}

// Mirrored daily areas on one scale: above the line what this server
// delivered from disk, below it what had to come from the origin.
let chartSeq = 0;
function trafficChart(days) {
  const wrap = h('div', { class: 'chart' });
  const tip = h('div', { class: 'tooltip hidden', role: 'status' });
  const uid = 'chart' + (++chartSeq);
  let width = 0;

  const draw = () => {
    const W = Math.max(280, Math.floor(wrap.clientWidth || 600));
    if (W === width) return;
    width = W;
    const H = 300, ml = 66, mr = 14, mt = 14, mb = 30;
    const pw = W - ml - mr, ph = H - mt - mb;
    const maxA = Math.max(...days.map(d => d.a), 0), maxB = Math.max(...days.map(d => d.b), 0);
    const { ticks, unit } = niceBytesScale(maxA + maxB);
    const step = ticks[1];
    const up = Math.max(1, Math.ceil(maxA / step)), down = maxB > 0 ? Math.ceil(maxB / step) : 0;
    const per = ph / (up + down);
    const zero = mt + up * per;
    const y = v => zero - (v / step) * per;
    const x = i => ml + (days.length > 1 ? pw * i / (days.length - 1) : pw / 2);
    const root = svg('svg', { viewBox: `0 0 ${W} ${H}`, width: W, height: H, role: 'img', tabindex: 0,
      'aria-label': 'نمودار ترافیک روزانه: بالا تحویل از دیسک، پایین دریافت از مبدأ. با کلیدهای چپ و راست روزها را ببینید' });
    root.append(svg('defs', null, fadeGradient(uid + 'a', 'g1', mt, zero), fadeGradient(uid + 'b', 'g2', H - mb, zero)));

    const axis = svg('g', { class: 'axis' });
    for (let k = -down; k <= up; k++) {
      const yy = zero - k * per;
      root.append(svg('line', { class: k ? 'gridline' : 'baseline', x1: ml, x2: W - mr, y1: yy, y2: yy }));
      axis.append(svg('text', { x: ml - 10, y: yy + 4, 'text-anchor': 'end' }, k ? fmtTick(Math.abs(k) * step, unit) : '0'));
    }
    const every = Math.max(1, Math.ceil(days.length * 58 / pw));
    days.forEach((d, i) => {
      if ((days.length - 1 - i) % every) return;
      axis.append(svg('text', { class: 'day', x: x(i), y: H - 8, 'text-anchor': i === days.length - 1 ? 'end' : 'middle' }, shortDay(d.day)));
    });
    root.append(axis);

    const area = (cls, id, vals) => {
      const line = smoothPath(vals.map((v, i) => [x(i), y(v)]));
      root.append(svg('path', { d: `${line}L${x(days.length - 1)},${zero}L${x(0)},${zero}Z`, fill: `url(#${id})` }));
      root.append(svg('path', { class: ['line', cls], d: line }));
    };
    area('s1', uid + 'a', days.map(d => d.a));
    if (maxB > 0) area('s2', uid + 'b', days.map(d => -d.b));

    const cross = svg('line', { class: 'cross', y1: mt, y2: H - mb });
    const p1 = svg('circle', { class: 'pt s1', r: 5 }), p2 = svg('circle', { class: 'pt s2', r: 5 });
    root.append(cross, p1, p2);
    let at = -1;
    const show = (i) => {
      i = Math.max(0, Math.min(days.length - 1, i));
      if (i === at) return;
      at = i;
      const d = days[i];
      cross.setAttribute('x1', x(i)); cross.setAttribute('x2', x(i));
      p1.setAttribute('cx', x(i)); p1.setAttribute('cy', y(d.a));
      p2.setAttribute('cx', x(i)); p2.setAttribute('cy', y(-d.b));
      for (const e of [cross, p1]) e.classList.add('on');
      p2.classList.toggle('on', d.b > 0);
      replace(tip, h('div', { class: 't-title' }, longDay(d.day)),
        h('div', { class: 't-row' }, dot(true), 'از دیسک', h('b', null, fmtBytes(d.a))),
        h('div', { class: 't-row' }, dot(false), 'از مبدأ', h('b', null, fmtBytes(d.b))),
        h('div', { class: 't-row faint' }, `${fmtNum(d.hits + d.misses)} درخواست`, h('b', null, d.a + d.b ? fmtPct(d.a / (d.a + d.b)) + ' از دیسک' : '')));
      tip.classList.remove('hidden');
      const tw = tip.offsetWidth;
      let left = x(i) + 16;
      if (left + tw > W) left = x(i) - 16 - tw;
      tip.style.left = Math.max(0, left) + 'px';
      tip.style.top = mt + 'px';
    };
    const hide = () => { at = -1; for (const e of [cross, p1, p2]) e.classList.remove('on'); tip.classList.add('hidden'); };
    root.addEventListener('pointermove', (e) => {
      const px = (e.clientX - root.getBoundingClientRect().left) * W / root.getBoundingClientRect().width;
      show(Math.round((px - ml) / pw * (days.length - 1)));
    });
    root.addEventListener('pointerleave', hide);
    root.addEventListener('blur', hide);
    root.addEventListener('focus', () => { if (root.matches(':focus-visible')) show(days.length - 1); });
    root.addEventListener('keydown', (e) => {
      const move = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      if (move) { e.preventDefault(); show(at < 0 ? days.length - 1 : at + move); }
    });
    replace(wrap, root, tip);
  };

  const ro = new ResizeObserver(() => draw());
  ro.observe(wrap);
  wrap.dispose = () => ro.disconnect();
  return wrap;
}

// dayBars is the small trend of one mirror in the list: a bar per day, the part
// served from disk below, what came from the origin on top of it.
function dayBars(days) {
  const H = 28, W = 5, GAP = 2, max = Math.max(...days.map(d => d.a + d.b));
  const px = (v) => v > 0 ? Math.max(1, v / max * H) : 0;
  return svg('svg', { class: 'mbars', width: days.length * (W + GAP) - GAP, height: H, 'aria-hidden': 'true' }, days.map((d, i) => {
    const x = i * (W + GAP), a = px(d.a), b = Math.min(px(d.b), H - a);
    return [!a && !b && svg('rect', { class: 'z', x, y: H - 1, width: W, height: 1 }),
      a > 0 && svg('rect', { class: 'a', x, y: H - a, width: W, height: a }),
      b > 0 && svg('rect', { class: 'b', x, y: H - a - b, width: W, height: b })];
  }));
}

function niceBytesScale(maxVal) {
  if (!(maxVal > 0)) return { max: 1024 * 1024, ticks: [0, 256 * 1024, 512 * 1024, 768 * 1024, 1024 * 1024], unit: 1024 };
  let unit = 1;
  while (maxVal / unit >= 1024 && unit < 1024 ** 5) unit *= 1024;
  const v = maxVal / unit;
  const raw = v / 4;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map(s => s * mag).find(s => s >= raw);
  const top = Math.ceil(v / step) * step;
  const ticks = [];
  for (let t = 0; t <= top + step / 2; t += step) ticks.push(t * unit);
  return { max: top * unit, ticks, unit };
}

function fmtTick(v, unit) {
  const names = { 1: 'B', 1024: 'KiB', [1024 ** 2]: 'MiB', [1024 ** 3]: 'GiB', [1024 ** 4]: 'TiB', [1024 ** 5]: 'PiB' };
  const n = v / unit;
  return (Number.isInteger(n) ? n : n.toFixed(1)) + ' ' + names[unit];
}

function dayDate(day) { const [y, m, d] = day.split('-').map(Number); return new Date(y, m - 1, d); }
function shortDay(day) { return dayDate(day).toLocaleDateString(LOC, { day: 'numeric', month: 'short' }); }
function longDay(day) { return dayDate(day).toLocaleDateString(LOC, { weekday: 'long', day: 'numeric', month: 'long' }); }
function isoDay(d) { return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; }

function dailySeries(rows, n) {
  const by = {};
  let last = isoDay(new Date());
  for (const r of rows) {
    const d = by[r.day] || (by[r.day] = { day: r.day, a: 0, b: 0, hits: 0, misses: 0 });
    d.a += r.hit_bytes; d.b += r.miss_bytes; d.hits += r.hits; d.misses += r.misses;
    if (r.day > last) last = r.day;
  }
  const out = [];
  const end = dayDate(last);
  for (let i = n - 1; i >= 0; i--) {
    const d = new Date(end); d.setDate(end.getDate() - i);
    const k = isoDay(d);
    out.push(by[k] || { day: k, a: 0, b: 0, hits: 0, misses: 0 });
  }
  return out;
}

// ================================================================ dashboard

async function pageDashboard(ctx) {
  ctx.title('داشبورد');
  await loadMirrors();
  if (!ctx.alive) return;
  const kpiBox = h('div', { class: 'kpis' });
  const flow = flowMap();
  ctx.onDispose(flow.dispose);
  const trafficBox = trafficCard(ctx, 'ترافیک 14 روز اخیر');
  const activeBody = h('div');
  const diskBody = h('div');
  const failBody = h('div');
  const feed = h('ul', { class: 'feed' });
  const feedEmpty = h('div', { class: 'empty' }, 'هنوز درخواستی ثبت نشده است');
  const banner = h('div', { class: 'hidden' });
  const status = h('p');
  let diskAll = false;
  let lastDays = [];
  let range = localStorage.getItem('lm_range') === 'today' ? 'today' : '14';

  const rangeSeg = segmented([['today', 'امروز'], ['14', '14 روز']], range, (v) => {
    range = v;
    localStorage.setItem('lm_range', v);
    renderFlow();
    renderKPIs();
  }, 'بازهٔ آمار');

  replace(ctx.el,
    banner,
    h('section', { class: 'hero on-dark' },
      h('div', { class: 'hero-head' }, h('div', null, h('h1', null, 'داشبورد'), status), h('span', { class: 'spacer' }), rangeSeg),
      flow, kpiBox),
    h('div', { class: 'grid grid-main' },
      h('div', { class: 'stack' }, trafficBox, card('درخواست‌های زنده', { class: 'feed-card', flush: true, actions: h('a', { href: '#/requests', class: 'btn sm ghost' }, 'لاگ کامل') }, feed, feedEmpty)),
      h('div', { class: 'stack' }, card('فضای دیسک', {}, diskBody),
        card('دانلود از مبدأ', { flush: true, actions: h('a', { href: '#/jobs', class: 'btn sm ghost' }, 'صف') }, activeBody),
        card('دانلودهای ناموفق', { flush: true, actions: h('a', { href: '#/jobs?status=failed', class: 'btn sm ghost' }, 'همه') }, failBody))),
    h('div', { class: 'stack' }, healthCard(ctx, true)));

  const loadBanner = () => GET('/alerts?status=firing&limit=5').then(s => ctx.alive && renderBanner(s)).catch(() => {});
  const renderBanner = (s) => {
    if (!s || !s.firing) { banner.className = 'hidden'; clear(banner); return; }
    const worst = s.alerts.some(a => a.severity === 'critical') ? 'bad' : s.alerts.some(a => a.severity === 'warning') ? 'warn' : '';
    banner.className = ['alert', 'banner', worst].filter(Boolean).join(' ');
    replace(banner, icon('bell'),
      h('div', { class: 'grow' }, h('b', null, `${fmtNum(s.firing)} هشدار فعال`),
        h('div', { class: 'small' }, s.alerts.slice(0, 3).map(a => bidiText(a.title)).join(' · '), s.firing > 3 ? ' · …' : '')),
      h('a', { href: '#/alerts', class: 'btn sm' }, 'مشاهده'));
  };

  let live = null, stats = null, disk = [], traffic = [];
  const span = () => range === 'today' ? lastDays.slice(-1) : lastDays;

  const renderKPIs = () => {
    const sum = (k) => span().reduce((n, d) => n + d[k], 0);
    let files = 0, filesBytes = 0;
    for (const s of Object.values((stats && stats.mirrors) || {})) { files += s.files; filesBytes += s.files_bytes; }
    const jobs = (live && live.jobs) || {};
    const c = (live && live.counters) || {};
    replace(kpiBox,
      kpi('تحویل به کاربران', fmtBytes(sum('a') + sum('b')), `${fmtNum(sum('hits') + sum('misses'))} درخواست`),
      kpi('سهم درخواست‌های لوکال', fmtPct(sum('hits') / Math.max(1, sum('hits') + sum('misses'))), srcPair(sum('hits'), sum('misses'))),
      kpi('فایل‌های ذخیره‌شده', fmtBytes(filesBytes), `${fmtNum(files)} فایل در ${fmtNum(state.mirrors.length)} میرور`),
      freeKPI(fsGroups(disk)),
      kpi('در حال دانلود', fmtNum(live ? live.active.length : 0), [`${fmtNum(jobs.queued || 0)} در صف · `,
        jobs.failed ? h('a', { href: '#/jobs?status=failed' }, `${fmtNum(jobs.failed)} ناموفق`) : 'بدون خطا']));
    if (live) replace(status, `${fmtSeconds(live.uptime_seconds, 1)} از آخرین راه‌اندازی · ${fmtNum(c.completed || 0)} فایل از مبدأ دریافت شد`);
  };

  // ---- flow map: mirrors by bytes fetched from their origin, users by what
  // they received lately. A user keeps the same place while they are active.
  const recent = []; // last requests, newest first
  let slots = [], logOff = false;
  const renderFlow = () => {
    const first = (span()[0] || { day: '' }).day;
    const per = new Map(state.mirrors.map(m => [m.id, 0]));
    for (const r of traffic) if (r.day >= first) per.set(r.mirror_id, (per.get(r.mirror_id) || 0) + r.miss_bytes);
    const sorted = [...per].sort((a, b) => b[1] - a[1]);
    const LIM = 6;
    const top = sorted.length > LIM ? sorted.slice(0, LIM - 1) : sorted;
    const origins = top.map(([id, v]) => ({ id, value: v, sub: v ? fmtBytes(v) : 'بدون دریافت', href: '#/mirrors/' + encodeURIComponent(id) + '/stats' }));
    if (sorted.length > LIM) {
      const rest = sorted.slice(LIM - 1), v = rest.reduce((n, x) => n + x[1], 0);
      origins.push({ id: 'other', fa: true, label: `\u2067${fmtNum(rest.length)} میرور دیگر\u2069`, value: v, sub: fmtBytes(v) });
    }
    const ips = new Map();
    for (const e of recent) {
      const u = ips.get(e.ip) || { bytes: 0, n: 0 };
      u.bytes += e.bytes; u.n++;
      ips.set(e.ip, u);
    }
    const best = [...ips.keys()].slice(0, LIM); // most recently seen
    slots = slots.filter(ip => best.includes(ip));
    for (const ip of best) if (!slots.includes(ip)) slots.push(ip);
    const users = slots.map(ip => ({ id: ip, value: ips.get(ip).bytes, sub: fmtBytes(ips.get(ip).bytes), href: '#/requests' + qs({ ip }) }));
    if (!users.length) users.push({ id: '', fa: true, label: 'کاربران', value: 1, sub: logOff ? 'لاگ درخواست خاموش است' : 'منتظر درخواست' });
    const a = span().reduce((n, d) => n + d.a, 0), t = a + span().reduce((n, d) => n + d.b, 0);
    flow.set({ origins, users, share: t ? a / t : null,
      label: `سهم دیسک ${t ? fmtPct(a / t) : 'نامشخص'}؛ ${fmtNum(origins.length)} مبدأ و ${fmtNum(users.length)} کاربر اخیر` });
  };

  const FEED = 40; // more than fits: the card clips them
  const feedRow = (e, isNew) => h('li', { class: isNew && 'new' },
    h('span', { class: ['dot', e.status >= 400 ? 'err' : e.hit && 'hit'] }),
    h('span', { class: ['from', e.hit && 'hit'] }, e.hit ? 'لوکال' : 'مبدأ'),
    h('span', { class: 'p', title: `${e.mirror_id} ${e.path}` }, e.path),
    h('span', { class: 'i' }, e.ip),
    e.status >= 400 ? h('span', { class: 's e' }, e.status) : h('span', { class: 's' }, fmtBytes(e.bytes)));
  let cursor = null;
  const requests = ctx.poll(async () => {
    if (logOff) return;
    let d;
    try {
      d = await GET('/requests' + qs(cursor === null ? { limit: 100 } : { limit: 100, after: String(cursor) }));
    } catch (e) {
      if (/request log is disabled/.test(e.message)) { logOff = true; feedEmpty.textContent = 'لاگ درخواست‌ها در تنظیمات سرویس خاموش است'; renderFlow(); return; }
      throw e;
    }
    if (!ctx.alive) return;
    const first = cursor === null;
    cursor = d.cursor;
    if (!d.entries.length && !first) return;
    recent.unshift(...d.entries);
    recent.length = Math.min(recent.length, 200);
    feed.prepend(...d.entries.slice(0, FEED).map(e => feedRow(e, !first)));
    while (feed.children.length > FEED) feed.lastElementChild.remove();
    feedEmpty.classList.toggle('hidden', !!feed.children.length);
    renderFlow();
    if (!first) d.entries.slice(0, 14).reverse().forEach((e, i) => flow.pulse({ origin: e.mirror_id, user: e.ip, hit: e.hit, err: e.status >= 400, delay: i * 130 }));
  }, 2000);

  // Active downloads: rows are updated in place so buttons stay clickable.
  const rows = new Map();
  let activeList = null;
  const renderActive = () => {
    const list = (live && live.active) || [];
    if (!list.length) {
      if (activeList || !activeBody.firstChild) replace(activeBody, h('div', { class: 'empty slim' }, 'دانلودی در جریان نیست'));
      rows.clear();
      activeList = null;
      return;
    }
    if (!activeList) replace(activeBody, activeList = h('ul', { class: 'items tight' }));
    const seen = new Set();
    for (const j of list) {
      seen.add(j.job_id);
      let r = rows.get(j.job_id);
      if (!r) {
        r = {};
        r.el = h('li', { class: 'item' },
          h('div', null, h('div', { class: 'path' }, j.path), r.prog = h('div'), r.meta = h('div', { class: 'meta' })),
          h('div', { class: 'acts' }, btn('', { icon: 'x', size: 'sm', kind: 'ghost', title: 'لغو دانلود', onclick: (e) =>
            busy(e.currentTarget, async () => {
              try { await POST(`/jobs/${j.job_id}/cancel`); toast('دانلود لغو شد'); poller.now(); } catch (err) { showError(err); }
            }) })));
        rows.set(j.job_id, r);
        activeList.append(r.el);
      }
      const bar = progressBar(j.bytes_done, j.bytes_total);
      bar.classList.add('dl');
      replace(r.prog, bar);
      replace(r.meta, h('span', { class: 'mono' }, j.mirror_id),
        h('span', null, fmtBytes(j.bytes_done), j.bytes_total > 0 && [' از ', fmtBytes(j.bytes_total)]),
        j.speed_bps > 0 && h('span', null, fmtRate(j.speed_bps)),
        j.bytes_total > 0 && j.speed_bps > 0 && h('span', null, fmtSeconds((j.bytes_total - j.bytes_done) / j.speed_bps, 1), ' مانده'));
    }
    for (const [id, r] of rows) if (!seen.has(id)) { r.el.remove(); rows.delete(id); }
  };

  const renderDisk = () => {
    if (!disk.length) { replace(diskBody, h('div', { class: 'empty' }, 'میروری تعریف نشده است')); return; }
    const groups = fsGroups(disk);
    replace(diskBody, groups.map(g => fsBlock(g, groups.length > 1, diskAll, () => { diskAll = !diskAll; renderDisk(); })));
  };

  const poller = ctx.poll(async () => {
    live = await GET('/live');
    if (!ctx.alive) return;
    updateFailedBadge(live.jobs && live.jobs.failed);
    if (live.alerts_firing !== state.alerts) {
      updateAlertBadge(live.alerts_firing);
      loadBanner();
    }
    renderActive();
    renderKPIs();
  }, 1500);

  const slow = ctx.poll(async () => {
    const [t, s, d, f] = await Promise.all([GET('/traffic?days=14'), GET('/stats'), GET('/disk'), GET('/jobs?status=failed&limit=100')]);
    if (!ctx.alive) return;
    traffic = t; stats = s; disk = d;
    lastDays = dailySeries(traffic, 14);
    trafficBox.set(lastDays);
    renderDisk();
    replace(failBody, failGroups(f.jobs || [], () => slow.now()));
    renderFlow();
    renderKPIs();
    loadBanner();
  }, 20000);
}

// failGroups folds failed downloads with the same cause into one row, so a
// hundred copies of one 401 do not hide the single timeout next to them.
function failGroups(jobs, onRetry, max = 4) {
  if (!jobs.length) return h('div', { class: 'empty slim' }, 'دانلود ناموفقی نیست');
  const by = new Map();
  for (const j of jobs) {
    const cause = (j.last_error || '').replace(/https?:\/\/\S+/g, '').replace(/"[^"]*"/g, '').replace(/\/\S+/g, '').replace(/\s+/g, ' ').trim();
    const key = j.mirror_id + '|' + (j.http_status || cause);
    const g = by.get(key);
    if (g) g.push(j); else by.set(key, [j]);
  }
  const groups = [...by.values()];
  return h('ul', { class: 'items tight' }, groups.slice(0, max).map(g => {
    const j = g[0], many = g.length > 1;
    return h('li', { class: 'item' },
      h('div', null, h('div', { class: 'path' }, j.path),
        h('div', { class: 'meta' }, h('span', { class: 'mono' }, j.mirror_id), many && h('b', null, `و ${fmtNum(g.length - 1)} مورد مشابه`), timeEl(j.updated_at))),
      h('div', { class: 'acts' }, many
        ? h('a', { class: 'btn sm ghost', href: '#/jobs' + qs({ status: 'failed', mirror: j.mirror_id }) }, 'مشاهده')
        : btn('', { icon: 'refresh', size: 'sm', kind: 'ghost', title: 'تلاش دوباره', onclick: (e) => busy(e.currentTarget, async () => {
          try { await POST(`/jobs/${j.id}/retry`); toast('دوباره در صف قرار گرفت'); onRetry(); } catch (err) { showError(err); }
        }) })),
      j.last_error && h('span', { class: 'err-text' }, j.last_error));
  }));
}

// Mirrors usually share a filesystem: group them, so its numbers appear once.
function fsGroups(disk) {
  const by = new Map();
  for (const d of disk || []) {
    const key = d.fs_total > 0 ? (d.fs_dev || `${d.fs_total}:${d.fs_free}`) : 'unknown';
    let g = by.get(key);
    if (!g) by.set(key, g = { total: d.fs_total, free: d.fs_free, reserve: d.fs_reserve, mirrors: [], mine: 0 });
    g.mirrors.push(d);
    g.mine += d.used_bytes;
  }
  const out = [...by.values()];
  for (const g of out) {
    g.mirrors.sort((a, b) => b.used_bytes - a.used_bytes);
    g.room = g.free - g.reserve; // what downloads may still use
    g.state = !(g.total > 0) ? '' : g.room <= 0 ? 'bad' : g.free < 2 * g.reserve ? 'warn' : '';
  }
  return out.sort((a, b) => a.room - b.room); // tightest first
}

// Downloads stop when free space reaches the reserve, so that is the line
// that matters, not how full the disk looks.
function fsStatus(g) {
  if (g.state === 'bad') return h('span', { class: 'badge bad' }, 'دانلود متوقف: به حد رزرو رسیده');
  if (g.state === 'warn') return h('span', { class: 'badge warn' }, 'نزدیک حد رزرو');
  return null;
}

function freeKPI(groups) {
  const g = groups.find(x => x.total > 0);
  if (!g) return kpi('فضای آزاد', '—', 'اطلاعات دیسک در دسترس نیست');
  return kpi('فضای آزاد', fmtBytes(g.free), fsStatus(g) || ['از ', fmtBytes(g.total)]);
}

// fsBlock draws one filesystem as 100 cells, one per percent: the mirrors,
// other data, room left, and the reserve that stops downloads.
function fsBlock(g, labelled, showAll, toggle) {
  const TOP = 5;
  const rows = showAll ? g.mirrors : g.mirrors.slice(0, TOP);
  const rest = g.mirrors.slice(rows.length);
  const max = Math.max(1, ...g.mirrors.map(d => d.quota_bytes > 0 ? 0 : d.used_bytes));
  const cells = [];
  const grid = h('div', { class: 'cells' });
  const focus = (id) => {
    const mine = id ? cells.filter(c => c.id === id) : [];
    grid.classList.toggle('focus', mine.length > 0);
    for (const c of cells) c.el.classList.toggle('me-on', c.id === id);
  };
  const rank = h('div', { class: 'rank' }, rows.map(d => {
    const quota = d.quota_bytes > 0;
    const frac = quota ? d.used_bytes / d.quota_bytes : d.used_bytes / max;
    const bar = progressBar(Math.min(1, frac), 1);
    if (quota) { bar.classList.toggle('warn', frac >= 0.85 && frac < 0.95); bar.classList.toggle('bad', frac >= 0.95); }
    return h('div', { class: 'rank-row', onmouseenter: () => focus(d.mirror_id), onmouseleave: () => focus(null) },
      h('a', { href: '#/mirrors/' + encodeURIComponent(d.mirror_id) + '/stats', title: d.root }, d.mirror_id),
      bar,
      h('span', { class: 'val' }, fmtBytes(d.used_bytes), quota && [' از ', fmtBytes(d.quota_bytes)]));
  }),
  g.mirrors.length > TOP && h('div', { class: 'rank-more' },
    rest.length ? [`${fmtNum(rest.length)} میرور دیگر · `, fmtBytes(rest.reduce((n, d) => n + d.used_bytes, 0))] : null,
    h('span', { class: 'spacer' }),
    btn(showAll ? 'فقط بزرگ‌ترین‌ها' : 'نمایش همه', { size: 'sm', kind: 'ghost', onclick: toggle })));
  if (!(g.total > 0)) return h('div', { class: 'fs' }, h('div', { class: 'faint' }, 'اطلاعات فایل‌سیستم در دسترس نیست'), rank);

  const used = g.total - g.free, other = Math.max(0, used - g.mine), reserve = Math.min(g.free, g.reserve);
  const parts = [...g.mirrors.map(d => ['c-m', d.used_bytes, d.mirror_id]), ['c-o', other, 'سایر داده‌ها'],
    ['c-f', Math.max(0, g.room), 'آزاد'], ['c-r', reserve, 'رزرو']];
  let end = 0, k = 0;
  const bounds = parts.map(p => end += p[1] / g.total * 100);
  for (let i = 0; i < 100; i++) {
    while (k < parts.length - 1 && i + 0.5 > bounds[k]) k++;
    const [cls, bytes, id] = parts[k];
    const el = h('i', { class: cls, title: `${id}: ${fmtBytes(bytes)}` });
    cells.push({ el, id });
  }
  // Something stored but under half a percent still shows as one cell.
  if (g.mine > 0 && !cells.some(c => c.el.className === 'c-m')) { cells[0].el.className = 'c-m'; cells[0].id = g.mirrors[0].mirror_id; cells[0].el.title = `${cells[0].id}: ${fmtBytes(g.mine)}`; }
  append(grid, cells.map(c => c.el));
  grid.setAttribute('role', 'img');
  grid.setAttribute('aria-label', `${fmtPct(used / g.total)} از دیسک پر است؛ هر خانه یک درصد`);
  const key = (cls, label, v) => h('div', null, h('span', { class: ['key', cls] }), label, h('b', null, fmtBytes(v)));
  return h('div', { class: 'fs' },
    h('div', { class: 'fs-head' },
      h('span', { class: 'figure' }, fmtBytes(g.free)), h('span', { class: 'cap' }, 'آزاد از ', fmtBytes(g.total)),
      h('span', { class: 'spacer' }), fsStatus(g)),
    labelled && h('div', { class: 'faint small ltr mono' }, g.mirrors[0].root),
    grid,
    h('div', { class: 'fs-legend' }, key('c-m', 'میرورها', g.mine), key('c-o', 'سایر داده‌ها', other),
      key('c-f', 'قابل استفاده', Math.max(0, g.room)), key('c-r', 'رزرو', g.reserve)),
    rank);
}

function diskMeter(d) {
  const quota = d.quota_bytes > 0;
  const frac = quota ? d.used_bytes / d.quota_bytes : (d.fs_total ? (d.fs_total - d.fs_free) / d.fs_total : 0);
  const bar = progressBar(frac, 1);
  bar.classList.toggle('warn', frac >= 0.85 && frac < 0.95);
  bar.classList.toggle('bad', frac >= 0.95);
  return h('div', { class: 'meter' },
    h('div', null, h('div', { class: 'figure' }, fmtBytes(d.used_bytes)),
      h('div', { class: 'muted small' }, quota ? ['از سهمیهٔ ', fmtBytes(d.quota_bytes)] : 'مصرف این میرور · بدون سهمیه')),
    bar,
    h('div', { class: 'sub' }, quota ? 'نوار: سهمیهٔ مصرف‌شده' : 'نوار: پر بودن کل دیسک'),
    h('dl', { class: 'kv' },
      h('dt', null, 'آزاد روی دیسک'), h('dd', null, fmtBytes(d.fs_free), ' از ', fmtBytes(d.fs_total)),
      h('dt', null, 'حداقل رزرو'), h('dd', null, fmtBytes(d.fs_reserve))));
}

// Traffic chart card with a chart/table toggle; set(days) redraws it.
function trafficCard(ctx, title) {
  const body = h('div');
  const summary = h('div', { class: 'chart-summary' });
  let showTable = false, days = [], chart = null;
  const renderSummary = () => {
    const hitB = days.reduce((n, d) => n + d.a, 0), tot = hitB + days.reduce((n, d) => n + d.b, 0);
    replace(summary,
      h('div', null,
        h('div', { class: 'figure' }, tot ? fmtPct(hitB / tot) : '—'),
        h('div', { class: 'cap' }, 'از ', h('b', null, fmtBytes(tot)), ' از دیسک تحویل شد')),
      h('div', { class: 'legend' },
        h('span', null, dot(true), 'تحویل از دیسک ', h('b', null, fmtBytes(hitB))),
        h('span', null, dot(false), 'دریافت از مبدأ ', h('b', null, fmtBytes(tot - hitB)))));
  };
  const tableBtn = btn('نمایش جدول', { size: 'sm', kind: 'ghost', icon: 'table', onclick: () => {
    showTable = !showTable;
    tableBtn.lastChild.textContent = showTable ? 'نمایش نمودار' : 'نمایش جدول';
    render();
  } });
  const render = () => {
    if (chart) chart.dispose();
    chart = null;
    renderSummary();
    if (showTable) {
      replace(body, summary, table(
        [{ label: 'روز' }, { label: 'از دیسک', cls: 'num' }, { label: 'درخواست', cls: 'num' }, { label: 'از مبدأ', cls: 'num' }, { label: 'درخواست', cls: 'num' }],
        days.slice().reverse().map(d => h('tr', null, h('td', null, longDay(d.day)),
          h('td', { class: 'num' }, fmtBytes(d.a)), h('td', { class: 'num' }, fmtNum(d.hits)),
          h('td', { class: 'num' }, fmtBytes(d.b)), h('td', { class: 'num' }, fmtNum(d.misses))))));
      return;
    }
    chart = trafficChart(days);
    replace(body, summary,
      chart, days.every(d => !d.a && !d.b) && h('p', { class: 'faint small' }, 'در این بازه ترافیکی ثبت نشده است'));
  };
  ctx.onDispose(() => chart && chart.dispose());
  const el = card(title, { actions: tableBtn }, body);
  el.set = (next) => {
    if (JSON.stringify(next) === JSON.stringify(days)) return;
    days = next;
    render();
  };
  return el;
}

// ================================================================ mirror statistics

const STAT_PERIODS = [[7, '7 روز'], [14, '14 روز'], [30, '30 روز'], [90, '90 روز']];

async function pageMirrorStats(ctx) {
  await loadMirrors();
  const id = ctx.params[0];
  const m = state.mirrors.find(x => x.id === id);
  if (!m) { replace(ctx.el, h('div', { class: 'alert bad' }, 'میروری با این شناسه وجود ندارد')); return; }
  ctx.title('آمار ' + m.id);
  const n = STAT_PERIODS.some(([d]) => d === Number(ctx.query.get('days'))) ? Number(ctx.query.get('days')) : 14;
  const q = encodeURIComponent(m.id);

  const pick = mirrorSelect(m.id, (v) => go('/mirrors/' + encodeURIComponent(v) + '/stats', { days: n }));
  const period = segmented(STAT_PERIODS.map(([d, l]) => [String(d), l]), String(n), (v) => go('/mirrors/' + q + '/stats', { days: v }), 'بازهٔ زمانی');
  const kpiBox = h('div', { class: 'kpis' });
  const traffic = trafficCard(ctx, `ترافیک ${STAT_PERIODS.find(([d]) => d === n)[1]} اخیر`);
  const diskBody = h('div');
  const activeBody = h('div');
  const topBody = h('div');
  const recentBody = h('div');
  const failBody = h('div');

  replace(ctx.el,
    mirrorHead(m, 'stats', state.mirrors.length > 1 && pick, period),
    kpiBox,
    h('div', { class: 'grid grid-main' }, traffic,
      h('div', { class: 'stack' }, card('فضای دیسک', {}, diskBody), card('دانلود از مبدأ', { flush: true }, activeBody))),
    h('div', { class: 'grid grid-2' },
      card('پربازدیدترین فایل‌ها', { flush: true, actions: h('a', { href: `#/mirrors/${q}/files?view=all&sort=hits`, class: 'btn sm ghost' }, 'همه') }, topBody),
      card('آخرین فایل‌های ذخیره‌شده', { flush: true, actions: h('a', { href: `#/mirrors/${q}/files?view=all&sort=recent`, class: 'btn sm ghost' }, 'همه') }, recentBody)),
    h('div', { class: 'stack' },
      card('دانلودهای ناموفق', { flush: true, actions: h('a', { href: '#/jobs?status=failed&mirror=' + q, class: 'btn sm ghost' }, 'همه') }, failBody)));

  let days = [], st = null, active = [];
  const renderKPIs = () => {
    const sum = (k) => days.reduce((s, d) => s + d[k], 0);
    const hitB = sum('a'), missB = sum('b');
    const today = days[days.length - 1] || { a: 0, b: 0, hits: 0, misses: 0 };
    const s = st || { jobs: {}, files: 0, files_bytes: 0, misses: 0 };
    const j = s.jobs || {};
    replace(kpiBox,
      kpi('ترافیک بازه', fmtBytes(hitB + missB), srcPair(sum('hits'), sum('misses'))),
      kpi('ترافیک امروز', fmtBytes(today.a + today.b), srcPair(today.hits, today.misses)),
      kpi('فایل‌های ذخیره‌شده', fmtBytes(s.files_bytes), `${fmtNum(s.files)} فایل`),
      kpi('صف دانلود', fmtNum(active.length), `${fmtNum(j.queued || 0)} در صف · ${fmtNum(j.done || 0)} کامل · ${fmtNum(j.failed || 0)} ناموفق`));
  };
  const fileRows = (files, extra) => table([{ label: 'فایل' }, { label: extra[0], cls: 'num' }, { label: 'حجم', cls: 'num' }],
    files.map(f => h('tr', null, h('td', { class: 'path' }, f.path), h('td', { class: 'num' }, extra[1](f)), h('td', { class: 'num' }, fmtBytes(f.size)))),
    'هنوز فایلی ذخیره نشده است');

  const fast = ctx.poll(async () => {
    const live = await GET('/live');
    if (!ctx.alive) return;
    active = (live.active || []).filter(a => a.mirror_id === m.id);
    replace(activeBody, active.length ? table([{ label: 'فایل' }, { label: 'پیشرفت' }, { label: 'سرعت', cls: 'num' }],
      active.map(j => h('tr', null, h('td', { class: 'path' }, j.path),
        h('td', null, progressBar(j.bytes_done, j.bytes_total),
          h('span', { class: 'faint small' }, `${fmtBytes(j.bytes_done)}${j.bytes_total > 0 ? ' / ' + fmtBytes(j.bytes_total) : ''}`)),
        h('td', { class: 'num' }, fmtRate(j.speed_bps))))) : h('div', { class: 'empty' }, 'در حال حاضر دانلودی در جریان نیست'));
    renderKPIs();
  }, 2000);

  ctx.poll(async () => {
    const [t, s, d, top, recent, f] = await Promise.all([
      GET(`/traffic?days=${n}&mirror=${q}`), GET('/stats'), GET('/disk'),
      GET(`/files?mirror=${q}&sort=hits&limit=10`), GET(`/files?mirror=${q}&sort=recent&limit=10`),
      GET(`/jobs?status=failed&mirror=${q}&limit=100`)]);
    if (!ctx.alive) return;
    days = dailySeries(t, n);
    st = (s.mirrors || {})[m.id] || null;
    traffic.set(days);
    const disk = (d || []).find(x => x.mirror_id === m.id);
    replace(diskBody, disk ? diskMeter(disk) : h('div', { class: 'empty' }, 'اطلاعات دیسک در دسترس نیست'));
    replace(topBody, fileRows(top.files || [], ['بازدید', (x) => fmtNum(x.hits)]));
    replace(recentBody, fileRows(recent.files || [], ['ذخیره', (x) => fmtRel(x.fetched_at)]));
    replace(failBody, failGroups(f.jobs || [], () => fast.now()));
    renderKPIs();
  }, 20000);
}

// Where a delivery came from: turquoise = this server's disk, amber = origin.
function dot(hit) { return h('span', { class: ['dot', hit && 'hit'], 'aria-hidden': 'true' }); }
function srcPair(hits, misses) {
  return h('span', { class: 'src' }, h('span', null, dot(true), `${fmtNum(hits)} لوکال`), h('span', null, dot(false), `${fmtNum(misses)} مبدأ`));
}

function kpi(label, value, foot) {
  return h('div', { class: 'kpi' }, h('div', { class: 'label' }, label), h('div', { class: 'value' }, value),
    foot && h('div', { class: 'foot' }, foot));
}

// ================================================================ mirrors

// The columns of the list: key, label, class, first sort direction, value.
const MIRROR_COLS = [
  ['name', 'میرور', 'mr-name', 'asc', (r) => r.m.id],
  ['origin', 'مبدأ', 'mr-origin', 'asc', (r) => r.m.origin.replace(/^https?:\/\//, '')],
  ['traffic', 'ترافیک 14 روز', 'mr-traffic', 'desc', (r) => r.all],
  ['hit', 'از دیسک', 'mr-hit', 'desc', (r) => r.all ? r.hit / r.all : -1],
  ['stored', 'ذخیره‌شده', 'mr-stored', 'desc', (r) => r.st.files_bytes],
  ['queue', 'صف دانلود', 'mr-queue', 'desc', (r) => r.failed * 1e6 + r.waiting],
];

async function pageMirrors(ctx) {
  ctx.title('میرورها');
  const note = h('p');
  const applyBtn = btn('اعمال دوبارهٔ nginx', { icon: 'zap', title: 'ساخت و بارگذاری دوبارهٔ پیکربندی nginx همهٔ میرورها', onclick: () => busy(applyBtn, async () => {
    try {
      const res = await POST('/nginx/apply', { force: true });
      nginxResultDialog('پیکربندی nginx اعمال شد', res);
    } catch (e) { showError(e); }
  }) });

  // The chosen order is kept for the next visit.
  const [key0, dir0] = (localStorage.getItem('lm_mirrors_sort') || '').split(':');
  const st = { sort: MIRROR_COLS.some(c => c[0] === key0) ? key0 : 'name', dir: dir0 === 'desc' ? 'desc' : 'asc', view: 'all' };
  const setSort = (key, dir) => {
    st.sort = key; st.dir = dir;
    localStorage.setItem('lm_mirrors_sort', key + ':' + dir);
    render();
  };
  const search = h('input', { class: 'input sm search', type: 'search', placeholder: 'نام، دامنه یا مبدأ', 'aria-label': 'جستجوی میرور', oninput: () => render() });
  const views = segmented([['all', 'همه'], ['failed', 'دانلود ناموفق'], ['off', 'غیرفعال']], st.view, (v) => { st.view = v; render(); }, 'نمایش');
  // Narrow screens have no column headers to click.
  const order = h('select', { class: 'input sm mr-order', 'aria-label': 'ترتیب', onchange: () => setSort(...order.value.split(':')) },
    MIRROR_COLS.map(([key, label, , first]) => (first === 'asc' ? ['asc', 'desc'] : ['desc', 'asc']).map(d =>
      h('option', { value: key + ':' + d }, `${label}: ${first === 'asc' ? (d === 'asc' ? 'الف تا ی' : 'ی تا الف') : d === 'desc' ? 'بیشترین' : 'کمترین'}`))));
  const toolbar = h('div', { class: 'toolbar hidden' }, search, views, order);
  const body = h('div');
  replace(ctx.el,
    h('div', { class: 'page-head own-row' }, h('div', null, h('h1', null, 'میرورها'), note),
      h('span', { class: 'spacer' }), applyBtn,
      !state.me.node && h('a', { href: '#/mirrors/new', class: 'btn primary' }, icon('plus'), 'میرور جدید')),
    h('section', { class: 'card mlist' }, toolbar, body));

  let rows = [];
  const openMenu = () => body.querySelector('.menu:popover-open');
  const closeMenu = () => { const el = openMenu(); if (el) el.hidePopover(); };
  scroller().addEventListener('scroll', closeMenu, { passive: true });
  ctx.onDispose(() => scroller().removeEventListener('scroll', closeMenu));

  const dash = () => h('span', { class: 'faint' }, '—');
  const share = (hit, all) => all ? h('div', { class: 'mr-share' }, h('span', null, fmtPct(hit / all)),
    h('div', { class: 'split', 'aria-hidden': 'true' }, h('i', { css: { transform: `scaleX(${(hit / all).toFixed(4)})` } }))) : dash();
  const rowMenu = (m, q, i) => {
    const link = (href, ic, label) => h('a', { href }, icon(ic), label);
    const id = 'mirror-menu-' + i;
    const more = h('button', { type: 'button', class: 'btn sm ghost icon mr-more', popovertarget: id, title: 'بخش‌های دیگر', 'aria-label': 'بخش‌های دیگر ' + m.id }, icon('more'));
    const menu = h('div', { class: 'menu', id, popover: 'auto', onbeforetoggle: (e) => {
      if (e.newState !== 'open') return;
      const r = more.getBoundingClientRect(), up = r.bottom + 200 > innerHeight;
      Object.assign(menu.style, { left: Math.max(8, r.left) + 'px', top: up ? 'auto' : r.bottom + 4 + 'px', bottom: up ? innerHeight - r.top + 4 + 'px' : 'auto' });
    } }, link(`#/mirrors/${q}/stats`, 'bars', 'آمار'), link(`#/mirrors/${q}/nginx`, 'code', 'پیکربندی nginx'),
    link(`#/jobs?mirror=${q}`, 'download', 'صف دانلود'), link(`#/requests?mirror=${q}`, 'list', 'درخواست‌ها'));
    return [more, menu];
  };
  const row = ({ m, st: s, days, hit, all, waiting, failed }, i) => {
    const q = encodeURIComponent(m.id), href = `#/mirrors/${q}/stats`;
    const act = (to, ic, title) => h('a', { href: to, class: 'btn sm ghost icon', title, 'aria-label': `${title} ${m.id}` }, icon(ic));
    const quota = m.max_disk_bytes > 0 ? s.files_bytes / m.max_disk_bytes : 0;
    const origin = m.origin.replace(/^https:\/\//, '');
    const cell = (k, ...kids) => { const c = MIRROR_COLS.find(x => x[0] === k); return h('td', { class: c[2], 'data-label': c[1] }, kids); };
    return h('tr', { class: [!m.enabled && 'off'], onclick: (e) => {
      // The whole row opens the mirror; its links, menu and selected text do not.
      if (e.target.closest('a, button, .menu') || String(getSelection())) return;
      if (e.ctrlKey || e.metaKey) window.open(href, '_blank', 'noopener'); else location.hash = href;
    } },
    cell('name', h('div', { class: 'mr-id' }, h('a', { href, title: m.id }, m.id),
      !m.enabled && h('span', { class: 'badge' }, 'غیرفعال'),
      m.custom_nginx && h('span', { class: 'badge accent', title: 'پیکربندی nginx سفارشی دارد' }, 'nginx'),
      !m.tls_cert && h('span', { class: 'badge warn' }, 'بدون HTTPS')),
    h('div', { class: 'mr-sub', title: m.domains.join('\n') }, m.domains[0], m.domains.length > 1 && h('span', { class: 'faint' }, ` +${m.domains.length - 1}`)),
    h('div', { class: 'mr-sub mr-from', title: m.origin }, origin)),
    cell('origin', h('div', { class: 'mr-sub', title: m.origin }, origin)),
    cell('traffic', h('div', { class: 'mr-trend' }, dayBars(days), h('b', null, all ? fmtBytes(all) : dash()))),
    cell('hit', share(hit, all)),
    cell('stored', h('b', null, fmtBytes(s.files_bytes)),
      quota > 0 ? h('small', { class: quota >= 0.85 && 'warn-text', title: `سهمیهٔ دیسک؛ ${fmtNum(s.files)} فایل` }, fmtPct(quota) + ' از ' + fmtBytes(m.max_disk_bytes, 0))
        : h('small', null, `${fmtNum(s.files)} فایل`)),
    h('td', { class: ['mr-queue', !failed && !waiting && 'none'], 'data-label': 'صف دانلود' }, h('div', { class: 'mr-jobs' },
      failed > 0 && h('a', { class: 'badge bad', href: '#/jobs?status=failed&mirror=' + q }, `${fmtNum(failed)} ناموفق`),
      waiting > 0 && h('a', { class: 'badge info', href: '#/jobs?mirror=' + q }, `${fmtNum(waiting)} در صف`),
      !failed && !waiting && dash())),
    h('td', { class: 'actions' }, act(`#/mirrors/${q}/files`, 'folder', 'فایل‌ها'), act(`#/mirrors/${q}`, 'sliders', 'تنظیمات'), rowMenu(m, q, i)));
  };

  const render = () => {
    const w = search.value.trim().toLowerCase();
    const failed = rows.filter(r => r.failed), off = rows.filter(r => !r.m.enabled);
    views.count('failed', failed.length, true);
    views.count('off', off.length);
    toolbar.classList.toggle('hidden', rows.length < 2);
    order.value = st.sort + ':' + st.dir;
    replace(note, rows.length ? `${fmtNum(rows.length)} میرور، ${fmtNum(rows.length - off.length)} فعال` : 'هر میرور یک یا چند دامنه را به یک مبدأ وصل می‌کند');
    if (!rows.length) {
      replace(body, h('div', { class: 'empty' }, h('p', null, 'هنوز میروری ندارید'),
        !state.me.node && h('a', { href: '#/mirrors/new', class: 'btn' }, icon('plus'), 'ساخت اولین میرور')));
      return;
    }
    const value = MIRROR_COLS.find(c => c[0] === st.sort)[4], sign = st.dir === 'asc' ? 1 : -1;
    const byName = (a, b) => a.m.id.localeCompare(b.m.id, 'en', { numeric: true });
    const shown = (st.view === 'failed' ? failed : st.view === 'off' ? off : rows)
      .filter(r => [r.m.id, ...r.m.domains, r.m.origin].join(' ').toLowerCase().includes(w))
      .sort((a, b) => {
        const x = value(a), y = value(b);
        return sign * (typeof x === 'string' ? x.localeCompare(y, 'en', { numeric: true }) : x - y) || byName(a, b);
      });
    const head = ([key, label, cls, first]) => {
      const on = st.sort === key;
      return { cls, sort: rows.length > 1 && on ? st.dir : null, label: rows.length < 2 ? label : h('button', { type: 'button', class: ['sort', on && 'on', (on ? st.dir : first) === 'asc' && 'asc'], 'data-key': key, onclick: () => {
        setSort(key, on ? (st.dir === 'asc' ? 'desc' : 'asc') : first);
        body.querySelector(`.sort[data-key="${key}"]`)?.focus(); // the header was drawn again
      } }, label, icon('up')) };
    };
    const el = table([...MIRROR_COLS.map(head), { label: h('span', { class: 'sr-only' }, 'کارها'), cls: 'actions' }], shown.map(row),
      w ? 'میروری با این مشخصات پیدا نشد' : st.view === 'failed' ? 'هیچ میروری دانلود ناموفق ندارد' : 'میرور غیرفعالی ندارید');
    if (shown.length > 1) {
      const sum = (f) => shown.reduce((n, r) => n + f(r), 0), all = sum(r => r.all);
      el.firstChild.append(h('tfoot', null, h('tr', null, h('th', { scope: 'row', class: 'mr-name' }, `جمع ${fmtNum(shown.length)} میرور`), h('td', { class: 'mr-origin' }),
        h('td', { class: 'mr-traffic', 'data-label': 'ترافیک 14 روز' }, h('b', null, fmtBytes(all))),
        h('td', { class: 'mr-hit', 'data-label': 'از دیسک' }, share(sum(r => r.hit), all)),
        h('td', { class: 'mr-stored', 'data-label': 'ذخیره‌شده' }, h('b', null, fmtBytes(sum(r => r.st.files_bytes))), h('small', null, `${fmtNum(sum(r => r.st.files))} فایل`)),
        h('td', { class: 'mr-queue none' }), h('td', { class: 'actions' }))));
    }
    replace(body, el);
  };

  const [list, traffic] = await Promise.all([loadMirrors(), GET('/traffic?days=14').catch(() => [])]);
  if (!ctx.alive) return;
  rows = list.map(m => {
    const s = m.stats || { jobs: {}, files: 0, files_bytes: 0 }, j = s.jobs || {};
    const days = dailySeries(traffic.filter(r => r.mirror_id === m.id), 14);
    const hit = days.reduce((n, d) => n + d.a, 0);
    return { m, st: s, days, hit, all: hit + days.reduce((n, d) => n + d.b, 0), waiting: (j.queued || 0) + (j.running || 0), failed: j.failed || 0 };
  });
  render();
}

function nginxResultDialog(title, res) {
  if (!res) { toast(title); return; }
  dialog({ title, wide: !!res.test_output, body: [
    h('dl', { class: 'kv' },
      h('dt', null, 'تغییر کرد؟'), h('dd', null, res.changed ? 'بله، nginx بارگذاری مجدد شد' : 'خیر، پیکربندی از قبل به‌روز بود'),
      h('dt', null, 'فایل‌ها'), h('dd', null, (res.files || []).map(f => h('div', { class: 'ltr mono' }, f))),
      res.backup && [h('dt', null, 'نسخهٔ پشتیبان'), h('dd', { class: 'ltr mono' }, res.backup)]),
    res.test_output && h('pre', { class: 'code wrap', css: { marginTop: '14px' } }, res.test_output),
  ] });
}

function durationText(v) { return v === undefined || v === null || v === '' ? '' : String(v); }

async function pageMirrorEdit(ctx) {
  const id = ctx.params[0];
  const isNew = !id;
  ctx.title(isNew ? 'میرور جدید' : 'ویرایش میرور ' + id);
  let m = { id: '', domains: [], origin: 'https://', root: '', enabled: true, max_concurrency: 0, max_file_size: 0,
    tls_cert: '', tls_key: '', revalidate_after: '24h', max_disk_bytes: 0, max_bandwidth: 0, rules: [] };
  if (!isNew) m = await GET('/mirrors/' + encodeURIComponent(id));
  if (!ctx.alive) return;

  const inp = (name, value, attrs = {}) => h('input', Object.assign({ class: 'input', name, value: value ?? '' }, attrs));
  const f = {
    id: inp('id', m.id, { class: 'input ltr', disabled: !isNew, required: true, placeholder: 'directadmin', pattern: '[a-z0-9][a-z0-9_-]*', spellcheck: 'false' }),
    domains: inp('domains', (m.domains || []).join(' '), { class: 'input ltr', required: true, placeholder: 'mirror.example.com', spellcheck: 'false' }),
    origin: inp('origin', m.origin, { class: 'input ltr', required: true, placeholder: 'https://files.example.com', spellcheck: 'false' }),
    root: inp('root', m.root, { class: 'input ltr', required: true, placeholder: '/mnt/mirror', spellcheck: 'false' }),
    enabled: h('input', { type: 'checkbox', checked: m.enabled }),
    concurrency: inp('max_concurrency', m.max_concurrency || 0, { class: 'input ltr', type: 'number', min: 0, max: 64 }),
    maxFile: inp('max_file_size', sizeText(m.max_file_size), { class: 'input ltr', placeholder: '0' }),
    quota: inp('max_disk_bytes', sizeText(m.max_disk_bytes), { class: 'input ltr', placeholder: '0' }),
    bw: inp('max_bandwidth', sizeText(m.max_bandwidth), { class: 'input ltr', placeholder: '0' }),
    reval: inp('revalidate_after', durationText(m.revalidate_after), { class: 'input ltr', placeholder: '24h' }),
    cert: inp('tls_cert', m.tls_cert, { class: 'input ltr', placeholder: '/etc/letsencrypt/live/…/fullchain.pem', spellcheck: 'false' }),
    key: inp('tls_key', m.tls_key, { class: 'input ltr', placeholder: '/etc/letsencrypt/live/…/privkey.pem', spellcheck: 'false' }),
  };

  // ---- rules editor
  const rulesBox = h('div', { class: 'rules' });
  const ruleRows = [];
  const addRule = (r = { match: '', revalidate: '6h' }) => {
    const match = h('input', { class: 'input ltr sm', value: r.match || '', placeholder: '*.txt  یا  /path/  یا  /a/*/b', 'aria-label': 'الگو', spellcheck: 'false' });
    const action = h('select', { class: 'input sm', 'aria-label': 'عمل' },
      h('option', { value: 'revalidate', selected: !r.no_store }, 'بازبینی هر'),
      h('option', { value: 'nostore', selected: !!r.no_store }, 'ذخیره نشود'));
    const dur = h('input', { class: 'input ltr sm', value: r.no_store ? '' : durationText(r.revalidate || '6h'), placeholder: '6h', 'aria-label': 'مدت' });
    const sync = () => { dur.disabled = action.value === 'nostore'; };
    action.addEventListener('change', sync);
    sync();
    const row = { match, action, dur };
    row.el = h('div', { class: 'rule-row' }, match, action, dur,
      btn('', { icon: 'trash', size: 'sm', kind: 'ghost', title: 'حذف قانون', onclick: () => {
        ruleRows.splice(ruleRows.indexOf(row), 1); row.el.remove(); emptyRules();
      } }));
    ruleRows.push(row);
    rulesBox.append(row.el);
    emptyRules();
  };
  const rulesEmpty = h('p', { class: 'faint small' }, 'قانونی تعریف نشده؛ همهٔ فایل‌ها ذخیره و طبق تنظیم بالا بازبینی می‌شوند.');
  const emptyRules = () => rulesEmpty.classList.toggle('hidden', ruleRows.length > 0);
  (m.rules || []).forEach(addRule);
  emptyRules();

  const shared = h('div');
  sharedChecks(id || '', shared);

  const collect = () => {
    const errs = [];
    const size = (el, label) => {
      const v = parseSize(el.value);
      el.setAttribute('aria-invalid', isNaN(v) ? 'true' : 'false');
      if (isNaN(v)) errs.push(`${label} نامعتبر است (نمونه: 500M، 2G، 0)`);
      return v;
    };
    const body = {
      domains: f.domains.value.split(/[\s,]+/).map(s => s.trim().toLowerCase()).filter(Boolean),
      origin: f.origin.value.trim(),
      root: f.root.value.trim(),
      enabled: f.enabled.checked,
      max_concurrency: parseInt(f.concurrency.value, 10) || 0,
      max_file_size: size(f.maxFile, 'حداکثر حجم فایل'),
      max_disk_bytes: size(f.quota, 'سهمیهٔ دیسک'),
      max_bandwidth: size(f.bw, 'محدودیت پهنای باند'),
      revalidate_after: f.reval.value.trim() || '0',
      tls_cert: f.cert.value.trim(),
      tls_key: f.key.value.trim(),
      rules: ruleRows.filter(r => r.match.value.trim()).map(r => r.action.value === 'nostore'
        ? { match: r.match.value.trim(), no_store: true }
        : { match: r.match.value.trim(), revalidate: r.dur.value.trim() || '0' }),
    };
    if (isNew) body.id = f.id.value.trim();
    if (!!body.tls_cert !== !!body.tls_key) errs.push('مسیر گواهی و کلید باید با هم وارد شوند');
    return { body, errs };
  };

  const formErr = h('div', { class: 'hidden', role: 'alert' });
  const saveBtn = btn(isNew ? 'ساخت میرور' : 'ذخیرهٔ تغییرات', { kind: 'primary', type: 'submit', icon: 'check' });
  const form = h('form', { class: 'fsecs', novalidate: true, onsubmit: (e) => {
    e.preventDefault();
    const { body, errs } = collect();
    formErr.className = 'hidden';
    if (errs.length) { formErr.className = 'alert bad'; formErr.textContent = errs.join(' · '); return; }
    busy(saveBtn, async () => {
      try {
        const res = isNew ? await POST('/mirrors', body) : await api('PATCH', '/mirrors/' + encodeURIComponent(id), body);
        toast(isNew ? 'میرور ساخته شد' : 'تغییرات ذخیره شد', { detail: res.nginx && res.nginx.changed ? 'پیکربندی nginx به‌روز و بارگذاری شد' : null });
        await loadMirrors();
        if (isNew) go('/mirrors/' + encodeURIComponent(body.id)); else route();
      } catch (err) {
        formErr.className = 'alert bad';
        formErr.textContent = translateError(err.message) || err.message;
        if (err.detail) showError(err);
      }
    });
  } },
  section('مشخصات اصلی', { sub: 'میرور با چه نامی دیده می‌شود، از کجا می‌گیرد و کجا نگه می‌دارد' },
    h('div', { class: 'form-grid' },
      field('شناسه', f.id, isNew ? 'حروف کوچک لاتین، عدد، - و _؛ بعداً قابل تغییر نیست.' : 'شناسه قابل تغییر نیست'),
      field('دامنه‌ها', f.domains, 'با فاصله جدا کنید. رکورد DNS باید به همین سرور اشاره کند.'),
      field('آدرس مبدأ', f.origin, 'فایل‌ها با همان مسیر از این آدرس دریافت می‌شوند'),
      field('پوشهٔ ذخیره‌سازی', f.root, isNew ? 'پوشه باید وجود داشته باشد و متعلق به کاربر livemirror باشد (یا با CLI بسازید).' : null),
      h('div', { class: 'full' }, h('label', { class: 'check' }, f.enabled, 'میرور فعال باشد')))),
  section('محدودیت‌ها و تازه‌سازی', { sub: 'اندازه‌ها با K، M، G یا T؛ عدد 0 یعنی بدون محدودیت' },
    h('div', { class: 'form-grid' },
      field('بازبینی فایل‌ها هر', f.reval, 'پس از این مدت، تغییر فایل در مبدأ بررسی می‌شود (مثل 12h، 7d؛ 0 = هرگز). فایلی که از مبدأ حذف شده باشد (404)، از اینجا هم حذف می‌شود.'),
      field('دانلود همزمان', f.concurrency, '0 = پیش‌فرض سراسری'),
      field('حداکثر حجم هر فایل', f.maxFile, 'فایل‌های بزرگ‌تر فقط پروکسی می‌شوند (0 = نامحدود)'),
      field('سهمیهٔ دیسک', f.quota, 'با پر شدن، کم‌استفاده‌ترین فایل‌ها حذف می‌شوند (0 = نامحدود)'),
      field('پهنای باند دانلود از مبدأ (بر ثانیه)', f.bw, 'مثل 10M (0 = نامحدود). سرعت کاربران محدود نمی‌شود.'))),
  section('قوانین مسیر', { sub: 'اولین قانون منطبق اعمال می‌شود', actions: btn('افزودن قانون', { size: 'sm', icon: 'plus', onclick: () => addRule() }) },
    rulesBox, rulesEmpty,
    h('p', { class: 'faint small', css: { marginBottom: 0 } },
      'الگوها: ', h('code', null, '*.txt'), ' (نام فایل)، ', h('code', null, '/services/'), ' (پیشوند مسیر)، ',
      h('code', null, '/a/*/b.tar.gz'), ' (الگوی کامل مسیر)'), shared),
  section('HTTPS', { sub: 'گواهی Let\'s Encrypt یا مسیر گواهی دلخواه' },
    h('div', { class: 'form-grid' },
      field('فایل گواهی (fullchain)', f.cert),
      field('فایل کلید خصوصی', f.key)),
    !isNew && certSection(m, f)),
  formErr,
  h('div', { class: 'savebar' }, saveBtn,
    h('a', { href: '#/mirrors', class: 'btn ghost' }, 'بازگشت'),
    h('span', { class: 'spacer' }),
    !isNew && btn('حذف میرور', { icon: 'trash', kind: 'danger', onclick: async () => {
      const ok = await confirmDialog({ title: 'حذف میرور ' + id, danger: true, ok: 'حذف شود',
        body: [h('p', null, 'پیکربندی nginx این میرور حذف می‌شود و دامنه‌های آن دیگر سرویس داده نمی‌شوند.'),
          h('p', { class: 'muted' }, 'فایل‌های روی دیسک (', h('span', { class: 'ltr mono' }, m.root), ') حذف نمی‌شوند')] });
      if (!ok) return;
      try {
        await api('DELETE', '/mirrors/' + encodeURIComponent(id));
        toast('میرور حذف شد');
        await loadMirrors();
        go('/mirrors');
      } catch (err) { showError(err); }
    } })));

  replace(ctx.el,
    isNew ? h('div', { class: 'page-head' }, h('div', null, h('a', { class: 'crumb', href: '#/mirrors' }, 'میرورها', icon('back')), h('h1', null, 'میرور جدید'),
      h('p', null, 'فایل‌ها در اولین درخواست از مبدأ گرفته و روی همین سرور ذخیره می‌شوند'))) : mirrorHead(m, 'edit'),
    h('div', { class: 'stack' },
      m.custom_nginx && h('div', { class: 'alert warn' }, 'این میرور پیکربندی nginx سفارشی دارد؛ تغییر دامنه، مبدأ، گواهی و احراز هویت مبدأ خودکار وارد nginx نمی‌شود. ',
        h('a', { href: '#/mirrors/' + encodeURIComponent(m.id) + '/nginx' }, 'پیکربندی nginx')),
      form, !isNew && h('div', null, originAuthCard(m), prefetchCard(m))));
  if (isNew) f.id.focus();
  if (state.me.node) { // read-only: the primary server decides
    form.querySelectorAll('input, select, textarea, button').forEach(el => { el.disabled = true; });
    form.querySelector('.savebar').classList.add('hidden');
  }
}

// ================================================================ check rules

// How often certain files are compared with the origin, for all mirrors at
// once. The list is read from the top, so it is drawn as a cascade that ends
// at what every mirror does by itself.

const CHECK_PRESETS = [
  ['مخزن RPM', 'نمایهٔ مخزن‌های RPM', ['repomd.xml', 'repomd.xml.asc']],
  // These name each other's checksums: one alone being newer breaks apt.
  ['مخزن APT', 'نمایهٔ مخزن‌های APT', ['InRelease', 'Release', 'Release.gpg', 'Packages*', 'Sources*']],
  ['Alpine و Arch', 'نمایهٔ مخزن‌های Alpine و Arch', ['APKINDEX.tar.gz', '*.db', '*.db.sig', '*.files']],
];
const CHECK_TIMES = [['15m', '15 دقیقه'], ['1h', '1 ساعت'], ['6h', '6 ساعت'], ['24h', '1 روز'], ['7d', '7 روز'], ['0', 'هرگز']];

const CHECK_ERR_FA = [
  [/^the check rules were changed meanwhile$/, 'قانون‌ها همین الان از جای دیگری تغییر کردند؛ فهرست به‌روز شد، دوباره امتحان کنید'],
  [/at least one file pattern/, 'دست‌کم نام یک فایل را بنویسید'],
  [/at most \d+ file patterns/, 'تعداد الگوهای یک قانون زیاد است (حداکثر 50)'],
  [/at most \d+ rules/, 'تعداد قانون‌ها به سقف 100 رسیده است'],
  [/invalid pattern "(.*)"/, (m) => `الگوی ${ltr(m[1])} درست نیست`],
  [/the interval must be/, 'زمان باید 0 (هرگز) یا دست‌کم 1m باشد'],
  [/invalid duration/, 'زمان درست نیست؛ نمونه: 30m، 1h، 7d'],
  [/the name must be/, 'عنوان باید یک خط و حداکثر 80 نویسه باشد'],
];
function checkError(err) {
  for (const [re, fa] of CHECK_ERR_FA) {
    const m = re.exec(err.message || '');
    if (m) return typeof fa === 'function' ? fa(m) : fa;
  }
  return translateError(err.message) || err.message;
}

const everyText = (d) => !d || d === '0' ? 'هرگز' : 'هر ' + goDurFa(d);
const patChips = (list) => list.map(p => h('span', { class: 'chip' }, p));

function checkScope(r) {
  const ids = (list) => h('span', { class: 'ltr mono' }, list.join('  '));
  if ((r.mirrors || []).length) return ['فقط ', ids(r.mirrors)];
  if ((r.except || []).length) return ['همهٔ میرورها به‌جز ', ids(r.except)];
  return 'همهٔ میرورها';
}

function checkRate(perDay) {
  return perDay >= 48 ? `حدود ${fmtNum(Math.round(perDay / 24))} بررسی در ساعت` : `حدود ${fmtNum(Math.max(1, Math.round(perDay)))} بررسی در روز`;
}

function checkEffect(p) {
  const own = p.mirrors.reduce((n, m) => n + (m.own || 0), 0), earlier = p.mirrors.reduce((n, m) => n + (m.earlier || 0), 0);
  const reached = p.mirrors.filter(m => m.files).length;
  return { own, earlier, text: p.files ? `${fmtNum(p.files)} فایل در ${fmtNum(reached)} میرور` : own || earlier ? 'روی هیچ فایلی اثر ندارد' : 'هنوز چنین فایلی ذخیره نشده' };
}

async function pageChecks(ctx) {
  ctx.title('بازبینی');
  const ro = !!state.me.node;
  const body = h('div', { class: 'cascade' });
  const add = () => edit(null);
  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'بازبینی'),
      h('p', null, 'هر فایل ذخیره‌شده هر چند وقت یک بار با مبدأ مقایسه می‌شود. اینجا زمان فایل‌های مشخصی را در همهٔ میرورها یک‌جا تعیین کنید')),
    h('span', { class: 'spacer' }), !ro && btn('قانون جدید', { icon: 'plus', kind: 'primary', onclick: add })),
    body);

  let cur = { rules: [], revision: '' }, effects = {};
  const save = async (rules) => {
    cur = await api('PUT', '/check-rules', { rules, revision: cur.revision });
    render();
    measure();
  };
  // change saves a small edit made in the list itself.
  const change = async (rules, done) => {
    try { await save(rules); if (done) toast(done); } catch (e) {
      toast(checkError(e), { error: true });
      load().catch(showError);
    }
  };
  const edit = async (r) => {
    if (await checkDialog(r, cur.rules, save, load)) toast(r ? 'قانون ذخیره شد' : 'قانون اضافه شد', { detail: 'زمان بازبینی فایل‌های موجود هم به‌روز می‌شود' });
  };

  const row = (r, i) => {
    const p = effects[r.id];
    const e = p && checkEffect(p);
    const title = r.name || r.match.slice(0, 2).join('، ');
    const move = (to) => { const l = [...cur.rules]; l.splice(i, 1); l.splice(to, 0, r); change(l); };
    const on = h('input', { type: 'checkbox', checked: r.enabled, disabled: ro, 'aria-label': 'فعال بودن ' + title,
      onchange: () => change(cur.rules.map(x => x === r ? { ...r, enabled: on.checked } : x), on.checked ? 'قانون فعال شد' : 'قانون غیرفعال شد') });
    return h('li', { class: ['crule', !r.enabled && 'off'] },
      h('label', { class: 'check' }, on),
      h('div', { class: 'cr-every' }, everyText(r.every)),
      h('div', { class: 'cr-what' }, r.name && h('b', null, r.name), h('div', { class: 'chips' }, patChips(r.match))),
      h('div', { class: 'cr-where' },
        h('div', null, checkScope(r), r.override && h('span', { class: 'badge accent', title: 'بر قانون‌های خود میرورها هم مقدم است' }, 'مقدم')),
        h('small', null, !r.enabled ? 'غیرفعال' : !e ? '…' : [e.text, p.checks_per_day > 0 && ` · ${checkRate(p.checks_per_day)}`]),
        r.enabled && e && e.own > 0 && h('small', { class: 'warn-text' }, `${fmtNum(e.own)} فایل تابع قانون خود میرور است`),
        r.enabled && e && e.earlier > 0 && h('small', { class: 'warn-text' }, `${fmtNum(e.earlier)} فایل را قانون بالاتر تعیین می‌کند`)),
      !ro && h('div', { class: 'cr-acts' },
        cur.rules.length > 1 && [btn('', { icon: 'up', size: 'sm', kind: 'ghost', title: 'یک ردیف بالاتر', disabled: i === 0, onclick: () => move(i - 1) }),
          h('span', { class: 'flip' }, btn('', { icon: 'up', size: 'sm', kind: 'ghost', title: 'یک ردیف پایین‌تر', disabled: i === cur.rules.length - 1, onclick: () => move(i + 1) }))],
        btn('', { icon: 'edit', size: 'sm', kind: 'ghost', title: 'ویرایش ' + title, onclick: () => edit(r) }),
        btn('', { icon: 'trash', size: 'sm', kind: 'ghost', title: 'حذف ' + title, onclick: async () => {
          if (await confirmDialog({ title: 'حذف قانون', danger: true, ok: 'حذف شود', body: `«${title}» حذف می‌شود و این فایل‌ها دوباره طبق تنظیم میرور خودشان بازبینی می‌شوند.` })) change(cur.rules.filter(x => x !== r), 'قانون حذف شد');
        } })));
  };

  // The last step: what is left follows the mirrors.
  const rest = () => {
    const by = new Map();
    for (const m of state.mirrors) by.set(m.revalidate_after, [...(by.get(m.revalidate_after) || []), m.id]);
    return h('li', { class: 'crule rest' }, h('span', { class: 'cr-dot', 'aria-hidden': 'true' }),
      h('div', { class: 'cr-rest' }, h('b', null, cur.rules.length ? 'بقیهٔ فایل‌ها' : 'همهٔ فایل‌ها'), h('small', null, 'طبق تنظیم و قانون‌های خود هر میرور')),
      h('div', { class: 'cr-defaults' }, [...by].sort((a, b) => b[1].length - a[1].length).map(([d, ids]) =>
        h('span', { title: ids.join('  ') }, h('b', null, everyText(d)), ids.length === 1 ? h('a', { class: 'ltr mono', href: '#/mirrors/' + encodeURIComponent(ids[0]) }, ids[0]) : `${fmtNum(ids.length)} میرور`))));
  };

  const render = () => {
    replace(body,
      !cur.rules.length && h('div', { class: 'card cr-empty' }, icon('clock'),
        h('div', null, h('b', null, 'هنوز قانونی برای همهٔ میرورها ندارید'),
          h('p', null, 'مثلاً می‌توانید بگویید ', h('span', { class: 'chip' }, 'repomd.xml'), ' در همهٔ میرورها هر 1 ساعت بازبینی شود و بقیهٔ فایل‌ها سر جای خود بمانند'))),
      h('ol', { class: 'card crules' }, cur.rules.map(row), rest()),
      cur.rules.length > 0 && h('p', { class: 'faint small' }, 'فهرست از بالا خوانده می‌شود و اولین قانون منطبق اعمال می‌شود. اگر خود میرور برای همان فایل قانون داشته باشد، قانون میرور اعمال می‌شود، مگر اینجا «مقدم» شده باشد.'));
  };
  let seq = 0;
  const measure = async () => {
    const my = ++seq;
    if (!cur.rules.length) return;
    const r = await POST('/check-rules/preview', { rules: cur.rules }).catch(() => null);
    if (!r || !ctx.alive || my !== seq) return;
    effects = Object.fromEntries(r.rules.map(x => [x.id, x]));
    render();
  };
  const load = async () => {
    [cur] = await Promise.all([GET('/check-rules'), loadMirrors()]);
    if (!ctx.alive) return;
    render();
    measure();
  };
  await load();
}

// checkDialog edits one rule and shows what it does before it is saved.
function checkDialog(r, all, save, reload) {
  const isNew = !r;
  r = r || { id: '', name: '', match: [], every: '1h', enabled: true };
  const f = {
    match: h('textarea', { class: 'input ltr', rows: 4, spellcheck: 'false', placeholder: 'repomd.xml' }),
    every: h('input', { class: 'input ltr', value: r.every, spellcheck: 'false', placeholder: '1h', 'aria-label': 'زمان دلخواه' }),
    name: h('input', { class: 'input', value: r.name || '', maxlength: 80, placeholder: 'اختیاری؛ مثلاً نمایهٔ مخزن‌ها' }),
    override: h('input', { type: 'checkbox', checked: !!r.override }),
  };
  f.match.value = r.match.join('\n');
  // 24h and 1d are the same choice.
  const norm = (d) => { const m = /^(\d+)d$/.exec(d.trim()); return m ? m[1] * 24 + 'h' : d.trim() || '0'; };
  const times = segmented(CHECK_TIMES, '', (v) => { f.every.value = v; changed(); }, 'زمان بازبینی');
  const markTime = () => { const t = CHECK_TIMES.find(([v]) => norm(v) === norm(f.every.value)); times.set(t ? t[0] : ''); };

  let scope = (r.mirrors || []).length ? 'only' : (r.except || []).length ? 'except' : 'all';
  const picked = new Set([...(r.mirrors || []), ...(r.except || [])]);
  const known = state.mirrors.map(m => m.id);
  const picks = h('div', { class: 'picks', role: 'group', 'aria-label': 'میرورها' }, [...known, ...[...picked].filter(id => !known.includes(id))].map(id => {
    const cb = h('input', { type: 'checkbox', checked: picked.has(id), onchange: () => { if (cb.checked) picked.add(id); else picked.delete(id); changed(); } });
    return h('label', null, cb, h('span', { class: 'ltr mono' }, id), !known.includes(id) && h('small', null, 'حذف‌شده'));
  }));
  const scopeSeg = segmented([['all', 'همهٔ میرورها'], ['only', 'فقط این‌ها'], ['except', 'همه به‌جز']], scope, (v) => { scope = v; showPicks(); changed(); }, 'میرورها');
  const showPicks = () => picks.classList.toggle('hidden', scope === 'all');
  showPicks();

  const collect = () => {
    const out = { id: r.id, name: f.name.value.trim(), match: f.match.value.split('\n').map(s => s.trim()).filter(Boolean),
      every: f.every.value.trim() || '0', enabled: r.enabled, override: f.override.checked };
    if (scope !== 'all' && picked.size) out[scope === 'only' ? 'mirrors' : 'except'] = [...picked];
    return out;
  };
  // An empty choice would mean every mirror to the server.
  const missing = () => !f.match.value.trim() ? 'دست‌کم نام یک فایل را بنویسید' : scope === 'only' && !picked.size ? 'دست‌کم یک میرور را انتخاب کنید' : '';
  const list = (rule) => isNew ? [...all, rule] : all.map(x => x.id === r.id ? rule : x);
  const at = isNew ? all.length : all.findIndex(x => x.id === r.id);

  const effect = h('div', { class: 'cr-effect', 'aria-live': 'polite' });
  const showEffect = (p, rule) => {
    const e = checkEffect(p);
    const perHour = p.checks_per_day / 24;
    replace(effect,
      h('div', { class: 'cr-sum' }, h('b', null, e.text), p.checks_per_day > 0 && h('span', null, checkRate(p.checks_per_day))),
      !p.files && !e.own && !e.earlier && h('p', null, 'قانون برای فایل‌هایی که از این به بعد ذخیره می‌شوند اعمال می‌شود. اگر انتظار دیگری دارید، نام فایل را بررسی کنید.'),
      perHour > 5000 && h('p', { class: 'warn-text' }, 'این قانون فایل‌های زیادی را در بر می‌گیرد و مدام از مبدأ سؤال می‌پرسد؛ الگو را محدودتر یا زمان را بیشتر کنید.'),
      e.own > 0 && h('p', { class: 'warn-text' }, `${fmtNum(e.own)} فایل در ${p.mirrors.filter(m => m.own).map(m => ltr(m.id)).join('، ')} تابع قانون خود میرور است`
        + (rule.override ? ' و اصلاً ذخیره نمی‌شود.' : '. برای تغییر آن‌ها هم، گزینهٔ «مقدم» را روشن کنید.')),
      e.earlier > 0 && h('p', { class: 'warn-text' }, `زمان ${fmtNum(e.earlier)} فایل را قانون بالاتر در فهرست تعیین می‌کند.`),
      p.samples.length > 0 && h('ul', null, p.samples.map(s => h('li', { class: 'ltr mono' }, h('b', null, s.mirror), ' ', s.path))));
  };
  // One question at a time; what was typed meanwhile is asked afterwards.
  let asking = false, again = false, open = true;
  const ask = async () => {
    if (asking) { again = true; return; }
    const why = missing();
    if (why) { replace(effect, h('p', null, why)); return; }
    asking = true;
    const rule = { ...collect(), enabled: true };
    try {
      const res = await POST('/check-rules/preview', { rules: list(rule) });
      if (!again) showEffect(res.rules[at], rule);
    } catch (e) { if (!again) replace(effect, h('p', { class: 'warn-text' }, checkError(e))); }
    asking = false;
    if (again && open) { again = false; ask(); }
  };
  const later = debounce(() => { if (open) ask(); }, 350);
  const msg = h('div', { class: 'hidden', role: 'alert' });
  const changed = () => { markTime(); msg.className = 'hidden'; later(); };
  for (const el of [f.match, f.every]) el.addEventListener('input', changed);
  f.override.addEventListener('change', changed);
  markTime();
  ask();
  requestAnimationFrame(() => f.match.focus());

  const presets = isNew && h('div', { class: 'cr-presets' }, h('span', null, 'نمونه‌های آماده:'), CHECK_PRESETS.map(([label, name, pats]) =>
    btn(label, { size: 'sm', onclick: () => { f.match.value = pats.join('\n'); f.name.value = name; changed(); } })));

  return dialog({ title: isNew ? 'قانون بازبینی جدید' : 'ویرایش قانون بازبینی', wide: true, body: h('div', { class: 'cr-form' },
    h('div', { class: 'cr-fields' },
      h('div', null, field('کدام فایل‌ها', f.match, null), presets,
        h('details', null, h('summary', null, 'هر خط یک نام یا الگو؛ راهنما'), h('dl', { class: 'cr-help' },
          [['repomd.xml', 'این نام، در هر پوشه‌ای'], ['*.db', 'هر نامی که این‌طور تمام شود'], ['repodata/*.xml', 'داخل پوشه‌ای به این نام، هر جا که باشد'],
            ['repodata/', 'همه‌چیز زیر پوشه‌ای به این نام'], ['/9/BaseOS/', 'همه‌چیز زیر این مسیر، از ریشهٔ میرور']].map(([p, t]) => [h('dt', null, h('span', { class: 'chip' }, p)), h('dd', null, t)])))),
      h('div', { class: 'field' }, h('span', null, 'هر چند وقت یک بار'), h('div', { class: 'cr-time' }, times, f.every),
        h('span', { class: 'hint' }, 'یا زمان دلخواه: 30m، 2h، 3d (دست‌کم 1m)')),
      h('div', { class: 'field' }, h('span', null, 'در کدام میرورها'), h('div', null, scopeSeg), picks,
        h('span', { class: 'hint' }, '«همهٔ میرورها» میرورهایی را که بعداً می‌سازید هم در بر می‌گیرد')),
      h('div', null, h('label', { class: 'check' }, f.override, 'بر قانون‌های خود میرورها هم مقدم باشد')),
      field('عنوان', f.name)),
    h('div', { class: 'cr-side' }, h('h4', null, 'اثر روی فایل‌های موجود'), effect), msg),
  actions: (close) => {
    const done = (v) => { open = false; close(v); };
    const saveBtn = btn(isNew ? 'اضافه شود' : 'ذخیره', { kind: 'primary', icon: 'check', onclick: () => busy(saveBtn, async () => {
      const why = missing();
      if (why) { msg.className = 'alert bad'; msg.textContent = why; return; }
      try { await save(list(collect())); done(true); } catch (e) {
        if (e.status === 409 && !(e.body && e.body.code)) { reload().catch(showError); done(false); toast(checkError(e), { error: true }); return; }
        msg.className = 'alert bad'; msg.textContent = checkError(e);
      }
    }) });
    return [saveBtn, btn('انصراف', { onclick: () => done(false) })];
  } });
}

// sharedChecks lists the rules for all mirrors that also reach this one.
function sharedChecks(id, box) {
  GET('/check-rules').then(({ rules }) => {
    const on = rules.filter(r => r.enabled && ((r.mirrors || []).length ? r.mirrors.includes(id) : !(r.except || []).includes(id)));
    if (on.length) replace(box, h('div', { class: 'cr-shared' }, h('div', null, 'از ', h('a', { href: '#/checks' }, 'قانون‌های همهٔ میرورها'), ' هم این‌ها اینجا اعمال می‌شود:'),
      on.map(r => h('div', null, h('b', null, everyText(r.every)), patChips(r.match), r.override && h('span', { class: 'badge accent' }, 'مقدم')))));
  }).catch(() => {});
}

// ================================================================ nginx configuration of a mirror

// What the server says about an edited configuration, in Persian.
const NGINX_ERR_FA = [
  [/^the block opened here is not closed/, 'بلوکی که در این خط باز شده بسته نشده است؛ یک } کم است'],
  [/^unexpected "(.+)"$/, (m) => `نویسهٔ ${ltr(m[1])} اینجا نابجاست`],
  [/^"(.+)" is not terminated by ";"$/, (m) => `پایان دستور ${ltr(m[1])} علامت ; ندارد`],
  [/^the quote opened here is not closed$/, 'گیومه‌ای که در این خط باز شده بسته نشده است'],
  [/^unexpected "(.+)" after a quoted value/, (m) => `بعد از مقدار داخل گیومه، ${ltr(m[1])} آمده؛ فاصله یا ; کم است`],
  [/^unexpected end of file/, 'فایل ناتمام است؛ ; یا } کم است'],
  [/^only server blocks are allowed at the top level, not "(.+)"$/, (m) => `در سطح اول فقط بلوک server مجاز است، نه ${ltr(m[1])}`],
  [/^every server block needs listen and server_name$/, 'هر بلوک server باید listen و server_name داشته باشد'],
  [/^the directive "(.+)" is unknown or not allowed here$/, (m) => `دستور ${ltr(m[1])} ناشناخته است یا در پیکربندی میرور مجاز نیست`],
  [/^"(.+)" needs a value$/, (m) => `دستور ${ltr(m[1])} مقدار ندارد`],
  [/^"(.+)" is not a domain of this mirror/, (m) => `${ltr(m[1])} جزو دامنه‌های این میرور نیست؛ اول آن را در تنظیمات میرور اضافه کنید`],
  [/^variables are not allowed in "(.+)"$/, (m) => `در ${ltr(m[1])} نمی‌توان متغیر گذاشت`],
  [/^"(.+)" must be inside the mirror's storage directory (.+)$/, (m) => `مسیر ${ltr(m[1])} باید داخل پوشهٔ ذخیره‌سازی میرور باشد: ${ltr(m[2])}`],
  [/^the location must end with "\/"/, 'وقتی alias به / ختم می‌شود، location هم باید به / ختم شود'],
  [/^"\.\." is not allowed in "(.+)"$/, (m) => `در ${ltr(m[1])} نمی‌توان از ${ltr('..')} استفاده کرد`],
  [/^proxy_pass to this unix socket/, 'proxy_pass به این سوکت مجاز نیست'],
  [/^access_log must be/, 'access_log فقط می‌تواند off، فایل لاگ همین میرور یا سوکت اعلان LiveMirror باشد'],
  [/^the LiveMirror socket needs/, `سوکت LiveMirror باید با قالب ${ltr('livemirror_notify')} استفاده شود`],
  [/^error_log must be (.+)$/, (m) => `error_log فقط می‌تواند این فایل باشد: ${ltr(m[1])}`],
  [/^"(.+)" needs the absolute path/, (m) => `${ltr(m[1])} مسیر کامل فایل را لازم دارد`],
  [/^"(listen .+)" needs "ssl"$/, (m) => `${ltr(m[1])} گزینهٔ ssl را لازم دارد`],
  [/^the option "(.+)" is not allowed in "listen"/, (m) => `گزینهٔ ${ltr(m[1])} در listen مجاز نیست؛ روی سایت‌های دیگر همین پورت اثر می‌گذارد`],
  [/^"(listen .+)" is not allowed; use one of: (.+)$/, (m) => `${ltr(m[1])} مجاز نیست؛ یکی از این‌ها: ${ltr(m[2])}`],
];
const NGINX_FATAL_FA = [
  [/^the configuration is empty$/, 'پیکربندی خالی است'],
  [/^the configuration has no server block$/, 'پیکربندی هیچ بلوک server ندارد'],
  [/^the configuration is larger than (\d+) KiB$/, (m) => `پیکربندی بزرگ‌تر از ${m[1]} کیلوبایت است`],
  [/^the configuration is not plain UTF-8/, 'پیکربندی متن UTF-8 نیست'],
];
const NGINX_WARN_FA = {
  no_notify: 'خط access_log مربوط به سوکت اعلان LiveMirror در این پیکربندی نیست؛ فایل‌های جدید ذخیره نمی‌شوند و آمار و لاگ درخواست‌ها ثبت نمی‌شود',
  no_try_files: 'دستور try_files در این پیکربندی نیست؛ فایل‌های ذخیره‌شده از دیسک سرویس داده نمی‌شوند',
};

const matchFA = (list, msg) => {
  for (const [re, fa] of list) {
    const m = re.exec(msg);
    if (m) return typeof fa === 'function' ? fa(m) : fa;
  }
  return null;
};

// nginxProblem turns an API error into { text, line, output }.
function nginxProblem(err, file) {
  const own = /^(?:.*: )?line (\d+): (.+)$/.exec(err.message || '');
  if (own) return { line: Number(own[1]), text: matchFA(NGINX_ERR_FA, own[2]) || own[2] };
  if (err.detail) {
    // "[emerg] message in /etc/nginx/livemirror/sites/id.conf:12"
    const emerg = err.detail.split('\n').find(l => /\[(emerg|crit|alert|error)\]/.test(l) && /\sin\s\S+:\d+/.test(l));
    const at = emerg && /\sin\s(\S+):(\d+)/.exec(emerg);
    const mine = at && at[1] === file;
    return { line: mine ? Number(at[2]) : 0, output: err.detail,
      text: at && !mine ? 'خطا در فایل دیگری از nginx همین سرور است، نه در این پیکربندی' : 'nginx این پیکربندی را نپذیرفت' };
  }
  return { line: 0, text: matchFA(NGINX_FATAL_FA, err.message || '') || translateError(err.message) || err.message };
}

// codeEditor is a plain textarea with line numbers beside it.
function codeEditor(value, onChange, label = 'پیکربندی nginx') {
  const area = h('textarea', { class: 'code-area', wrap: 'off', spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off',
    dir: 'ltr', 'aria-label': label });
  const nums = h('div', { class: 'code-nums', 'aria-hidden': 'true' });
  let marked = 0;
  const sync = () => { // only the difference: a file may have thousands of lines
    const n = area.value.split('\n').length, had = nums.childElementCount;
    if (n > had) nums.append(...Array.from({ length: n - had }, (_, i) => h('div', null, String(had + i + 1))));
    for (let i = had; i > n; i--) nums.lastChild.remove();
    nums.scrollTop = area.scrollTop;
  };
  area.addEventListener('scroll', () => { nums.scrollTop = area.scrollTop; });
  area.addEventListener('input', () => { editor.mark(0); sync(); onChange(area.value); });
  const editor = {
    el: h('div', { class: 'code-editor' }, nums, area),
    get value() { return area.value; },
    set value(v) { area.value = v; editor.mark(0); sync(); },
    set readOnly(v) { area.readOnly = v; },
    mark(line) {
      if (nums.children[marked - 1]) nums.children[marked - 1].className = '';
      marked = line;
      if (nums.children[line - 1]) nums.children[line - 1].className = 'bad';
    },
    goTo(line) {
      const lines = area.value.split('\n');
      if (line < 1 || line > lines.length) return;
      const start = lines.slice(0, line - 1).join('\n').length + (line > 1 ? 1 : 0);
      area.focus({ preventScroll: true });
      area.setSelectionRange(start, start + lines[line - 1].length);
      const lh = parseFloat(getComputedStyle(area).lineHeight) || 20;
      area.scrollTop = Math.max(0, (line - 1) * lh - area.clientHeight / 3);
      area.scrollLeft = 0;
      nums.scrollTop = area.scrollTop;
    },
  };
  editor.value = value;
  return editor;
}

// Unsaved edits survive a visit to another page of the panel.
const nginxDrafts = new Map();

async function pageMirrorNginx(ctx) {
  const id = ctx.params[0];
  const base = '/mirrors/' + encodeURIComponent(id) + '/nginx';
  ctx.title('پیکربندی nginx · ' + id);
  let cfg = await GET(base + '/config');
  const m = (await loadMirrors()).find(x => x.id === id) || { id, domains: [], origin: '' };
  if (!ctx.alive) return;
  let showGenerated = false;

  const text = () => nginxDrafts.get(id) ?? cfg.config;
  const status = h('span', { class: 'row' });
  const notices = h('div', { class: 'stack' });
  const result = h('div', { role: 'status', 'aria-live': 'polite' });
  const editor = codeEditor(text(), (v) => {
    if (v === cfg.config) nginxDrafts.delete(id); else nginxDrafts.set(id, v);
    replace(result);
    sync();
  });

  const sync = () => {
    const dirty = nginxDrafts.has(id);
    replace(status,
      cfg.custom ? h('span', { class: 'badge accent' }, 'سفارشی') : h('span', { class: 'badge' }, 'خودکار'),
      dirty && h('span', { class: 'badge warn' }, 'ذخیره‌نشده'));
    saveBtn.disabled = !dirty || showGenerated;
    checkBtn.disabled = showGenerated;
    undoBtn.classList.toggle('hidden', !dirty || showGenerated);
    revertBtn.classList.toggle('hidden', !cfg.custom || showGenerated);
    compareBtn.classList.toggle('hidden', !cfg.custom && !dirty);
    compareBtn.setAttribute('aria-pressed', String(showGenerated));
    compareBtn.lastChild.textContent = showGenerated ? 'بازگشت به متن من' : 'دیدن نسخهٔ خودکار';
    replace(notices,
      cfg.outdated && h('div', { class: 'alert warn' },
        'تنظیمات این میرور یا نسخهٔ LiveMirror بعد از ویرایش شما تغییر کرده و در پیکربندی سفارشی نیامده است. با «دیدن نسخهٔ خودکار» مقایسه کنید و تغییر را دستی اضافه کنید، یا به پیکربندی خودکار برگردید.'),
      (cfg.warnings || []).map(w => h('div', { class: 'alert warn' }, NGINX_WARN_FA[w] || w)));
  };
  const reset = (next) => {
    cfg = next;
    nginxDrafts.delete(id);
    showGenerated = false;
    editor.readOnly = false;
    editor.value = cfg.config;
    sync();
  };

  const fail = (err) => {
    if (err.status === 401) return;
    const p = nginxProblem(err, cfg.file);
    replace(result, h('div', { class: 'alert bad' },
      p.line > 0 && [h('button', { class: 'link-btn', type: 'button', onclick: () => editor.goTo(p.line) }, `خط ${p.line}`), ': '],
      p.text,
      p.output && h('pre', { class: 'code wrap', css: { marginTop: '8px' } }, p.output)));
    if (p.line) { editor.mark(p.line); editor.goTo(p.line); }
  };
  const pass = (msg, check) => {
    const warn = [...(check.warnings || []).map(w => NGINX_WARN_FA[w] || w), ...(check.nginx_warnings || []).map(ltr)];
    replace(result, h('div', { class: ['alert', warn.length ? 'warn' : 'good'] }, msg,
      warn.length > 0 && h('ul', { class: 'err-list' }, warn.map(w => h('li', null, w)))));
  };

  const checkBtn = btn('بررسی syntax', { icon: 'scan', onclick: () => busy(checkBtn, async () => {
    replace(result);
    editor.mark(0);
    try { pass('پیکربندی درست است؛ هنوز ذخیره نشده', await POST(base + '/check', { nginx_config: editor.value })); }
    catch (err) { fail(err); }
  }).finally(sync) });
  const saveBtn = btn('ذخیره و اعمال', { kind: 'primary', icon: 'check', onclick: () => busy(saveBtn, async () => {
    const sent = editor.value;
    replace(result);
    editor.mark(0);
    editor.readOnly = true;
    try {
      const res = await api('PUT', base + '/config', { nginx_config: sent });
      reset(res.config);
      pass(res.nginx.changed ? 'ذخیره شد و nginx با این پیکربندی بارگذاری شد' : 'ذخیره شد', res.check);
    } catch (err) { fail(err); }
    finally { editor.readOnly = showGenerated; }
  }).finally(sync) });
  const undoBtn = btn('لغو تغییرات', { onclick: async () => {
    if (!await confirmDialog({ title: 'لغو تغییرات', ok: 'لغو شود', danger: true, body: 'تغییرات ذخیره‌نشدهٔ این صفحه پاک می‌شود' })) return;
    replace(result);
    reset(cfg);
  } });
  const compareBtn = btn('دیدن نسخهٔ خودکار', { icon: 'eye', onclick: () => {
    showGenerated = !showGenerated;
    editor.value = showGenerated ? cfg.generated : text();
    editor.readOnly = showGenerated;
    replace(result);
    sync();
  } });
  const revertBtn = btn('بازگشت به پیکربندی خودکار', { kind: 'danger', icon: 'refresh', onclick: async () => {
    if (!await confirmDialog({ title: 'بازگشت به پیکربندی خودکار', ok: 'برگردد', danger: true,
      body: 'پیکربندی سفارشی این میرور پاک می‌شود و پیکربندی ساخته‌شده از تنظیمات میرور جای آن را می‌گیرد' })) return;
    await busy(revertBtn, async () => {
      try {
        const res = await api('DELETE', base + '/config');
        reset(res.config);
        replace(result);
        toast('پیکربندی خودکار اعمال شد');
      } catch (err) { fail(err); }
    });
    sync();
  } });

  const leave = (e) => { if (nginxDrafts.has(id)) e.preventDefault(); };
  window.addEventListener('beforeunload', leave);
  ctx.onDispose(() => window.removeEventListener('beforeunload', leave));

  replace(ctx.el,
    mirrorHead(m, 'nginx'),
    h('div', { class: 'stack' }, notices,
          h('div', { class: 'editor-shell on-dark' },
            h('div', { class: 'editor-bar' }, h('span', { class: 'ltr' }, cfg.file), h('span', { class: 'spacer' }), status), editor.el),
          result,
          h('div', { class: 'form-actions' }, saveBtn, checkBtn, undoBtn, h('span', { class: 'spacer' }), compareBtn, revertBtn),
          h('p', { class: 'faint small', css: { margin: 0 } },
            'هنگام ذخیره، اول ساختار فایل و بعد کل پیکربندی سرور با ', h('code', null, 'nginx -t'),
            ' بررسی می‌شود. اگر خطایی باشد چیزی تغییر نمی‌کند. تا وقتی پیکربندی سفارشی فعال است، تغییر دامنه، مبدأ و گواهی در تنظیمات میرور خودکار وارد این فایل نمی‌شود.')));
  sync();
}

function certSection(m, f) {
  const box = h('div', { class: 'stack', css: { marginTop: '16px' } });
  const info = h('div', null, h('span', { class: 'spinner' }), ' در حال بررسی گواهی…');
  const issueBtn = btn('صدور / تمدید گواهی Let\'s Encrypt', { icon: 'lock', kind: 'primary', onclick: async () => {
    const ok = await confirmDialog({ title: 'صدور گواهی SSL', ok: 'صدور گواهی',
      body: [h('p', null, 'برای این دامنه‌ها از Let\'s Encrypt گواهی گرفته و HTTPS فعال می‌شود:'),
        h('p', null, m.domains.map(d => h('span', { class: 'chip' }, d + ' '))),
        h('p', { class: 'muted small' }, 'پیش‌نیاز: رکورد DNS همهٔ دامنه‌ها به این سرور اشاره کند و پورت 80 از اینترنت باز باشد. اگر گواهی معتبر موجود باشد، همان استفاده می‌شود. این کار ممکن است تا یک دقیقه طول بکشد.')] });
    if (!ok) return;
    await busy(issueBtn, async () => {
      try {
        const res = await POST('/mirrors/' + encodeURIComponent(m.id) + '/certificate');
        toast(m.custom_nginx ? 'گواهی صادر شد؛ مسیر آن را در پیکربندی nginx سفارشی وارد کنید' : 'گواهی صادر و HTTPS فعال شد');
        if (res.certificate) { f.cert.value = res.certificate.cert; f.key.value = res.certificate.key; }
        showCert(res.certificate);
      } catch (err) { showError(err, 'صدور گواهی ناموفق بود'); }
    });
  } });
  const showCert = (c) => {
    if (!c) { replace(info, h('span', { class: 'muted' }, 'هنوز گواهی Let\'s Encrypt برای این میرور صادر نشده است')); return; }
    const days = c.days_left;
    replace(info, h('dl', { class: 'kv' },
      h('dt', null, 'وضعیت'), h('dd', null, h('span', { class: ['badge', days > 20 ? 'good' : days > 0 ? 'warn' : 'bad'] },
        days > 0 ? `معتبر · ${fmtNum(days)} روز باقی‌مانده` : 'منقضی شده'),
      ' ', c.in_use ? h('span', { class: 'badge info' }, 'در حال استفاده') : h('span', { class: 'badge warn' }, 'هنوز روی میرور تنظیم نشده')),
      h('dt', null, 'انقضا'), h('dd', null, fmtDate(c.not_after)),
      h('dt', null, 'گواهی'), h('dd', { class: 'ltr mono' }, c.cert),
      h('dt', null, 'تمدید'), h('dd', { class: 'muted small' }, 'certbot گواهی را خودکار تمدید و nginx را بارگذاری مجدد می‌کند')));
  };
  GET('/mirrors/' + encodeURIComponent(m.id) + '/certificate')
    .then(r => showCert(r.exists ? r.certificate : null))
    .catch(e => replace(info, h('span', { class: 'err-text' }, translateError(e.message) || e.message)));
  append(box, [h('div', { class: 'section-title' }, 'گواهی Let\'s Encrypt'), info, h('div', null, issueBtn)]);
  return box;
}

function originAuthCard(m) {
  const body = h('div', null, h('span', { class: 'spinner' }), ' در حال بارگذاری…');
  const wrap = section('احراز هویت مبدأ (توکن)',
    { sub: 'برای مبدأهایی مثل CloudLinux/TuxCare که توکن را داخل مسیر می‌خواهند؛ میرور با توکن خودتان می‌گیرد' }, body);
  const render = (cfg) => {
    const on = h('input', { type: 'checkbox', checked: cfg.configured });
    const prefix = h('textarea', { class: 'input ltr', rows: 3, spellcheck: 'false',
      placeholder: 'خالی = تشخیص خودکار\nیا: /alt-php-els\n/alt-ruby-els' }, (cfg.token_prefixes || []).join('\n'));
    const seg = h('input', { class: 'input ltr', type: 'number', min: 1, max: 8, value: cfg.token_segment || 2 });
    const pub = h('textarea', { class: 'input ltr', rows: 2, spellcheck: 'false',
      placeholder: '/alt-common' }, (cfg.public_prefixes || []).join('\n'));
    const cmd = h('input', { class: 'input ltr', value: (cfg.command || []).join(' '),
      placeholder: (cfg.helper_dir || '/opt/livemirror/token-helpers') + '/cln-token.sh', spellcheck: 'false' });
    // The key is write-only: show whether one is stored, let the admin replace it.
    const key = h('input', { class: 'input ltr', type: 'password', autocomplete: 'off', spellcheck: 'false',
      placeholder: cfg.from_primary ? 'توکن را سرور اصلی می‌فرستد؛ کلید لایسنس فقط آنجاست' : cfg.has_secret ? '••••••• (تنظیم‌شده؛ برای تغییر مقدار جدید وارد کنید)' : 'کلید لایسنس (license.key)' });
    const fields = h('div', { class: 'stack', css: { marginTop: '12px' } },
      field('پیشوندهای مسیر توکن (اختیاری، هر کدام یک خط)', prefix,
        'خالی بگذارید تا قطعهٔ «جایگاه توکن» (هر مقداری باشد) خودکار توکن حساب شود — برای مبدأهایی مثل TuxCare که مسیرشان ⁧/<محصول>/<توکن>/…⁩ است'),
      h('div', { class: 'form-grid' },
        field('جایگاه توکن در مسیر (حالت خودکار)', seg, 'توکن چندمین بخش مسیر است؛ پیش‌فرض 2 یعنی ⁧/<محصول>/<توکن>/…⁩ . فقط وقتی پیشوندی نداده‌اید استفاده می‌شود.'),
        field('برنامهٔ تولید توکن', cmd, 'مسیر مطلق داخل ' + ltr(cfg.helper_dir || '/opt/livemirror/token-helpers'))),
      field('مسیرهای عمومی بدون توکن (اختیاری، حالت خودکار)', pub,
        'محصولاتی که مبدأ بدون توکن می‌دهد (مثل ⁦/alt-common⁩) خودکار شناسایی می‌شوند: میرور یک بار بدون توکن می‌پرسد و اگر 401 نگرفت، مسیر را دست نمی‌زند. اینجا می‌توانید آن‌ها را از قبل مشخص کنید'),
      field('کلید لایسنس', key, 'فقط نوشتنی؛ هیچ‌وقت در پنل یا لاگ نمایش داده نمی‌شود. به برنامهٔ تولید توکن داده می‌شود.'));
    const status = h('div', { class: 'small', css: { marginTop: '8px' } });
    if (cfg.configured && cfg.status) {
      const s = cfg.status;
      status.append(s.has_token
        ? h('span', { class: 'badge good' }, 'توکن معتبر' + (s.expires_at ? ` · تا ${fmtDate(s.expires_at)}` : ''))
        : h('span', { class: 'badge warn' }, 'توکن هنوز آماده نیست'));
      if (s.last_error) status.append(' ', h('span', { class: 'err-text' }, bidiText(s.last_error)));
    }
    const msg = h('div', { class: 'hidden', role: 'alert' });
    const save = btn('ذخیرهٔ احراز هویت مبدأ', { kind: 'primary', icon: 'check', onclick: () => busy(save, async () => {
      msg.className = 'hidden';
      try {
        const payload = { token_prefixes: prefix.value.split('\n').map(x => x.trim()).filter(Boolean), token_segment: Number(seg.value) || 2, public_prefixes: pub.value.split('\n').map(x => x.trim()).filter(Boolean), command: cmd.value.trim().split(/\s+/).filter(Boolean) };
        if (key.value) payload.secret = key.value;
        await api('PUT', '/mirrors/' + encodeURIComponent(m.id) + '/origin-auth', payload);
        toast('احراز هویت مبدأ ذخیره شد');
        load();
      } catch (err) { errorBox(msg, err); }
    }) });
    const remove = cfg.configured ? btn('غیرفعال‌سازی', { kind: 'danger', icon: 'trash', onclick: async () => {
      if (!await confirmDialog({ title: 'غیرفعال‌سازی احراز هویت مبدأ', danger: true, ok: 'غیرفعال شود',
        body: h('p', null, 'این میرور دوباره بدون توکن از مبدأ می‌گیرد و کلید لایسنس ذخیره‌شده پاک می‌شود.') })) return;
      try { await api('DELETE', '/mirrors/' + encodeURIComponent(m.id) + '/origin-auth'); toast('غیرفعال شد'); load(); }
      catch (err) { errorBox(msg, err); }
    } }) : null;
    const sync = () => { fields.classList.toggle('dim', !on.checked); fields.classList.toggle('hidden', !on.checked); save.classList.toggle('hidden', !on.checked); };
    on.addEventListener('change', sync); sync();
    replace(body,
      h('label', { class: 'check' }, on, h('b', null, 'برای این میرور فعال باشد')),
      fields, status, msg,
      h('div', { class: 'form-actions' }, save, remove));
  };
  const load = () => GET('/mirrors/' + encodeURIComponent(m.id) + '/origin-auth')
    .then(render)
    .catch(e => replace(body, h('span', { class: 'err-text' }, translateError(e.message) || e.message)));
  load();
  return wrap;
}

function prefetchCard(m) {
  const ta = h('textarea', { class: 'input ltr', rows: 5, placeholder: '/services/ioncube_14.4.0/ioncube_loaders_lin_x86-64.tar.gz', spellcheck: 'false', 'aria-label': 'مسیرها' });
  const force = h('input', { type: 'checkbox' });
  const go_ = btn('افزودن به صف', { icon: 'download', kind: 'primary', onclick: () => {
    const paths = ta.value.split('\n').map(s => s.trim()).filter(Boolean)
      .map(p => { try { const u = new URL(p); return u.pathname; } catch { return p.startsWith('/') ? p : '/' + p; } });
    if (!paths.length) { ta.focus(); return; }
    busy(go_, async () => {
      try {
        const res = await POST('/mirrors/' + encodeURIComponent(m.id) + '/prefetch', { paths, force: force.checked });
        const s = outcomeSummary(res);
        toast('درخواست ثبت شد', { detail: s.text });
        if (s.errors.length) showError(new ApiError(400, 'برخی مسیرها رد شدند', s.errors.map(e => `${e.path}: ${e.error}`).join('\n')));
        ta.value = '';
      } catch (err) { showError(err); }
    });
  } });
  return section('دانلود پیشاپیش', { sub: 'فایل‌ها قبل از اولین درخواست کاربر روی دیسک قرار می‌گیرند' },
    h('div', { class: 'stack' },
      field('مسیرها یا نشانی‌های کامل (هر خط یکی)', ta),
      h('div', { class: 'row' }, h('label', { class: 'check' }, force, 'حتی اگر فایل موجود است یا اخیراً ناموفق بوده'),
        h('span', { class: 'spacer' }), go_)));
}

// ================================================================ jobs

const JOB_ICON = { queued: ['clock', 'info'], running: ['download', 'accent'], done: ['check', 'good'], failed: ['x', 'bad'] };

async function pageJobs(ctx) {
  ctx.title('صف دانلود');
  await loadMirrors();
  if (!ctx.alive) return;
  const limit = 50;
  const st = {
    mirror: ctx.query.get('mirror') || '', status: ctx.query.get('status') || '', q: ctx.query.get('q') || '',
    offset: parseInt(ctx.query.get('offset'), 10) || 0,
  };
  const body = h('div');
  const statusSeg = segmented([['', 'همه'], ...Object.entries(STATUS).map(([k, [l]]) => [k, l])], st.status,
    (v) => { st.status = v; st.offset = 0; refresh(); }, 'وضعیت');
  const search = h('input', { class: 'input sm search ltr', type: 'search', placeholder: 'مسیر یا آی‌پی', value: st.q, 'aria-label': 'جستجو',
    oninput: debounce(() => { st.q = search.value.trim(); st.offset = 0; refresh(); }, 300) });
  const auto = h('input', { type: 'checkbox', checked: true });

  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'صف دانلود'),
      h('p', null, 'فایل‌هایی که از مبدأ گرفته می‌شوند؛ درخواست‌های تکراری در همان ردیف شمرده می‌شوند')),
    h('span', { class: 'spacer' }), statusSeg),
    card(null, { flush: true, toolbar: h('div', { class: 'toolbar' },
      mirrorSelect(st.mirror, (v) => { st.mirror = v; st.offset = 0; refresh(); }, 'همهٔ میرورها'), search,
      h('span', { class: 'spacer' }),
      h('label', { class: 'check small' }, auto, 'زنده'),
      btn('', { icon: 'refresh', size: 'sm', kind: 'ghost', title: 'به‌روزرسانی', onclick: () => refresh() })) }, body));

  const action = (ic, title, run, done) => btn('', { icon: ic, size: 'sm', kind: 'ghost', title, onclick: (e) => busy(e.currentTarget, async () => {
    try { await run(); toast(done); refresh(); } catch (err) { showError(err); }
  }) });

  const row = (j) => {
    const [ic, cls] = JOB_ICON[j.status] || ['clock', ''];
    const label = (STATUS[j.status] || [j.status])[0];
    const later = j.status === 'queued' && validDate(j.next_attempt_at) && new Date(j.next_attempt_at) > Date.now();
    const bar = j.status === 'running' && progressBar(j.bytes_done, j.bytes_total);
    if (bar) bar.classList.add('dl');
    return h('li', { class: 'item' },
      h('span', { class: ['st', cls], role: 'img', title: label, 'aria-label': label }, icon(ic)),
      h('div', null,
        h('div', { class: 'path' }, j.path),
        h('div', { class: 'meta' },
          h('span', { class: 'mono ltr', title: 'میرور' }, j.mirror_id),
          h('span', null, REASON[j.reason] || j.reason),
          j.client_ip && h('a', { class: 'mono ltr', href: '#/requests' + qs({ ip: j.client_ip }), title: 'همهٔ درخواست‌های این آی‌پی' }, j.client_ip),
          j.miss_count > 1 && h('span', null, `${fmtNum(j.miss_count)} درخواست`),
          j.attempts > 1 && h('span', null, `${fmtNum(j.attempts)} تلاش`),
          later && h('span', null, 'تلاش بعدی ' + fmtRel(j.next_attempt_at)),
          h('span', { class: 'ltr', title: 'شمارهٔ ردیف' }, '#' + j.id))),
      h('div', { class: 'side' }, bar || (j.bytes_total > 0 ? h('b', null, fmtBytes(j.bytes_total)) : null),
        h('div', { class: 'faint' }, bar ? fmtBytes(j.bytes_done) : timeEl(j.updated_at))),
      h('div', { class: 'acts' },
        (j.status === 'queued' || j.status === 'running') && action('x', 'لغو', () => POST(`/jobs/${j.id}/cancel`), 'لغو شد'),
        j.status === 'failed' && action('refresh', 'تلاش دوباره', () => POST(`/jobs/${j.id}/retry`), 'دوباره در صف قرار گرفت'),
        j.status === 'failed' && action('trash', 'حذف از صف', () => api('DELETE', `/jobs/${j.id}`), 'از صف حذف شد')),
      j.last_error && h('span', { class: 'err-text' },
        (j.http_status && !j.last_error.includes(String(j.http_status)) ? `HTTP ${j.http_status} · ` : '') + j.last_error));
  };

  const render = (data, stats) => {
    const sums = { queued: 0, running: 0, done: 0, failed: 0 };
    for (const [id, s] of Object.entries(stats.mirrors || {})) {
      if (st.mirror && st.mirror !== id) continue;
      for (const k of Object.keys(sums)) sums[k] += (s.jobs || {})[k] || 0;
    }
    for (const k of Object.keys(sums)) statusSeg.count(k, sums[k], k === 'failed');
    replace(body, data.jobs.length ? h('ul', { class: 'items' }, data.jobs.map(row)) : h('div', { class: 'empty' }, 'موردی در صف نیست'),
      data.total > limit && pager(data.total, st.offset, limit, (o) => { st.offset = o; scroller().scrollTop = 0; refresh(); }));
  };

  let seq = 0;
  const refresh = async () => {
    setQuery({ mirror: st.mirror, status: st.status, q: st.q, offset: st.offset || '' });
    const my = ++seq;
    try {
      const [data, stats] = await Promise.all([
        GET('/jobs' + qs({ mirror: st.mirror, status: st.status, q: st.q, limit, offset: st.offset })), GET('/stats')]);
      if (ctx.alive && my === seq) render(data, stats);
    } catch (e) { showError(e); }
  };
  await refresh();
  // Rows are rebuilt on refresh: leave them alone while one has the focus.
  const timer = setInterval(() => { if (auto.checked && !document.hidden && !body.contains(document.activeElement)) refresh(); }, 4000);
  ctx.onDispose(() => clearInterval(timer));
}

// ================================================================ request log

const REQ_PAGE = 100;
const REQ_KEEP = 1000; // rows kept on screen while live; older ones can be loaded again

async function pageRequests(ctx) {
  ctx.title('لاگ درخواست‌ها');
  await loadMirrors();
  const st = {};
  for (const k of ['ip', 'mirror', 'source', 'status', 'q']) st[k] = ctx.query.get(k) || '';
  const filter = () => ({ ip: st.ip, mirror: st.mirror, source: st.source, status: st.status, q: st.q });
  let cursor = 0; // newest id seen, for live updates
  let oldest = null; // id of the last row, for older pages
  let sum = null;
  let seq = 0;
  let busyLive = false;

  const ip = h('input', { class: 'input sm ltr', type: 'search', placeholder: 'آی‌پی کاربر', value: st.ip, 'aria-label': 'آی‌پی کاربر',
    spellcheck: 'false', oninput: debounce(() => { st.ip = ip.value.trim(); reload(); }, 350) });
  const setIP = (v) => { ip.value = st.ip = v; reload(); };
  const source = segmented([['', 'همه'], ['hit', 'لوکال'], ['miss', 'مبدأ']], st.source, (v) => { st.source = v; reload(); }, 'پاسخ از');
  const STATUSES = [['', 'همهٔ وضعیت‌ها'], ['ok', 'موفق (2xx و 3xx)'], ['error', 'همهٔ خطاها'], ['4xx', 'خطاهای 4xx'], ['5xx', 'خطاهای 5xx'],
    ['200', '200'], ['206', '206'], ['304', '304'], ['401', '401'], ['403', '403'], ['404', '404'], ['499', '499 (قطع توسط کاربر)'], ['502', '502'], ['503', '503'], ['504', '504']];
  // A code from a row or the URL that is not in the list still needs an option.
  const showStatus = () => {
    if (!STATUSES.some(([v]) => v === st.status)) STATUSES.push([st.status, st.status]);
    replace(status, STATUSES.map(([v, l]) => h('option', { value: v, selected: st.status === v }, l)));
  };
  const status = h('select', { class: 'input sm', 'aria-label': 'وضعیت', onchange: () => { st.status = status.value; reload(); } });
  showStatus();
  const setStatus = (v) => { st.status = String(v); showStatus(); reload(); };
  const search = h('input', { class: 'input sm search ltr', type: 'search', placeholder: 'مسیر', value: st.q, 'aria-label': 'جستجوی مسیر',
    oninput: debounce(() => { st.q = search.value.trim(); reload(); }, 350) });
  const live = h('input', { type: 'checkbox', checked: true, onchange: () => { if (live.checked) poll(); } });
  const summary = h('div', { class: 'req-summary', 'aria-live': 'off' });
  const tbody = h('tbody');
  const wrap = h('div', { class: 'table-wrap' }, h('table', { class: ['table log', state.mirrors.length < 2 && 'solo'] },
    h('thead', null, h('tr', null, ['زمان', 'پاسخ از', 'وضعیت', 'مسیر', 'میرور', 'آی‌پی کاربر', 'حجم', 'مدت']
      .map((l, i) => h('th', { scope: 'col', class: i > 5 ? 'num' : i === 4 && 'm' }, l)))), tbody));
  const empty = h('div', { class: 'empty hidden' }, 'درخواستی با این فیلتر ثبت نشده است');
  const olderBtn = btn('درخواست‌های قدیمی‌تر', { size: 'sm', onclick: () => busy(olderBtn, loadOlder) });
  const foot = h('div', { class: 'pager hidden' }, h('span', { class: 'spacer' }), olderBtn, h('span', { class: 'spacer' }));

  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'لاگ درخواست‌ها'),
      h('p', null, 'روی آی‌پی یا کد وضعیت بزنید تا فقط همان‌ها بمانند')), h('span', { class: 'spacer' }), source),
    card(null, { flush: true, toolbar: h('div', { class: 'toolbar' }, ip,
      mirrorSelect(st.mirror, (v) => { st.mirror = v; reload(); }, 'همهٔ میرورها'), status, search,
      h('span', { class: 'spacer' }), h('label', { class: 'check small' }, live, 'زنده')) }, summary, wrap, empty, foot));

  const row = (e) => {
    const day = toDate(e.at).toDateString() === new Date().toDateString();
    const tr = h('tr', { class: e.status >= 400 ? 'r-err' : e.hit && 'r-hit' },
      h('td', { class: 'nowrap', title: fmtDate(e.at) }, fmtTime(e.at),
        !day && h('span', { class: 'faint small' }, ' · ', toDate(e.at).toLocaleDateString(LOC, { month: 'short', day: 'numeric' }))),
      h('td', { class: 'nowrap' }, h('span', { class: ['from', e.hit && 'hit'], title: e.hit ? 'از دیسک همین سرور' : 'از سرور مبدأ' }, e.hit ? 'لوکال' : 'مبدأ')),
      h('td', { class: 'nowrap' }, e.status ? h('button', { type: 'button', class: ['code-btn', e.status >= 400 && 'bad'], title: 'فقط درخواست‌های با این وضعیت', onclick: () => setStatus(e.status) }, e.status) : '—'),
      h('td', { class: 'path' }, e.method && e.method !== 'GET' && h('b', null, e.method + ' '), e.path),
      h('td', { class: 'ip muted m' }, e.mirror_id),
      h('td', { class: 'ip' }, e.ip ? h('button', { type: 'button', class: 'link', title: 'فقط درخواست‌های این آی‌پی', onclick: () => setIP(e.ip) }, e.ip) : '—'),
      h('td', { class: 'num' }, e.bytes > 0 ? fmtBytes(e.bytes) : '—'),
      h('td', { class: 'num faint' }, h('span', { class: 'ltr', dir: 'ltr' }, e.duration_ms >= 1000 ? fmtNum(Math.round(e.duration_ms / 100) / 10) + ' s' : fmtNum(e.duration_ms) + ' ms')));
    tr.dataset.id = e.id;
    return tr;
  };

  const renderSummary = () => {
    if (!sum) { clear(summary); return; }
    const n = sum.hits + sum.misses;
    const part = h('i');
    part.style.transform = `scaleX(${n ? sum.hits / n : 0})`;
    replace(summary,
      h('span', null, h('b', null, fmtNum(n)), ' درخواست'),
      n > 0 && h('div', { class: 'split', role: 'img', 'aria-label': 'سهم لوکال ' + fmtPct(sum.hits / n) }, part),
      h('span', null, dot(true), h('span', { class: 'from hit' }, 'لوکال'), fmtNum(sum.hits), ' · ', fmtBytes(sum.hit_bytes)),
      h('span', null, dot(false), h('span', { class: 'from' }, 'مبدأ'), fmtNum(sum.misses), ' · ', fmtBytes(sum.miss_bytes)));
  };
  const sync = (more) => {
    oldest = tbody.lastElementChild ? Number(tbody.lastElementChild.dataset.id) : null;
    wrap.classList.toggle('hidden', !tbody.children.length);
    empty.classList.toggle('hidden', !!tbody.children.length);
    if (more !== undefined) foot.classList.toggle('hidden', !more);
  };

  async function reload() {
    setQuery(filter());
    const my = ++seq;
    try {
      const d = await GET('/requests' + qs({ ...filter(), limit: REQ_PAGE, summary: 1 }));
      if (!ctx.alive || my !== seq) return;
      cursor = d.cursor;
      sum = d.summary;
      replace(tbody, d.entries.map(row));
      renderSummary();
      sync(d.more);
    } catch (e) {
      if (!ctx.alive || my !== seq) return;
      if (/request log is disabled/.test(e.message)) {
        ctx.dispose();
        replace(ctx.el, card(null, {}, h('div', { class: 'empty' }, 'لاگ درخواست‌ها در تنظیمات سرویس خاموش است (request_log.retention)')));
        return;
      }
      showError(e);
    }
  }

  async function loadOlder() {
    if (oldest === null) return;
    const my = seq;
    try {
      const d = await GET('/requests' + qs({ ...filter(), limit: REQ_PAGE, before: String(oldest) }));
      if (!ctx.alive || my !== seq) return;
      tbody.append(...d.entries.map(row));
      sync(d.more);
    } catch (e) { showError(e); }
  }

  async function poll() {
    if (!live.checked || document.hidden || busyLive) return;
    busyLive = true;
    const my = seq;
    try {
      const d = await GET('/requests' + qs({ ...filter(), limit: 500, after: String(cursor) }));
      if (!ctx.alive || my !== seq) return;
      if (d.more) { await reload(); return; } // too much was missed (tab in background): start over
      cursor = d.cursor;
      if (!d.entries.length) return;
      for (const e of d.entries) {
        if (!sum) break;
        if (e.hit) { sum.hits++; sum.hit_bytes += e.bytes; } else { sum.misses++; sum.miss_bytes += e.bytes; }
      }
      tbody.prepend(...d.entries.map(row));
      let cut = false;
      // Do not pull rows away from someone reading further down.
      while (scroller().scrollTop < 400 && tbody.children.length > REQ_KEEP) { tbody.lastElementChild.remove(); cut = true; }
      renderSummary();
      sync(cut ? true : undefined);
    } catch { /* the connection indicator shows it; the next poll retries */ } finally { busyLive = false; }
  }

  await reload();
  const timer = setInterval(poll, 2000);
  ctx.onDispose(() => clearInterval(timer));
}

// ================================================================ files

// Columns of the file manager: [sort key, label, class, first direction].
const FILE_COLS = [['path', 'نام', '', 'asc'], ['size', 'حجم', 'num', 'desc'], ['hits', 'بازدید', 'num', 'desc'],
  ['access', 'آخرین دسترسی', '', 'desc'], ['recent', 'دریافت', '', 'desc'], ['check', 'بازبینی بعدی', '', 'asc']];

// pageFiles is the file manager. Folders show one directory at a time; the
// flat view and a search list every file below the open directory.
async function pageFiles(ctx) {
  ctx.title('فایل‌ها');
  const fixed = ctx.params[0]; // opened from inside a mirror
  await loadMirrors();
  if (!state.mirrors.length) {
    replace(ctx.el, card(null, {}, h('div', { class: 'empty' }, 'ابتدا یک میرور بسازید')));
    return;
  }
  if (fixed && !state.mirrors.some(m => m.id === fixed)) { go('/mirrors'); return; }
  const limit = 100;
  const cleanDir = (d) => { const t = (d || '').replace(/^\/+|\/+$/g, ''); return t ? `/${t}/` : '/'; };
  const st = {
    mirror: fixed || ctx.query.get('mirror') || state.mirrors[0].id, dir: cleanDir(ctx.query.get('dir')),
    view: ['all', 'locked'].includes(ctx.query.get('view')) ? ctx.query.get('view') : '', sort: ctx.query.get('sort') || 'path', order: ctx.query.get('order') || '',
    q: ctx.query.get('q') || '', offset: parseInt(ctx.query.get('offset'), 10) || 0,
  };
  if (!FILE_COLS.some(c => c[0] === st.sort)) st.sort = 'path';
  if (!state.mirrors.some(m => m.id === st.mirror)) st.mirror = state.mirrors[0].id;
  const selected = new Set(), edited = new Set(); // paths
  const body = h('div');
  const pathbar = h('div', { class: 'pathbar' });
  const bulk = h('div', { class: 'toolbar hidden' });
  const search = h('input', { class: 'input sm search', type: 'search', placeholder: 'جستجو در این پوشه', value: st.q, 'aria-label': 'جستجو در این پوشه',
    oninput: debounce(() => { st.q = search.value.trim(); st.offset = 0; refresh(); }, 300) });
  const views = segmented([['', 'پوشه‌ها'], ['all', 'همهٔ فایل‌ها'], ['locked', 'قفل‌شده‌ها']], st.view, (v) => { st.view = v; st.offset = 0; selected.clear(); refresh(); }, 'نمایش');
  const toolbar = h('div', null,
    h('div', { class: 'toolbar' },
      !fixed && mirrorSelect(st.mirror, (v) => { st.mirror = v; open('/'); }),
      views,
      search, h('span', { class: 'spacer' }),
      btn('', { icon: 'refresh', size: 'sm', title: 'به‌روزرسانی', onclick: () => refresh() })),
    pathbar, bulk);

  const params = (over) => {
    const v = { ...st, ...over };
    return { mirror: fixed ? '' : v.mirror, dir: v.dir === '/' ? '' : v.dir, view: v.view, sort: v.sort === 'path' ? '' : v.sort,
      order: v.order, q: v.q, offset: v.offset || '' };
  };
  // open enters a folder in place; the back button leaves it again.
  const open = (dir, view = st.view) => {
    Object.assign(st, { dir, view, q: '', offset: 0 });
    views.set(view);
    search.value = '';
    selected.clear();
    setQuery(params(), true);
    scroller().scrollTop = 0;
    return refresh();
  };
  const dirLink = (dir, cls, kids, view = st.view) => h('a', { class: cls, href: '#' + parseHash().path + qs(params({ dir, view, q: '', offset: 0 })),
    onclick: (e) => { if (e.ctrlKey || e.metaKey || e.shiftKey || e.button) return; e.preventDefault(); open(dir, view); } }, kids);
  const reconcileBtn = btn('همگام‌سازی با دیسک', { icon: 'scan', onclick: () => busy(reconcileBtn, async () => {
    try {
      const r = await POST('/mirrors/' + encodeURIComponent(st.mirror) + '/reconcile');
      dialog({ title: 'همگام‌سازی پایگاه داده با دیسک', body: h('dl', { class: 'kv' },
        h('dt', null, 'فایل‌های بررسی‌شده'), h('dd', null, fmtNum(r.scanned)),
        h('dt', null, 'اضافه‌شده'), h('dd', null, fmtNum(r.added)),
        h('dt', null, 'به‌روزشده'), h('dd', null, fmtNum(r.updated)),
        h('dt', null, 'حذف‌شده از فهرست'), h('dd', null, fmtNum(r.removed)),
        h('dt', null, 'حجم کل'), h('dd', null, fmtBytes(r.bytes))) });
      refresh();
    } catch (e) { showError(e); }
  }) });

  const purgeBtn = btn('حذف همهٔ فایل‌های کش', { icon: 'trash', kind: 'danger', onclick: async () => {
    const id = st.mirror;
    if (!await confirmDialog({ title: 'حذف همهٔ فایل‌های کش ' + id, danger: true, ok: 'همه حذف شوند',
      body: h('p', null, 'همهٔ فایل‌های ذخیره‌شدهٔ این میرور از دیسک پاک می‌شوند. هر فایل با اولین درخواست کاربر دوباره از مبدأ گرفته می‌شود. فایل‌های قفل‌شده و تنظیمات میرور دست نمی‌خورند. این کار برگشت ندارد') })) return;
    busy(purgeBtn, async () => {
      try {
        const r = await POST('/mirrors/' + encodeURIComponent(id) + '/purge');
        toast(`${fmtNum(r.deleted)} فایل حذف شد · ${fmtBytes(r.bytes)}` + (r.locked ? ` · ${fmtNum(r.locked)} فایل قفل‌شده ماند` : '') + (r.skipped ? ` · ${fmtNum(r.skipped)} مورد رد شد` : ''));
        refresh();
      } catch (e) { showError(e); }
    });
  } });

  const mirror = () => state.mirrors.find(m => m.id === st.mirror);

  replace(ctx.el,
    fixed ? mirrorHead(mirror(), 'files', reconcileBtn, purgeBtn)
      : h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'فایل‌ها'),
        h('p', null, 'آنچه روی دیسک این سرور ذخیره شده است')),
      h('span', { class: 'spacer' }), reconcileBtn, purgeBtn),
    card(null, { flush: true, toolbar }, body));

  const act = async (kind, paths) => {
    if (kind === 'delete') {
      const ok = await confirmDialog({ title: 'حذف فایل', danger: true, ok: 'حذف شود',
        body: `${fmtNum(paths.length)} فایل از دیسک حذف می‌شود. با درخواست بعدی کاربر، دوباره از مبدأ دریافت خواهند شد.` });
      if (!ok) return;
    }
    if (kind === 'refresh' && !await confirmLosingEdits(paths.filter(p => edited.has(p)).length, 'دانلود دوباره', 'نسخهٔ مبدأ جای متن ویرایش‌شدهٔ شما را می‌گیرد')) return;
    try {
      const res = kind === 'delete'
        ? await POST('/mirrors/' + encodeURIComponent(st.mirror) + '/files/delete', { paths })
        : await POST('/mirrors/' + encodeURIComponent(st.mirror) + '/files/refresh', { paths, check_only: kind === 'check' });
      const s = outcomeSummary(res);
      toast(res.every(r => r.outcome === 'kept_locked') ? 'قفل است؛ کاری انجام نشد' : kind === 'delete' ? 'حذف انجام شد' : kind === 'check' ? 'بازبینی زمان‌بندی شد' : 'برای دانلود دوباره در صف قرار گرفت', { detail: s.text });
      if (s.errors.length) showError(new ApiError(400, 'برخی موارد ناموفق بودند', s.errors.map(e => `${e.path}: ${e.error}`).join('\n')));
      selected.clear();
      refresh();
    } catch (e) { showError(e); }
  };

  const setLock = async (paths, lock) => {
    if (!lock && !await confirmLosingEdits(paths.filter(p => edited.has(p)).length, 'باز کردن قفل', 'با بازبینی بعدی، نسخهٔ مبدأ جای متن ویرایش‌شدهٔ شما را می‌گیرد')) return;
    try {
      const s = outcomeSummary(await POST('/mirrors/' + encodeURIComponent(st.mirror) + '/files/' + (lock ? 'lock' : 'unlock'), { paths }));
      if (s.errors.length < paths.length) {
        toast(lock ? 'قفل شد' : 'قفل باز شد', { detail: lock
          ? 'دیگر خودکار بازبینی، به‌روز یا حذف نمی‌شود. برای به‌روزرسانی، خودتان «دانلود دوباره» را بزنید.'
          : 'از این به بعد مثل بقیهٔ فایل‌ها خودکار بازبینی می‌شود.' });
      }
      if (s.errors.length) showError(new ApiError(400, 'برخی موارد ناموفق بودند', s.errors.map(e => `${e.path}: ${e.error}`).join('\n')));
      selected.clear();
      refresh();
    } catch (e) { showError(e); }
  };

  const renderBulk = () => {
    bulk.classList.toggle('hidden', !selected.size);
    replace(bulk, h('b', null, `${fmtNum(selected.size)} مورد انتخاب شده`), h('span', { class: 'spacer' }),
      btn('بازبینی فوری', { size: 'sm', icon: 'clock', onclick: () => act('check', [...selected]) }),
      btn('دانلود دوباره', { size: 'sm', icon: 'refresh', onclick: () => act('refresh', [...selected]) }),
      btn('قفل', { size: 'sm', icon: 'lock', onclick: () => setLock([...selected], true) }),
      btn('باز کردن قفل', { size: 'sm', icon: 'unlock', onclick: () => setLock([...selected], false) }),
      btn('حذف', { size: 'sm', icon: 'trash', kind: 'danger', onclick: () => act('delete', [...selected]) }),
      btn('لغو انتخاب', { size: 'sm', kind: 'ghost', onclick: () => { selected.clear(); refresh(); } }));
  };

  const renderPath = (summary) => {
    const parts = st.dir.split('/').filter(Boolean);
    const crumb = (label, dir, last) => last ? h('b', { 'aria-current': 'location' }, label) : dirLink(dir, null, label);
    replace(pathbar,
      h('nav', { class: 'crumbs', 'aria-label': 'مسیر پوشه' },
        crumb([icon('server'), st.mirror], '/', !parts.length),
        parts.map((p, i) => [h('i', { 'aria-hidden': 'true' }, '/'), crumb(p, '/' + parts.slice(0, i + 1).join('/') + '/', i === parts.length - 1)])),
      h('span', { class: 'sum' }, summary));
  };

  const sortHead = ([key, label, cls, first]) => {
    const on = st.sort === key;
    const dir = on ? st.order || first : null;
    return { cls, sort: dir, label: h('button', { type: 'button', class: ['sort', on && 'on', dir === 'asc' && 'asc'], onclick: () => {
      const next = on ? (dir === 'asc' ? 'desc' : 'asc') : first;
      st.sort = key; st.order = next === first ? '' : next; st.offset = 0;
      refresh();
    } }, label, icon('up')) };
  };

  const dash = () => h('span', { class: 'faint' }, '—');
  const render = (data, flat) => {
    const m = mirror();
    const boxes = [];
    const all = h('input', { type: 'checkbox', 'aria-label': 'انتخاب همهٔ فایل‌ها', onchange: () => {
      for (const b of boxes) { b.checked = all.checked; if (all.checked) selected.add(b.value); else selected.delete(b.value); }
      renderBulk();
    } });
    const folders = flat ? [] : data.folders;
    const rows = folders.map(d => h('tr', null,
      h('td', { class: 'sel' }),
      h('td', { class: 'fname' }, dirLink(d.path, 'entry dir', [icon('folder'), h('span', { class: 'n' }, d.name)]),
        h('span', { class: 'sub' }, `${fmtNum(d.files)} فایل`)),
      h('td', { class: 'num' }, fmtBytes(d.bytes)),
      h('td', { class: 'num' }, fmtNum(d.hits)),
      h('td', null, d.last_access_at ? timeEl(d.last_access_at) : dash()),
      h('td', null, timeEl(d.fetched_at)),
      h('td', null, dash()),
      h('td')));
    if (!flat && st.dir !== '/') {
      rows.unshift(h('tr', null, h('td', { class: 'sel' }),
        h('td', { class: 'fname', colspan: 7 }, dirLink(cleanDir(st.dir.split('/').slice(0, -2).join('/')), 'entry up', [icon('up'), 'پوشهٔ بالاتر']))));
    }
    for (const f of data.files) {
      const cut = f.path.lastIndexOf('/') + 1;
      const cb = h('input', { type: 'checkbox', value: f.path, checked: selected.has(f.path), 'aria-label': 'انتخاب ' + f.path,
        onchange: () => { if (cb.checked) selected.add(f.path); else selected.delete(f.path); all.checked = boxes.every(b => b.checked); renderBulk(); } });
      boxes.push(cb);
      if (f.edited_at) edited.add(f.path); else edited.delete(f.path);
      const noEdit = f.size > MAX_EDIT ? 'بزرگ‌تر از 512 KiB است و در پنل ویرایش نمی‌شود' : BINARY_EXT.test(f.path) ? 'فایل متنی نیست' : '';
      const url = mirrorURL(m, f.path);
      rows.push(h('tr', null,
        h('td', { class: 'sel' }, cb),
        h('td', { class: 'fname' }, h('span', { class: 'entry' }, icon('file'), h('span', { class: 'n' }, f.path.slice(cut))),
          flat && dirLink(f.path.slice(0, cut), 'sub in', f.path.slice(0, cut), ''),
          f.edited_at && h('span', { class: 'sub', title: fmtDate(f.edited_at) }, 'ویرایش‌شده، ' + fmtRel(f.edited_at)),
          f.check_error && h('span', { class: 'err-text' }, 'بازبینی: ' + f.check_error)),
        h('td', { class: 'num' }, fmtBytes(f.size)),
        h('td', { class: 'num' }, fmtNum(f.hits)),
        h('td', null, f.last_access_at ? timeEl(f.last_access_at) : dash()),
        h('td', null, timeEl(f.fetched_at)),
        h('td', null, f.locked_at ? h('span', { class: 'badge accent', title: 'قفل از ' + fmtDate(f.locked_at) }, icon('lock'), 'قفل')
          : f.next_check_at ? timeEl(f.next_check_at) : h('span', { class: 'faint' }, 'هرگز')),
        h('td', { class: 'actions' },
          url && h('a', { href: url, target: '_blank', rel: 'noopener noreferrer', class: 'btn sm ghost icon', title: 'باز کردن فایل' }, icon('external')),
          btn('', { icon: 'edit', size: 'sm', kind: 'ghost', title: noEdit || 'ویرایش', disabled: !!noEdit,
            onclick: () => go(`/mirrors/${encodeURIComponent(st.mirror)}/files/edit`, { path: f.path }) }),
          btn('', { icon: f.locked_at ? 'unlock' : 'lock', size: 'sm', kind: 'ghost', title: f.locked_at ? 'باز کردن قفل' : 'قفل کردن: بدون بازبینی و به‌روزرسانی خودکار',
            onclick: () => setLock([f.path], !f.locked_at) }),
          btn('', { icon: 'refresh', size: 'sm', kind: 'ghost', title: 'دانلود دوباره', onclick: () => act('refresh', [f.path]) }),
          btn('', { icon: 'trash', size: 'sm', kind: 'ghost', title: f.locked_at ? 'برای حذف، اول قفل را باز کنید' : 'حذف', disabled: !!f.locked_at, onclick: () => act('delete', [f.path]) }))));
    }
    all.checked = boxes.length > 0 && boxes.every(b => b.checked);
    const total = flat ? data.total : data.folder_count + data.file_count;
    const empty = st.view === 'locked' ? 'فایل قفل‌شده‌ای اینجا نیست. با دکمهٔ قفل کنار هر فایل، نسخهٔ فعلی آن ثابت می‌ماند' : st.q ? 'فایلی با این مشخصات در این پوشه یافت نشد' : st.dir === '/' ? 'هنوز فایلی برای این میرور ذخیره نشده است' : 'این پوشه خالی است';
    renderPath(flat ? `${fmtNum(total)} فایل`
      : [data.folder_count && `${fmtNum(data.folder_count)} پوشه`, `${fmtNum(data.tree_files)} فایل`, fmtBytes(data.tree_bytes)].filter(Boolean).join(' · '));
    replace(body, table([{ label: boxes.length ? all : '', cls: 'sel' }, ...FILE_COLS.map(sortHead), { label: '' }], total ? rows : [], empty),
      total > limit && pager(total, st.offset, limit, (o) => { st.offset = o; scroller().scrollTop = 0; refresh(); }));
    renderBulk();
  };

  let seq = 0;
  const refresh = async () => {
    setQuery(params());
    const my = ++seq;
    const flat = !!(st.view || st.q);
    const p = { dir: st.dir, sort: st.sort, order: st.order, limit, offset: st.offset, locked: st.view === 'locked' ? 1 : '' };
    try {
      const data = flat ? await GET('/files' + qs({ ...p, mirror: st.mirror, q: st.q }))
        : await GET('/mirrors/' + encodeURIComponent(st.mirror) + '/files' + qs(p));
      if (ctx.alive && my === seq) render(data, flat);
    } catch (e) { showError(e); }
  };
  await refresh();
}

// Files the server refuses to edit anyway; it decides about all others.
const MAX_EDIT = 512 * 1024;
const BINARY_EXT = /\.(rpm|drpm|deb|udeb|apk|gz|tgz|xz|txz|bz2|tbz2?|zst|lz4|lzma|zip|7z|rar|tar|zck|iso|img|qcow2|vmdk|bin|exe|msi|dll|so|o|a|jar|war|whl|gem|phar|db|sqlite|png|jpe?g|gif|webp|ico|woff2?|ttf|otf|eot|pdf|mp[34])$/i;

async function confirmLosingEdits(n, title, text) {
  return !n || confirmDialog({ title, ok: title, danger: true, body: text + (n > 1 ? ` (${fmtNum(n)} فایل)` : '') });
}

// Unsaved edits by mirror and path: { text, base }, base being the version
// they started from.
const fileDrafts = new Map();

// pageFileEdit edits one stored text file.
async function pageFileEdit(ctx) {
  const id = ctx.params[0], path = ctx.query.get('path') || '', key = id + '\n' + path;
  const base = '/mirrors/' + encodeURIComponent(id) + '/files';
  const cut = path.lastIndexOf('/') + 1;
  ctx.title(path.slice(cut) + ' · ' + id);
  const m = (await loadMirrors()).find(x => x.id === id);
  if (!m) { go('/mirrors'); return; }
  const folder = '#' + base + qs({ dir: cut > 1 ? path.slice(0, cut) : '' });
  const back = h('a', { class: 'btn', href: folder }, icon('folder'), 'بازگشت به پوشه');
  const load = () => GET(base + '/content' + qs({ path }));
  let doc;
  try { doc = await load(); } catch (e) {
    if (e.status === 401 || !ctx.alive) return;
    const why = e.status === 404 ? 'این فایل دیگر روی دیسک نیست' : translateError(e.message) || e.message;
    replace(ctx.el, mirrorHead(m, 'files', back), h('div', { class: 'alert bad' }, h('span', { class: 'ltr' }, path), ': ', why));
    return;
  }
  if (!ctx.alive) return;

  // A textarea only knows \n: remember what the file uses and put it back.
  let saved, eol, mixed;
  const take = (d) => {
    doc = d;
    saved = d.content.replace(/\r\n?/g, '\n');
    const other = /[\r\n]/.test(d.content.replace(/\r\n/g, ''));
    eol = d.content.includes('\r\n') && !other ? '\r\n' : '\n';
    mixed = d.content.includes('\r') && other;
  };
  take(doc);

  const status = h('span', { class: 'row' });
  const notices = h('div', { class: 'stack' });
  const result = h('div', { role: 'status', 'aria-live': 'polite' });
  const editor = codeEditor(fileDrafts.get(key)?.text ?? saved, (v) => {
    if (v === saved) fileDrafts.delete(key); else fileDrafts.set(key, { text: v, base: fileDrafts.get(key)?.base || doc.sha256 });
    replace(result);
    sync();
  }, 'متن فایل ' + path);

  const sync = () => {
    const dirty = fileDrafts.has(key), f = doc.file;
    replace(status,
      f.locked_at && h('span', { class: 'badge accent', title: 'قفل از ' + fmtDate(f.locked_at) }, icon('lock'), 'قفل'),
      f.edited_at && h('span', { class: 'badge', title: fmtDate(f.edited_at) }, 'ویرایش‌شده'),
      dirty && h('span', { class: 'badge warn' }, 'ذخیره‌نشده'));
    saveBtn.disabled = !dirty;
    undoBtn.classList.toggle('hidden', !dirty);
    originBtn.classList.toggle('hidden', !f.edited_at);
    replace(notices, mixed && h('div', { class: 'alert warn' }, 'پایان خط‌های این فایل یکدست نیست؛ با ذخیره، همه به شکل لینوکس (LF) درمی‌آیند'));
  };
  const reset = (d) => {
    fileDrafts.delete(key);
    if (!ctx.alive) return;
    take(d);
    editor.value = saved;
    replace(result);
    sync();
  };

  // The file on disk is not the one this text started from.
  const conflict = () => {
    const mine = btn('ذخیرهٔ متن من به‌جای آن', { size: 'sm', kind: 'danger', onclick: () => busy(mine, async () => {
      try { fileDrafts.set(key, { text: editor.value, base: (await load()).sha256 }); } catch (e) { showError(e); return; }
      await save();
    }) });
    const theirs = btn('کنار گذاشتن متن من و دیدن نسخهٔ فعلی', { size: 'sm', onclick: () => busy(theirs, async () => {
      try { reset(await load()); } catch (e) { showError(e); }
    }) });
    replace(result, h('div', { class: 'alert warn' }, 'این فایل بعد از باز شدن در ویرایشگر عوض شده است و چیزی ذخیره نشد.',
      h('div', { class: 'row', css: { marginTop: '8px' } }, theirs, mine)));
  };

  const save = async () => {
    const draft = fileDrafts.get(key);
    if (!draft) return;
    const body = { path, content: draft.text.replace(/\n/g, eol), base_sha256: draft.base };
    replace(result);
    if (new Blob([JSON.stringify(body)]).size > 1000 * 1000) { // the server reads at most 1 MiB
      replace(result, h('div', { class: 'alert bad' }, 'متن بزرگ‌تر از آن است که در پنل ذخیره شود'));
      return;
    }
    editor.readOnly = true;
    try {
      reset(await api('PUT', base + '/content', body));
      toast('ذخیره شد', { detail: 'کاربران از همین حالا این نسخه را می‌گیرند. فایل قفل ماند تا بازبینی خودکار آن را عوض نکند.' });
    } catch (e) {
      if (e.status === 401) return;
      if (/changed since/.test(e.message)) conflict();
      else replace(result, h('div', { class: 'alert bad' }, 'ذخیره نشد: ', translateError(e.message) || e.message));
    } finally { editor.readOnly = false; }
  };

  const saveBtn = btn('ذخیره', { kind: 'primary', icon: 'check', onclick: () => busy(saveBtn, save).finally(sync) });
  const undoBtn = btn('لغو تغییرات', { onclick: async () => {
    if (!await confirmDialog({ title: 'لغو تغییرات', ok: 'لغو شود', danger: true, body: 'تغییرات ذخیره‌نشدهٔ این صفحه پاک می‌شود' })) return;
    try { reset(await load()); } catch (e) { showError(e); }
  } });
  const originBtn = btn('برگرداندن نسخهٔ مبدأ', { kind: 'danger', icon: 'refresh', onclick: async () => {
    if (!await confirmDialog({ title: 'برگرداندن نسخهٔ مبدأ', ok: 'برگردد', danger: true,
      body: 'فایل دوباره از مبدأ دانلود می‌شود و جای متن ویرایش‌شده را می‌گیرد. قفل فایل می‌ماند.' })) return;
    try {
      const s = outcomeSummary(await POST(base + '/refresh', { paths: [path] }));
      if (s.errors.length) { showError(new ApiError(400, s.errors[0].error)); return; }
      fileDrafts.delete(key);
      toast('برای دانلود دوباره در صف قرار گرفت');
      if (ctx.alive) location.hash = folder;
    } catch (e) { showError(e); }
  } });

  const onKey = (e) => {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.code === 'KeyS') { e.preventDefault(); if (!document.querySelector('dialog[open]')) saveBtn.click(); }
  };
  const leave = (e) => { if (fileDrafts.has(key)) e.preventDefault(); };
  document.addEventListener('keydown', onKey);
  window.addEventListener('beforeunload', leave);
  ctx.onDispose(() => { document.removeEventListener('keydown', onKey); window.removeEventListener('beforeunload', leave); });

  replace(ctx.el, mirrorHead(m, 'files', back),
    h('div', { class: 'stack' }, notices,
      h('div', { class: 'editor-shell on-dark' },
        h('div', { class: 'editor-bar' }, h('span', { class: 'ltr path' }, path), h('span', { class: 'spacer' }), status), editor.el),
      result,
      h('div', { class: 'form-actions' }, saveBtn, undoBtn, h('span', { class: 'spacer' }), originBtn),
      h('p', { class: 'faint small', css: { margin: 0 } },
        'فایل بعد از ذخیره قفل می‌شود و تا وقتی خودتان آن را دوباره دانلود نکنید همین متن می‌ماند. اگر مخزن، checksum یا امضای این فایل را جای دیگری منتشر کرده باشد (مثل فایل‌های داخل repodata)، yum و apt نسخهٔ ویرایش‌شده را رد می‌کنند.')));
  sync();
}

// ================================================================ events & audit

const LEVEL_CLS = { DEBUG: '', INFO: 'info', WARN: 'warn', ERROR: 'bad' };

async function pageEvents(ctx) {
  ctx.title('رویدادها');
  const st = { level: ctx.query.get('level') || 'info', q: ctx.query.get('q') || '' };
  const body = h('div');
  const lvl = segmented([['info', 'همه'], ['warn', 'هشدار و خطا'], ['error', 'فقط خطا']], st.level, (v) => { st.level = v; refresh(); }, 'سطح');
  const search = h('input', { class: 'input sm search ltr', type: 'search', placeholder: 'متن پیام', value: st.q, 'aria-label': 'جستجو',
    oninput: debounce(() => { st.q = search.value.trim(); refresh(); }, 300) });
  const auto = h('input', { type: 'checkbox', checked: true });
  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'رویدادها'),
      h('p', null, 'آخرین رویدادهای سرویس از زمان راه‌اندازی (حداکثر 3000 مورد در حافظه). گزارش کامل در journalctl -u livemirror.'))),
    card(null, { flush: true, toolbar: h('div', { class: 'toolbar' }, lvl, search, h('span', { class: 'spacer' }),
      h('label', { class: 'check small' }, auto, 'زنده'),
      btn('', { icon: 'refresh', size: 'sm', title: 'به‌روزرسانی', onclick: () => refresh() })) }, body));

  const render = (list) => {
    replace(body, table([{ label: 'زمان' }, { label: 'سطح' }, { label: 'پیام' }, { label: 'جزئیات' }],
      list.map(e => h('tr', null,
        h('td', { class: 'nowrap', title: fmtDate(e.time) }, fmtTime(e.time)),
        h('td', null, h('span', { class: ['badge lvl', LEVEL_CLS[e.level]] }, e.level)),
        h('td', { class: 'ltr' }, e.msg),
        h('td', { class: 'attrs' }, Object.entries(e.attrs || {}).map(([k, v], i) => [i ? '  ' : '', h('b', null, k), '=',
          typeof v === 'object' ? JSON.stringify(v) : String(v)])))),
      'رویدادی ثبت نشده است'));
  };
  let seq = 0;
  const refresh = async () => {
    setQuery({ level: st.level === 'info' ? '' : st.level, q: st.q });
    const my = ++seq;
    try {
      const list = await GET('/logs' + qs({ level: st.level, q: st.q, limit: 500 }));
      if (ctx.alive && my === seq) render(list);
    } catch (e) { showError(e); }
  };
  await refresh();
  const timer = setInterval(() => { if (auto.checked && !document.hidden) refresh(); }, 3000);
  ctx.onDispose(() => clearInterval(timer));
}

async function pageAudit(ctx) {
  ctx.title('گزارش ممیزی');
  const limit = 50;
  let offset = parseInt(ctx.query.get('offset'), 10) || 0;
  const body = h('div');
  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'گزارش ممیزی'),
      h('p', null, 'همهٔ ورودها و تغییراتی که از پنل یا خط فرمان انجام شده است'))),
    card(null, { flush: true }, body));
  const refresh = async () => {
    setQuery({ offset: offset || '' });
    const data = await GET('/audit' + qs({ limit, offset }));
    if (!ctx.alive) return;
    replace(body, table([{ label: 'زمان' }, { label: 'نتیجه' }, { label: 'عملیات' }, { label: 'هدف' }, { label: 'جزئیات' }, { label: 'IP' }],
      data.entries.map(e => h('tr', null,
        h('td', { class: 'nowrap' }, fmtDate(e.at)),
        h('td', null, e.ok ? h('span', { class: 'badge good' }, 'موفق') : h('span', { class: 'badge bad' }, 'ناموفق')),
        h('td', { class: 'ltr mono' }, e.target && e.action.endsWith(' ' + e.target) ? e.action.slice(0, -e.target.length - 1) : e.action),
        h('td', { class: 'ltr mono' }, e.target),
        h('td', { class: 'attrs' }, e.detail),
        h('td', { class: 'ltr mono' }, e.ip))), 'رویدادی ثبت نشده است'),
    pager(data.total, offset, limit, (o) => { offset = o; refresh().catch(showError); }));
  };
  await refresh();
}

// ================================================================ alerts & health

const MASK = '••••••••';
const SEV = { critical: ['بحرانی', 'bad'], warning: ['هشدار', 'warn'], info: ['اطلاع', 'info'] };
const SEV_ORDER = ['info', 'warning', 'critical'];
const ALERT_STATUS = { firing: ['فعال', 'bad running'], resolved: ['برطرف شد', 'good'], event: ['رویداد', 'info'] };
const RULE_FA = {
  disk_low: 'کمبود فضای دیسک', job_failures: 'خطای پی‌درپی دانلودها', origin_down: 'قطع دسترسی به مبدأ',
  queue_backlog: 'انباشت صف دانلود', cert_expiry: 'نزدیک شدن انقضای گواهی SSL', nginx_failed: 'خطای اعمال پیکربندی nginx',
  node_down: 'قطع ارتباط با Node', node_problem: 'مشکل در یک Node', node_added: 'اضافه شدن Node',
  daemon_start: 'راه‌اندازی سرویس', backup_failed: 'شکست پشتیبان‌گیری از دیتابیس', test: 'پیام آزمایشی',
};
const CH_TYPE = { telegram: 'تلگرام', email: 'ایمیل', webhook: 'وب‌هوک' };
const DELIVERY_KIND = { firing: 'شروع هشدار', repeat: 'یادآوری', resolved: 'برطرف شد', event: 'رویداد', test: 'آزمایشی' };

const ALERT_ERR_FA = [
  [/destination changed: enter the token\/password\/secret again/, 'مقصد کانال تغییر کرده است؛ توکن/رمز/کلید را دوباره وارد کنید.'],
  [/a valid bot token is required/, 'توکن ربات تلگرام لازم است'],
  [/chat id is required/, 'شناسهٔ چت لازم است (عددی مثل -1001234567890 یا ‎@channel)'],
  [/id must be 1-32 lowercase letters/, 'شناسهٔ کانال: 1 تا 32 نویسهٔ کوچک لاتین، عدد، - یا _'],
  [/duplicate channel id/, 'شناسهٔ کانال تکراری است'],
  [/proxy must be an http/, 'پروکسی باید با http://، https:// یا socks5:// شروع شود'],
  [/smtp_host is required/, 'نام سرور SMTP لازم است (فقط نام میزبان)'],
  [/from must be an e-mail address/, 'نشانی فرستنده باید یک ایمیل معتبر باشد'],
  [/to needs 1 to 20 addresses/, 'دست‌کم یک و حداکثر 20 گیرنده لازم است'],
  [/invalid recipient/, 'نشانی گیرنده نامعتبر است'],
  [/username is required with a password/, 'همراه رمز SMTP، نام کاربری هم لازم است'],
  [/^url: must be an http/, 'نشانی وب‌هوک باید با http:// یا https:// شروع شود'],
  [/api_url: must be an http/, 'نشانی API تلگرام باید با http:// یا https:// شروع شود'],
  [/invalid header/, 'سربرگ HTTP نامعتبر است'],
  [/repeat_interval must be 0/, 'فاصلهٔ یادآوری باید 0 (هرگز) یا دست‌کم 5m باشد'],
  [/free_percent must be between/, 'درصد فضای آزاد باید بین 0 و 100 باشد'],
  [/quota_percent must be between/, 'درصد سهمیه باید بین 1 و 1000 باشد'],
  [/job_failures needs/, 'خطای دانلودها: تعداد دست‌کم 1 و بازهٔ زمانی دست‌کم 1m'],
  [/origin_down needs/, 'قطع مبدأ: تعداد 1 تا 100 و فاصلهٔ بررسی دست‌کم 10s'],
  [/origin_down.path must start with/, 'مسیر بررسی مبدأ باید با / شروع شود'],
  [/queue_backlog needs/, 'انباشت صف: تعداد دست‌کم 1 و سن دست‌کم 1m'],
  [/cert_expiry.days must be between/, 'روزهای مانده به انقضا باید بین 1 و 90 باشد'],
  [/invalid duration/, 'مدت زمان نامعتبر است (نمونه: 30m، 6h، 2d)'],
];

// alertErrors turns the joined validation errors of the alerts API into a list.
function alertErrors(msg) {
  return String(msg || '').split('\n').filter(Boolean).map(line => {
    for (const [re, fa] of ALERT_ERR_FA) if (re.test(line)) {
      const ch = /^channel "([^"]+)"/.exec(line);
      return (ch ? `کانال ${ltr(ch[1])}: ` : '') + fa;
    }
    return line;
  });
}

function errorBox(el, err) {
  el.className = 'alert bad';
  const lines = alertErrors(err.message);
  replace(el, lines.length > 1 ? h('ul', { class: 'err-list' }, lines.map(l => h('li', null, l))) : lines[0] || err.message);
}

function sevBadge(s) {
  const [l, c] = SEV[s] || [s, ''];
  return h('span', { class: ['badge', c] }, l);
}

function sevSelect(value, label) {
  return h('select', { class: 'input sm', 'aria-label': label || 'شدت', value },
    SEV_ORDER.map(s => h('option', { value: s, selected: s === value }, SEV[s][0])));
}

function alertStatusBadge(a) {
  const [l, c] = ALERT_STATUS[a.status] || [a.status, ''];
  return h('span', { class: ['badge', c] }, l);
}

// Sidebar badge with the number of firing alerts.
function updateAlertBadge(n) {
  state.alerts = n || 0;
  const el = document.getElementById('nav-alerts');
  if (!el) return;
  el.textContent = fmtNum(state.alerts);
  el.classList.toggle('hidden', !state.alerts);
}

function alertItem(a) {
  return h('div', { class: 'alert-item' }, h('span', { class: ['st', (SEV[a.severity] || [])[1]] }, icon('bell')), h('div', null,
    h('div', { class: 'alert-item-head' }, sevBadge(a.severity), h('b', null, bidiText(a.title)),
      a.status !== 'firing' && alertStatusBadge(a)),
    a.message && h('div', { class: 'msg' }, bidiText(a.message)),
    h('div', { class: 'meta' },
      h('span', null, RULE_FA[a.rule] || a.rule),
      a.subject && !a.rule.startsWith('node_') && h('span', { class: 'chip' }, a.subject),
      h('span', null, 'از ', timeEl(a.started_at)),
      h('span', null, a.notifications ? `${fmtNum(a.notifications)} اعلان ارسال شد` : 'هنوز اعلانی ارسال نشده'),
      a.last_notified_at && h('span', null, 'آخرین اعلان ', timeEl(a.last_notified_at)))));
}

// Origin probes and certificate expiry per mirror.
function healthTable(list) {
  return table([{ label: 'میرور' }, { label: 'مبدأ' }, { label: 'زمان پاسخ', cls: 'num' }, { label: 'آخرین بررسی' }, { label: 'گواهی SSL' }],
    list.map(m => {
      const p = m.probe, c = m.certificate;
      let st;
      if (!m.enabled) st = h('span', { class: 'badge' }, 'غیرفعال');
      else if (!p) st = h('span', { class: 'badge' }, 'بررسی نشده');
      else if (p.up) st = h('span', { class: 'badge good' }, 'در دسترس');
      else st = h('span', { class: 'badge bad' }, p.consecutive_failures > 1 ? `خطا (${fmtNum(p.consecutive_failures)} بار پیاپی)` : 'خطا');
      let cert;
      if (!c) cert = h('span', { class: 'faint' }, 'بدون HTTPS');
      else if (c.error) cert = [h('span', { class: 'badge warn' }, 'نامشخص'), h('span', { class: 'err-text' }, c.error)];
      else {
        const d = c.days_left;
        const cls = d <= 7 ? 'bad' : d <= 21 ? 'warn' : 'good';
        cert = [h('span', { class: ['badge', cls] }, d <= 0 ? 'منقضی شده' : `${fmtNum(d)} روز مانده`), ' ',
          h('span', { class: 'faint small nowrap' }, new Date(c.not_after).toLocaleDateString(LOC, { dateStyle: 'medium' }))];
      }
      return h('tr', null,
        h('td', null, h('b', null, m.id)),
        h('td', null, st, h('span', { class: 'faint small ltr-block' }, p ? p.url : m.origin),
          p && p.error && h('span', { class: 'err-text' }, p.error),
          p && !p.up && p.down_since && h('span', { class: 'faint small' }, 'قطع از ', timeEl(p.down_since))),
        h('td', { class: 'num' }, p && p.checked_at ? ltr(`${p.latency_ms} ms${p.http_status ? ' · ' + p.http_status : ''}`) : '—'),
        h('td', null, p ? timeEl(p.checked_at) : '—'),
        h('td', null, cert));
    }), 'میروری تعریف نشده است');
}

// healthCard polls /monitor and offers a "check now" button.
// On the dashboard the health card answers "is anything wrong?": four facts
// and only the mirrors that need attention; the full table is one click away.
function healthFacts(list) {
  const on = list.filter(m => m.enabled);
  const probed = on.filter(m => m.probe);
  const up = probed.filter(m => m.probe.up);
  const down = probed.length - up.length;
  const slow = up.reduce((a, m) => (!a || m.probe.latency_ms > a.probe.latency_ms ? m : a), null);
  const certs = on.filter(m => m.certificate && !m.certificate.error);
  const soon = certs.reduce((a, m) => (!a || m.certificate.days_left < a.certificate.days_left ? m : a), null);
  const fact = (label, value, note, cls) => h('div', null, h('div', { class: 'label' }, label),
    h('div', { class: ['value', cls] }, value, note && h('small', { class: 'ltr' }, note)));
  return h('div', { class: 'facts' },
    fact('مبدأهای در دسترس', `${fmtNum(up.length)} از ${fmtNum(on.length)}`, probed.length < on.length && `${fmtNum(on.length - probed.length)} بررسی‌نشده`),
    fact('مبدأ قطع', fmtNum(down), null, down ? 'bad' : null),
    fact('کندترین پاسخ', slow ? ltr(`${slow.probe.latency_ms} ms`) : '—', slow && slow.id),
    fact('زودترین انقضای گواهی', soon ? `${fmtNum(soon.certificate.days_left)} روز` : '—', soon && soon.id,
      soon && (soon.certificate.days_left <= 7 ? 'bad' : soon.certificate.days_left <= 21 ? 'warn' : null)));
}
function healthIssues(list) {
  return list.filter(m => m.enabled && ((m.probe && !m.probe.up) ||
    (m.certificate && (m.certificate.error || m.certificate.days_left <= 21))));
}
function healthCard(ctx, compact) {
  const body = h('div', null, h('div', { class: 'empty' }, h('span', { class: 'spinner' })));
  let last = null, showAll = false;
  const render = (list) => {
    last = list;
    if (!compact) { replace(body, healthTable(list)); return; }
    const issues = healthIssues(list);
    const rows = showAll ? list : issues;
    replace(body, healthFacts(list),
      rows.length ? healthTable(rows) : null,
      list.length ? h('div', { class: 'pager' },
        showAll ? `همهٔ ${fmtNum(list.length)} میرور` : issues.length ? `${fmtNum(issues.length)} میرور نیاز به رسیدگی دارد` : 'همهٔ مبدأها و گواهی‌ها سالم‌اند',
        h('span', { class: 'spacer' }),
        btn(showAll ? 'فقط موارد مشکل‌دار' : `نمایش همهٔ ${fmtNum(list.length)} میرور`, { size: 'sm', kind: 'ghost',
          onclick: () => { showAll = !showAll; render(last); } })) : null);
  };
  const checkBtn = btn('بررسی اکنون', { size: 'sm', icon: 'refresh', onclick: () => busy(checkBtn, async () => {
    try {
      const list = await POST('/monitor/check');
      if (ctx.alive) render(list);
      toast('بررسی مبدأها و گواهی‌ها انجام شد');
    } catch (e) { showError(e); }
  }) });
  ctx.poll(async () => {
    const list = await GET('/monitor');
    if (ctx.alive) render(list);
  }, 30000);
  return card('سلامت مبدأها و گواهی‌ها', { flush: true, actions: checkBtn }, body);
}

async function pageAlerts(ctx) {
  ctx.title('هشدارها');
  const TABS = [['active', 'هشدارهای فعال'], ['history', 'تاریخچه'], ['channels', 'کانال‌های اعلان'], ['rules', 'قوانین']];
  const tab = TABS.some(([k]) => k === ctx.query.get('tab')) ? ctx.query.get('tab') : 'active';
  const statusLine = h('p');
  const muteBox = h('div', { class: 'row' });
  const tabCount = h('span', { class: 'count hidden' });
  const body = h('div', { class: 'stack' });
  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'هشدارها'), statusLine), h('span', { class: 'spacer' }), muteBox),
    h('div', { class: 'tabs', role: 'tablist' }, TABS.map(([k, l]) => h('button', {
      type: 'button', role: 'tab', 'aria-selected': k === tab ? 'true' : 'false',
      onclick: () => go('/alerts', k === 'active' ? null : { tab: k }),
    }, l, k === 'active' && tabCount))),
    body);

  const mute = (d) => async (e) => busy(e.currentTarget, async () => {
    try {
      const r = await POST('/alerts/mute', { duration: d });
      toast(r.muted_until ? 'اعلان‌ها تا ' + fmtDate(r.muted_until) + ' بی‌صدا شد' : 'اعلان‌ها دوباره فعال شد');
      summary.now();
    } catch (err) { showError(err); }
  });

  let firingList = null;
  const renderHead = (s) => {
    const muted = s.muted_until && new Date(s.muted_until) > new Date();
    replace(statusLine,
      s.firing ? `${fmtNum(s.firing)} هشدار فعال` : 'همه‌چیز عادی است',
      ' · ', s.channels ? `${fmtNum(s.channels)} کانال اعلان` : 'هیچ کانال اعلانی تعریف نشده',
      !s.notifications_enabled && [' · ', h('span', { class: 'badge warn' }, 'ارسال اعلان خاموش است')],
      muted && [' · ', h('span', { class: 'badge warn' }, 'بی‌صدا تا ', fmtDate(s.muted_until))]);
    replace(muteBox, muted
      ? btn('لغو بی‌صدا', { icon: 'bell', onclick: mute('0') })
      : h('div', { class: 'btn-group', role: 'group', 'aria-label': 'بی‌صدا کردن اعلان‌ها' },
        h('span', { class: 'muted small group-label' }, icon('bellOff'), 'بی‌صدا:'),
        btn('1 ساعت', { size: 'sm', onclick: mute('1h') }),
        btn('6 ساعت', { size: 'sm', onclick: mute('6h') }),
        btn('24 ساعت', { size: 'sm', onclick: mute('24h') })));
    tabCount.textContent = fmtNum(s.firing);
    tabCount.classList.toggle('hidden', !s.firing);
    updateAlertBadge(s.firing);
    if (firingList) {
      replace(firingList, s.alerts.length
        ? s.alerts.map(alertItem)
        : h('div', { class: 'empty' }, icon('check'), h('div', null, 'هیچ هشدار فعالی وجود ندارد')));
    }
  };
  const summary = ctx.poll(async () => {
    const s = await GET('/alerts?status=firing&limit=100');
    if (ctx.alive) renderHead(s);
  }, 10000);

  if (tab === 'active') {
    firingList = h('div', { class: 'alert-list' }, h('div', { class: 'empty' }, h('span', { class: 'spinner' })));
    append(body, [
      card('هشدارهای فعال', { flush: true, sub: 'با برطرف شدن مشکل، هشدار خودکار بسته می‌شود' }, firingList),
      healthCard(ctx),
    ]);
  } else if (tab === 'history') {
    await alertHistory(ctx, body);
  } else if (tab === 'channels') {
    await alertChannels(ctx, body);
  } else {
    await alertRules(ctx, body);
  }
}

async function alertHistory(ctx, body) {
  const limit = 50;
  let offset = parseInt(ctx.query.get('offset'), 10) || 0;
  let status = ctx.query.get('status') || 'all';
  const list = h('div');
  const sel = h('select', { class: 'input sm', 'aria-label': 'وضعیت', onchange: () => { status = sel.value; offset = 0; load(); } },
    [['all', 'همه'], ['firing', 'فعال'], ['resolved', 'برطرف‌شده'], ['event', 'رویدادها']].map(([v, l]) => h('option', { value: v, selected: v === status }, l)));
  append(body, [card(null, { flush: true, toolbar: h('div', { class: 'toolbar' }, sel, h('span', { class: 'spacer' }),
    btn('', { icon: 'refresh', size: 'sm', title: 'به‌روزرسانی', onclick: () => load() })) }, list)]);
  const load = async () => {
    setQuery({ tab: 'history', status: status === 'all' ? '' : status, offset: offset || '' });
    try {
      const r = await GET('/alerts' + qs({ status, limit, offset }));
      if (!ctx.alive) return;
      replace(list, table([{ label: 'وضعیت' }, { label: 'شدت' }, { label: 'هشدار' }, { label: 'شروع' }, { label: 'مدت' }, { label: 'اعلان', cls: 'num' }],
        r.alerts.map(a => h('tr', null,
          h('td', null, alertStatusBadge(a)),
          h('td', null, sevBadge(a.severity)),
          h('td', null, h('b', null, bidiText(a.title)), a.subject && !a.rule.startsWith('node_') && [' ', h('span', { class: 'chip' }, a.subject)],
            a.message && h('div', { class: 'msg small muted' }, bidiText(a.message))),
          h('td', null, timeEl(a.started_at)),
          h('td', { class: 'nowrap' }, a.status === 'event' ? '—'
            : fmtSeconds(((a.resolved_at ? new Date(a.resolved_at) : new Date()) - new Date(a.started_at)) / 1000)),
          h('td', { class: 'num' }, fmtNum(a.notifications)))),
        'هشداری ثبت نشده است'),
      r.total > limit && pager(r.total, offset, limit, (o) => { offset = o; load(); }));
    } catch (e) { showError(e); }
  };
  await load();
}

// ---- channels

function channelDest(c) {
  if (c.type === 'telegram') return c.chat_id;
  if (c.type === 'email') return (c.to || []).join(', ');
  if (c.type === 'webhook') { try { return new URL(c.url).host; } catch { return c.url; } }
  return '';
}

async function alertChannels(ctx, body) {
  let cfg = await GET('/alerts/config');
  if (!ctx.alive) return;
  const listBox = h('div');
  const delBox = h('div');
  const delSel = h('select', { class: 'input sm', 'aria-label': 'کانال', onchange: () => loadDeliveries() });
  const warn = h('div', { class: 'hidden' });

  const save = async (channels) => {
    const next = Object.assign({}, cfg, { channels });
    delete next.muted_until;
    cfg = await api('PUT', '/alerts/config', next);
    render();
  };

  const testChannel = (c) => (e) => busy(e.currentTarget, async () => {
    try {
      const r = await POST('/alerts/test', { channel_id: c.id });
      if (r.ok) toast('پیام آزمایشی به «' + c.name + '» ارسال شد');
      else toast('ارسال پیام آزمایشی ناموفق بود', { error: true, detail: (alertErrors(r.error)[0] || r.error) });
      loadDeliveries();
    } catch (err) { showError(err); }
  });

  const edit = async (c) => {
    const res = await channelDialog(c, cfg.channels.filter(x => !c || x.id !== c.id).map(x => x.id), save, cfg.channels);
    if (res) { toast(c ? 'کانال ذخیره شد' : 'کانال افزوده شد'); loadDeliveries(); }
  };

  const render = () => {
    warn.className = cfg.enabled ? 'hidden' : 'alert warn';
    warn.textContent = 'ارسال اعلان‌ها در تب «قوانین» خاموش است؛ هشدارها ثبت می‌شوند ولی پیامی ارسال نمی‌شود.';
    replace(listBox, cfg.channels.length ? table(
      [{ label: 'نام' }, { label: 'نوع' }, { label: 'مقصد' }, { label: 'حداقل شدت' }, { label: 'وضعیت' }, { label: '' }],
      cfg.channels.map(c => h('tr', null,
        h('td', null, h('b', null, c.name), ' ', h('span', { class: 'faint small ltr' }, c.id)),
        h('td', null, CH_TYPE[c.type] || c.type),
        h('td', { class: 'ltr' }, channelDest(c)),
        h('td', null, sevBadge(c.min_severity), c.min_severity !== 'critical' && h('span', { class: 'faint small' }, ' و بالاتر')),
        h('td', null, c.enabled ? h('span', { class: 'badge good' }, 'فعال') : h('span', { class: 'badge' }, 'غیرفعال')),
        h('td', { class: 'actions' },
          btn('ارسال آزمایشی', { size: 'sm', icon: 'send', onclick: testChannel(c) }),
          btn('', { size: 'sm', kind: 'ghost', icon: 'edit', title: 'ویرایش', onclick: () => edit(c) }),
          btn('', { size: 'sm', kind: 'ghost', icon: 'trash', title: 'حذف', onclick: async () => {
            if (!await confirmDialog({ title: 'حذف کانال ' + c.name, danger: true, ok: 'حذف شود',
              body: 'از این پس هیچ اعلانی به این کانال ارسال نمی‌شود' })) return;
            try { await save(cfg.channels.filter(x => x.id !== c.id)); toast('کانال حذف شد'); } catch (err) { showError(err); }
          } }))))) : h('div', { class: 'empty' },
      h('p', null, 'هنوز کانالی برای ارسال اعلان تعریف نشده است'),
      h('p', { class: 'faint small' }, 'هشدارها در هر حال ثبت و در همین صفحه نمایش داده می‌شوند؛ با افزودن کانال، به تلگرام، ایمیل یا وب‌هوک هم ارسال می‌شوند.'),
      btn('افزودن کانال', { kind: 'primary', icon: 'plus', onclick: () => edit(null) })));
    const cur = delSel.value;
    replace(delSel, h('option', { value: '' }, 'همهٔ کانال‌ها'),
      cfg.channels.map(c => h('option', { value: c.id, selected: c.id === cur }, c.name)));
  };

  const loadDeliveries = async () => {
    try {
      const list = await GET('/alerts/deliveries' + qs({ channel: delSel.value, limit: 100 }));
      if (!ctx.alive) return;
      replace(delBox, table([{ label: 'زمان' }, { label: 'کانال' }, { label: 'نوع' }, { label: 'عنوان' }, { label: 'نتیجه' }],
        list.map(d => h('tr', null,
          h('td', null, timeEl(d.at)),
          h('td', null, d.channel_name || d.channel_id),
          h('td', null, DELIVERY_KIND[d.kind] || d.kind),
          h('td', null, bidiText(d.title)),
          h('td', null, d.ok ? h('span', { class: 'badge good' }, 'ارسال شد') : h('span', { class: 'badge bad' }, 'ناموفق'),
            d.attempts > 1 && h('span', { class: 'faint small' }, ` (${fmtNum(d.attempts)} تلاش)`),
            d.error && h('span', { class: 'err-text' }, d.error)))),
        'هنوز پیامی ارسال نشده است'));
    } catch (e) { showError(e); }
  };

  render();
  append(body, [warn,
    card('کانال‌های اعلان', { flush: true, sub: 'هر هشدار به همهٔ کانال‌های فعالی ارسال می‌شود که حداقل شدتشان را دارد',
      actions: btn('افزودن کانال', { size: 'sm', icon: 'plus', kind: 'primary', onclick: () => edit(null) }) }, listBox),
    card('پیام‌های ارسال‌شده', { flush: true, toolbar: h('div', { class: 'toolbar' }, delSel, h('span', { class: 'spacer' }),
      btn('', { icon: 'refresh', size: 'sm', title: 'به‌روزرسانی', onclick: () => loadDeliveries() })) }, delBox)]);
  await loadDeliveries();
}

// channelDialog edits one channel (c = null adds one). save(channels) stores
// the whole list; the dialog stays open and shows the error if it fails.
function channelDialog(c, otherIDs, save, all) {
  const isNew = !c;
  c = c || { id: '', name: '', type: 'telegram', enabled: true, min_severity: 'warning', smtp_tls: 'starttls' };
  const inp = (value, attrs = {}) => h('input', Object.assign({ class: 'input ltr', value: value ?? '', spellcheck: 'false' }, attrs));
  const secret = (value, label) => {
    const stored = value === MASK;
    return { stored, el: h('input', { class: 'input ltr', type: 'password', autocomplete: 'new-password', 'aria-label': label, spellcheck: 'false',
      placeholder: stored ? 'ذخیره‌شده؛ برای تغییر مقدار جدید وارد کنید' : '' }) };
  };
  const suggestID = (type) => {
    let i = 1;
    while (otherIDs.includes(`${type}-${i}`)) i++;
    return `${type}-${i}`;
  };
  const f = {
    name: h('input', { class: 'input', value: c.name || '', maxlength: 64, placeholder: 'مثلاً گروه مدیران' }),
    id: inp(c.id || suggestID(c.type), { disabled: !isNew, pattern: '[a-z0-9][a-z0-9_-]*', maxlength: 32 }),
    type: h('select', { class: 'input', disabled: !isNew, value: c.type },
      Object.entries(CH_TYPE).map(([k, l]) => h('option', { value: k, selected: k === c.type }, l))),
    sev: sevSelect(c.min_severity || 'warning', 'حداقل شدت'),
    enabled: h('input', { type: 'checkbox', checked: c.enabled }),
    token: secret(c.bot_token, 'توکن ربات'),
    chat: inp(c.chat_id, { placeholder: '-1001234567890' }),
    apiURL: inp(c.api_url && c.api_url !== 'https://api.telegram.org' ? c.api_url : '', { placeholder: 'https://api.telegram.org' }),
    proxy: inp(c.proxy, { placeholder: 'socks5://127.0.0.1:1080' }),
    whProxy: inp(c.proxy, { placeholder: 'http://127.0.0.1:3128' }),
    host: inp(c.smtp_host, { placeholder: 'smtp.example.com' }),
    port: inp(c.smtp_port || '', { type: 'number', min: 1, max: 65535, placeholder: '587' }),
    tls: h('select', { class: 'input', value: c.smtp_tls || 'starttls' },
      [['starttls', 'STARTTLS (پورت 587)'], ['tls', 'TLS (پورت 465)'], ['none', 'بدون رمزنگاری (پورت 25)']].map(([v, l]) => h('option', { value: v, selected: v === (c.smtp_tls || 'starttls') }, l))),
    user: inp(c.username, { autocomplete: 'off' }),
    pass: secret(c.password, 'رمز SMTP'),
    from: inp(c.from, { placeholder: 'livemirror@example.com' }),
    to: inp((c.to || []).join(', '), { placeholder: 'admin@example.com, ops@example.com' }),
    url: inp(c.url, { placeholder: 'https://hooks.example.com/livemirror' }),
    wsecret: secret(c.secret, 'کلید امضا'),
    headers: h('textarea', { class: 'input ltr', rows: 3, spellcheck: 'false', placeholder: 'Authorization: Bearer abc123' }),
  };
  f.headers.value = Object.entries(c.headers || {}).map(([k, v]) => `${k}: ${v}`).join('\n');
  if (isNew) f.type.addEventListener('change', () => { f.id.value = suggestID(f.type.value); sync(); });

  const sections = {
    telegram: h('div', { class: 'form-grid' },
      field('توکن ربات', f.token.el, 'از ‎@BotFather بگیرید؛ ربات را به گروه/کانال اضافه کنید.'),
      field('شناسهٔ چت', f.chat, 'شناسهٔ عددی گروه/کاربر یا ‎@نام‌کانال'),
      field('نشانی API (اختیاری)', f.apiURL, 'برای سرورهایی که به api.telegram.org دسترسی ندارند، نشانی یک واسط (relay) را وارد کنید.'),
      field('پروکسی (اختیاری)', f.proxy, 'http://، https:// یا socks5://')),
    email: h('div', { class: 'form-grid' },
      field('سرور SMTP', f.host),
      field('پورت', f.port, 'خالی = پیش‌فرض نوع اتصال'),
      field('نوع اتصال', f.tls),
      field('نام کاربری', f.user),
      field('رمز عبور', f.pass.el),
      field('فرستنده', f.from),
      field('گیرندگان', f.to, 'با ویرگول جدا کنید', { full: true })),
    webhook: h('div', { class: 'form-grid' },
      field('نشانی (URL)', f.url, 'یک درخواست POST با بدنهٔ JSON ارسال می‌شود', { full: true }),
      field('کلید امضا (اختیاری)', f.wsecret.el, 'سربرگ X-LiveMirror-Signature = HMAC-SHA256 روی «timestamp.body».'),
      field('پروکسی (اختیاری)', f.whProxy),
      field('سربرگ‌های اضافه', f.headers, 'هر خط: Name: value', { full: true })),
  };
  const sync = () => {
    for (const [k, el] of Object.entries(sections)) el.classList.toggle('hidden', k !== f.type.value);
  };
  sync();

  const msg = h('div', { class: 'hidden', role: 'alert' });
  const collect = () => {
    const type = f.type.value;
    const sec = (s) => s.el.value === '' && s.stored ? MASK : s.el.value.trim();
    const out = { id: f.id.value.trim(), name: f.name.value.trim(), type, enabled: f.enabled.checked, min_severity: f.sev.value };
    if (type === 'telegram') Object.assign(out, { bot_token: sec(f.token), chat_id: f.chat.value.trim(), api_url: f.apiURL.value.trim(), proxy: f.proxy.value.trim() });
    if (type === 'email') Object.assign(out, { smtp_host: f.host.value.trim(), smtp_port: parseInt(f.port.value, 10) || 0, smtp_tls: f.tls.value,
      username: f.user.value.trim(), password: sec(f.pass), from: f.from.value.trim(), to: f.to.value.split(/[\s,;]+/).filter(Boolean) });
    if (type === 'webhook') {
      const headers = {};
      for (const line of f.headers.value.split('\n')) {
        const i = line.indexOf(':');
        if (i > 0) headers[line.slice(0, i).trim()] = line.slice(i + 1).trim();
      }
      Object.assign(out, { url: f.url.value.trim(), secret: sec(f.wsecret), proxy: f.whProxy.value.trim(), headers });
    }
    return out;
  };

  return dialog({ title: isNew ? 'افزودن کانال اعلان' : 'ویرایش کانال ' + c.name, wide: true, body: [
    h('div', { class: 'form-grid' },
      field('نام', f.name),
      field('شناسه', f.id, isNew ? 'برای CLI: livemirror alerts test <شناسه>' : 'قابل تغییر نیست'),
      field('نوع', f.type),
      field('حداقل شدت برای ارسال', f.sev),
      h('div', { class: 'full' }, h('label', { class: 'check' }, f.enabled, 'کانال فعال باشد'))),
    h('div', { class: 'section-title sep' }, 'تنظیمات اتصال'),
    Object.values(sections),
    !isNew && h('p', { class: 'faint small' }, 'مقادیر محرمانه نمایش داده نمی‌شوند. اگر مقصد (سرور، نشانی یا پروکسی) را تغییر دهید، باید آن‌ها را دوباره وارد کنید.'),
    msg,
  ], actions: (close) => {
    const saveBtn = btn('ذخیره', { kind: 'primary', icon: 'check', onclick: () => busy(saveBtn, async () => {
      msg.className = 'hidden';
      const ch = collect();
      const list = isNew ? [...all, ch] : all.map(x => x.id === c.id ? ch : x);
      try { await save(list); close(true); } catch (err) { errorBox(msg, err); }
    }) });
    const testBtn = btn('ارسال آزمایشی', { icon: 'send', onclick: () => busy(testBtn, async () => {
      msg.className = 'hidden';
      try {
        const r = await POST('/alerts/test', { channel: collect() });
        if (r.ok) { msg.className = 'alert good'; msg.textContent = 'پیام آزمایشی ارسال شد. (تنظیمات هنوز ذخیره نشده است.)'; }
        else errorBox(msg, new Error(r.error));
      } catch (err) { errorBox(msg, err); }
    }) });
    return [saveBtn, testBtn, btn('انصراف', { onclick: () => close(false) })];
  } });
}

// ---- rules

async function alertRules(ctx, body) {
  const cfg = await GET('/alerts/config');
  if (!ctx.alive) return;
  const R = cfg.rules;
  const num = (v, attrs = {}) => h('input', Object.assign({ class: 'input ltr sm', type: 'number', value: v }, attrs));
  const txt = (v, attrs = {}) => h('input', Object.assign({ class: 'input ltr sm', value: v ?? '', spellcheck: 'false' }, attrs));
  const g = {
    enabled: h('input', { type: 'checkbox', checked: cfg.enabled }),
    repeat: txt(cfg.repeat_interval, { placeholder: '6h' }),
    resolved: h('input', { type: 'checkbox', checked: cfg.send_resolved }),
  };
  const ruleCtl = {};
  const block = (name, desc, ...params) => {
    const r = R[name];
    const en = h('input', { type: 'checkbox', checked: r.enabled, 'aria-label': 'فعال' });
    const sev = sevSelect(r.severity);
    ruleCtl[name] = { en, sev };
    const paramsBox = params.length ? h('div', { class: 'form-grid compact' }, params) : null;
    const sync = () => { if (paramsBox) paramsBox.classList.toggle('dim', !en.checked); sev.disabled = !en.checked; };
    en.addEventListener('change', sync);
    sync();
    return h('div', { class: 'rule-block' },
      h('div', { class: 'rule-block-head' }, h('label', { class: 'check' }, en, h('b', null, RULE_FA[name])),
        h('span', { class: 'spacer' }), h('span', { class: 'faint small' }, 'شدت:'), sev),
      h('p', null, desc), paramsBox);
  };
  const p = {
    free: num(R.disk_low.free_percent, { min: 0, max: 99, step: 'any' }),
    freeGB: num(R.disk_low.free_gb || 0, { min: 0, step: 'any' }),
    quota: num(R.disk_low.quota_percent, { min: 1, max: 1000, step: 'any' }),
    failCount: num(R.job_failures.count, { min: 1 }),
    failWindow: txt(R.job_failures.window, { placeholder: '15m' }),
    downFailures: num(R.origin_down.failures, { min: 1, max: 100 }),
    downInterval: txt(R.origin_down.interval, { placeholder: '1m' }),
    downPath: txt(R.origin_down.path, { placeholder: '/' }),
    backlogCount: num(R.queue_backlog.count, { min: 1 }),
    backlogAge: txt(R.queue_backlog.age, { placeholder: '30m' }),
    certDays: num(R.cert_expiry.days, { min: 1, max: 90 }),
  };
  const msg = h('div', { class: 'hidden', role: 'alert' });
  const saveBtn = btn('ذخیرهٔ تنظیمات', { kind: 'primary', icon: 'check', type: 'submit' });
  const form = h('form', { class: 'fsecs', novalidate: true, onsubmit: (e) => {
    e.preventDefault();
    msg.className = 'hidden';
    const rules = {};
    for (const [name, c] of Object.entries(ruleCtl)) rules[name] = Object.assign({}, R[name], { enabled: c.en.checked, severity: c.sev.value });
    const n = (el) => Number(el.value);
    Object.assign(rules.disk_low, { free_percent: n(p.free), free_gb: n(p.freeGB), quota_percent: n(p.quota) });
    Object.assign(rules.job_failures, { count: n(p.failCount), window: p.failWindow.value.trim() });
    Object.assign(rules.origin_down, { failures: n(p.downFailures), interval: p.downInterval.value.trim(), path: p.downPath.value.trim() || '/' });
    Object.assign(rules.queue_backlog, { count: n(p.backlogCount), age: p.backlogAge.value.trim() });
    Object.assign(rules.cert_expiry, { days: n(p.certDays) });
    const next = Object.assign({}, cfg, { enabled: g.enabled.checked, repeat_interval: g.repeat.value.trim() || '0',
      send_resolved: g.resolved.checked, rules });
    delete next.muted_until;
    busy(saveBtn, async () => {
      try {
        await api('PUT', '/alerts/config', next);
        toast('تنظیمات هشدار ذخیره شد');
        msg.className = 'hidden';
      } catch (err) { errorBox(msg, err); }
    });
  } },
  section('ارسال اعلان', { sub: 'هشدارها در هر حال ارزیابی و در پنل ثبت می‌شوند' },
    h('div', { class: 'form-grid' },
      h('div', { class: 'full' }, h('label', { class: 'check' }, g.enabled, 'ارسال اعلان به کانال‌ها فعال باشد')),
      field('یادآوری هشدار ادامه‌دار هر', g.repeat, 'اگر مشکل برطرف نشود، پس از این مدت دوباره اعلان ارسال می‌شود (0 = هرگز؛ حداقل 5m).'),
      h('div', { class: 'align-end' }, h('label', { class: 'check' }, g.resolved, 'اعلان «برطرف شد» هم ارسال شود')))),
  section('قوانین', { sub: 'هر قانون با شدت خودش به کانال‌هایی ارسال می‌شود که آن شدت را می‌پذیرند' },
    h('div', { class: 'rule-list' },
      block('disk_low', 'فضای آزاد فایل‌سیستم میرور کم شود یا مصرف از سهمیهٔ تعیین‌شده بگذرد. با رسیدن به هر کدام از دو آستانهٔ فضای آزاد هشدار داده می‌شود؛ 0 یعنی آن آستانه خاموش است.',
        field('فضای آزاد کمتر از (٪)', p.free, '0 = خاموش'), field('یا فضای آزاد کمتر از (گیگابایت)', p.freeGB, '0 = خاموش؛ برای دیسک‌های بزرگ مناسب‌تر از درصد'),
        field('مصرف سهمیه دست‌کم (٪)', p.quota)),
      block('job_failures', 'تعداد دانلودهای ناموفق یک میرور در بازهٔ زمانی از حد بگذرد',
        field('تعداد خطا', p.failCount), field('در بازهٔ', p.failWindow)),
      block('origin_down', 'درخواست HEAD به مبدأ پیاپی ناموفق شود (خطای شبکه یا کد 5xx)',
        field('تعداد خطای پیاپی', p.downFailures), field('فاصلهٔ بررسی', p.downInterval), field('مسیر بررسی', p.downPath)),
      block('queue_backlog', 'تعداد کارهای منتظر در صف یا مدت انتظار قدیمی‌ترین آن‌ها از حد بگذرد',
        field('تعداد کار در صف', p.backlogCount), field('یا انتظار بیش از', p.backlogAge)),
      block('cert_expiry', 'تا انقضای گواهی HTTPS یک میرور کمتر از این تعداد روز مانده باشد',
        field('روز مانده به انقضا', p.certDays)),
      block('node_down', 'یک Node چند بار پشت سر هم پاسخ ندهد. کاربرانی که به آن می‌رسند شاید سرویس نگیرند.'),
      block('node_problem', 'پیکربندی یا گواهی روی یک Node اعمال نشود، یا خود Node هشداری داشته باشد.'),
      block('node_added', 'نصب یک Node جدید تمام شود.'),
      block('nginx_failed', 'آزمون یا بارگذاری پیکربندی nginx شکست بخورد (پیکربندی قبلی بازگردانده می‌شود).'),
      block('daemon_start', 'سرویس LiveMirror (دوباره) راه‌اندازی شود؛ برای آگاهی از ری‌استارت‌های ناخواسته.'),
      block('backup_failed', 'پشتیبان خودکار دیتابیس (روزانه) نوشته نشود'))),
  msg,
  h('div', { class: 'savebar' }, saveBtn));
  append(body, [form]);
}

// ================================================================ nodes

// A node is a second server that carries the same mirrors. The pages draw what
// really happens: a rack that fills up unit by unit, a temporary SSH cable that
// is cut after the installation, and the encrypted channel that replaces it.

// id: [title, unit of the rack it fills]
const NODE_STEPS = {
  connect: ['اتصال به سرور', 0],
  check: ['بررسی سیستم‌عامل و منابع', 0],
  upload: ['دریافت بستهٔ نصب', 1],
  packages: ['نصب nginx و پیش‌نیازها', 1],
  install: ['نصب هستهٔ میرور', 2],
  channel: ['ساخت کانال امن بین دو سرور', 3],
  close: ['بستن SSH و فراموش کردن رمز', 3],
  certs: ['کپی گواهی‌های SSL', 4],
  config: ['کپی میرورها و پیکربندی nginx', 5],
  verify: ['آزمون نهایی', 5],
};
const NODE_STEP_IDS = Object.keys(NODE_STEPS);
const RACK = ['سیستم‌عامل', 'nginx و بسته‌ها', 'هستهٔ میرور', 'کانال امن', 'گواهی‌های SSL', 'میرورها'];
const NODE_STATE = {
  online: ['آنلاین', 'good'], offline: ['قطع', 'bad'], connecting: ['در حال اتصال', 'info'],
  installing: ['در حال نصب', 'info'], failed: ['نصب ناتمام', 'bad'],
};
const calmMotion = matchMedia('(prefers-reduced-motion: reduce)');

const nodePath = (id) => '/nodes/' + encodeURIComponent(id);
const nodeText = (s) => bidiText(s);
function nodeError(err) { return (err.body && err.body.code && err.message) || translateError(err.message) || err.message; }

// stepsOf fills the gaps of an installation that went on later: a joined node
// has passed everything before the last step that is known.
function stepsOf(n) {
  const list = (n.setup && n.setup.steps || []).map(s => Object.assign({}, s));
  const last = list.reduce((at, s, i) => s.state === 'pending' ? at : i, 0);
  if (n.joined) list.forEach((s, i) => { if (s.state === 'pending' && i < last) s.state = 'done'; });
  return list;
}
const stepOver = (s) => s && (s.state === 'done' || s.state === 'warn');

function nodeMode(n) {
  return n.setup || n.state === 'installing' || n.state === 'failed' ? 'setup' : 'active';
}

// rack draws a server as six units. set(i, state) moves a unit in: off, run, on, bad.
function rack({ x, y, w, uh, gap, labels, filled }) {
  const units = RACK.map((label, i) => {
    const uy = y + i * (uh + gap), my = uy + uh / 2;
    const vents = svg('path', { class: 'vent', d: [0, 1, 2].slice(0, w < 100 ? 2 : 3).map(k => `M${x + 12 + k * 7},${my - 5}v10`).join('') });
    return svg('g', { class: ['unit', filled && 'on'] },
      svg('rect', { class: 'slot', x, y: uy, width: w, height: uh, rx: 5 }),
      svg('g', { class: 'mod' },
        svg('rect', { class: 'face', x, y: uy, width: w, height: uh, rx: 5 }), vents,
        svg('circle', { class: 'led', cx: x + w - 13, cy: my, r: 3.5 }),
        labels && svg('text', { x: x + w - 26, y: my + 4, direction: 'rtl', 'text-anchor': 'start' }, label)));
  });
  const p = 9, hgt = RACK.length * uh + (RACK.length - 1) * gap;
  const el = svg('g', { class: 'rack' }, svg('rect', { class: 'frame', x: x - p, y: y - p, width: w + 2 * p, height: hgt + 2 * p, rx: 12 }), units);
  return { el, set(i, st) { units[i].setAttribute('class', 'unit ' + st); }, mid: (i) => y + i * (uh + gap) + uh / 2, bottom: y + hgt + p, left: x - p, right: x + w + p };
}

function runBeam(layer, d, cls, back) {
  if (!layer || calmMotion.matches || layer.childElementCount > 12) return;
  const p = svg('path', { class: ['beam', cls], d, pathLength: 100 });
  layer.append(p);
  p.animate([{ strokeDashoffset: back ? -100 : 12 }, { strokeDashoffset: back ? 12 : -100 }], { duration: 1100, easing: 'cubic-bezier(.45,.05,.35,1)', fill: 'both' })
    .onfinish = () => p.remove();
}

// nodeScene is this server, the new server and what runs between them.
function nodeScene() {
  const wrap = h('div', { class: 'scene' });
  let data = { name: '', ip: '' }, width = 0, ui = null;

  const draw = () => {
    const W = Math.floor(wrap.clientWidth);
    if (W < 240 || W === width) return;
    width = W;
    const small = W < 640, uh = small ? 24 : 31, gap = 5, top = 22;
    const nw = small ? 146 : 236, pw = small ? 66 : 150;
    const side = small ? 24 : Math.min(150, Math.round(W * .09));
    const me = rack({ x: W - side - pw, y: top, w: pw, uh, gap, filled: true });
    const it = rack({ x: side, y: top, w: nw, uh, gap, labels: true });
    const H = me.bottom + 56;
    const x1 = me.left, x2 = it.right, dx = (x1 - x2) / 3, sag = small ? 8 : 20;
    const curve = (y, a, b) => `M${a},${y}C${a - (a - b) / 3},${y + sag} ${b + (a - b) / 3},${y + sag} ${b},${y}`;
    const sshY = me.mid(1), tlsY = me.mid(3);
    const ssh = curve(sshY, x1, x2), sshBack = curve(sshY, x2, x1), tls = curve(tlsY, x1, x2);
    const cap = (x, a, b, w) => {
      const n = Math.max(8, Math.floor(w / 7.6)), cut = (s) => s.length > n ? s.slice(0, n - 1) + '…' : s;
      return [svg('text', { class: 'cap', x, y: me.bottom + 25, direction: 'rtl', 'text-anchor': 'middle' }, a),
        svg('text', { class: 'cap2', x, y: me.bottom + 44, 'text-anchor': 'middle' }, cut(b), svg('title', null, b))];
    };
    const layer = svg('g');
    const capIt = svg('g'), mid = (x1 + x2) / 2;
    const chip = (cls, y, ic, full, short) => h('span', { class: ['scene-chip', cls], css: { left: mid + 'px', top: y + sag * .75 + 'px' } }, icon(ic), small ? short : full);
    const root = svg('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': 'این سرور و سرور جدید' },
      svg('path', { class: 'cable ghost', d: tls }),
      svg('path', { class: 'cable ssh', d: ssh, pathLength: 100 }), svg('path', { class: 'cable ssh', d: sshBack, pathLength: 100 }),
      svg('path', { class: 'cable tls', d: tls, pathLength: 100 }),
      layer, me.el, it.el, cap(me.left + pw / 2 + 9, 'این سرور', location.hostname, small ? 110 : 260), capIt);
    replace(wrap, root, chip('ssh', sshY, 'key', 'SSH موقت', 'SSH'), chip('tls', tlsY, 'lock', 'TLS دوطرفه', 'TLS'));
    ui = { it, layer, ssh, tls, caption: () => replace(capIt, cap(it.left + nw / 2 + 9, data.name || 'سرور جدید', data.ip || 'IP', nw + 30)) };
    apply();
  };

  const apply = () => {
    if (!ui) return;
    const st = {};
    for (const s of data.steps || []) st[s.id] = s;
    RACK.forEach((_, i) => {
      const mine = NODE_STEP_IDS.filter(id => NODE_STEPS[id][1] === i).map(id => st[id]).filter(Boolean);
      ui.it.set(i, !mine.length ? 'off' : mine.some(s => s.state === 'failed') ? 'bad' : mine.every(stepOver) ? 'on'
        : mine.some(s => s.state !== 'pending') ? 'run' : 'off');
    });
    const started = (data.steps || []).some(s => s.state !== 'pending');
    wrap.dataset.ssh = stepOver(st.close) || started && !data.running ? 'cut' : started ? 'live' : 'off';
    wrap.dataset.tls = stepOver(st.channel) ? 'live' : 'off';
    ui.caption();
  };

  wrap.set = (next) => { data = next; draw(); apply(); };
  wrap.pulse = () => {
    if (!ui) return;
    if (wrap.dataset.tls === 'live') runBeam(ui.layer, ui.tls, 'tls');
    else if (wrap.dataset.ssh === 'live') runBeam(ui.layer, ui.ssh, 'ssh');
  };
  const ro = new ResizeObserver(draw);
  ro.observe(wrap);
  wrap.dispose = () => ro.disconnect();
  return wrap;
}

// stepList is the installation as a list whose marks tick one after another.
function stepList() {
  const rows = NODE_STEP_IDS.map((id) => {
    const r = { key: '' };
    r.time = h('span', { class: 'step-time' });
    r.note = h('div', { class: 'step-note' });
    r.items = h('div', { class: 'step-items' });
    r.bar = h('div', { class: 'step-bar' });
    r.live = h('div', { class: 'step-live' });
    r.warn = h('div', { class: 'step-warn' });
    r.pre = h('pre', { class: 'code wrap' });
    r.log = h('details', { class: 'step-log hidden', ontoggle: () => { r.pre.scrollTop = r.pre.scrollHeight; } }, h('summary', null, 'خروجی سرور'), r.pre);
    r.el = h('li', { class: 'step', 'data-state': 'pending' },
      h('span', { class: 'step-mark', 'aria-hidden': 'true' }, svg('svg', { viewBox: '0 0 32 32' },
        svg('circle', { class: 'm-bg', cx: 16, cy: 16, r: 13 }), svg('circle', { class: 'm-arc', cx: 16, cy: 16, r: 13, pathLength: 100 }),
        svg('path', { class: 'm-ok', d: 'M10.5 16.5l4 4 7.5-8.5', pathLength: 1 }), svg('path', { class: 'm-bad', d: 'M12 12l8 8M20 12l-8 8' }),
        svg('path', { class: 'm-warn', d: 'M16 10v7M16 21.5v.01' }))),
      h('div', { class: 'step-main' }, h('div', { class: 'step-top' }, h('b', null, NODE_STEPS[id][0]), h('span', { class: 'sr-only', ref: el => { r.say = el; } }), r.time),
        r.note, r.items, r.bar, r.live, r.warn, r.log));
    return r;
  });
  const el = h('ol', { class: 'steps' }, rows.map(r => r.el));
  const SAY = { pending: 'در انتظار', running: 'در حال انجام', done: 'انجام شد', warn: 'با هشدار انجام شد', failed: 'ناموفق' };
  el.set = (steps) => steps.forEach((s, i) => {
    const r = rows[i];
    if (s.started_at) r.time.textContent = fmtSeconds(Math.max(1, (toDate(s.finished_at || Date.now()) - toDate(s.started_at)) / 1000));
    else r.time.textContent = '';
    const key = JSON.stringify(s);
    if (key === r.key) return;
    r.key = key;
    r.el.dataset.state = s.state;
    r.say.textContent = SAY[s.state] || '';
    const log = s.log || [], running = s.state === 'running';
    r.note.textContent = nodeText(s.note);
    replace(r.items, (s.items || []).map(t => h('span', { class: 'chip' }, t)));
    replace(r.bar, running && s.total > 0 && [progressBar(s.done || 0, s.total), h('span', null, `${fmtBytes(s.done || 0)} از ${fmtBytes(s.total)}`)]);
    r.live.textContent = running && log.length ? log[log.length - 1].trim() : '';
    replace(r.warn, (s.warnings || []).map(t => h('div', null, nodeText(t))));
    r.log.classList.toggle('hidden', !log.length);
    const atEnd = r.pre.scrollHeight - r.pre.scrollTop - r.pre.clientHeight < 40;
    r.pre.textContent = log.join('\n');
    if (atEnd) r.pre.scrollTop = r.pre.scrollHeight;
  });
  return el;
}

// copyLine is one value to take away: its name, the value and a copy button.
function copyLine(label, value, href) {
  return h('div', { class: 'copyline' }, h('span', { class: 'k' }, label),
    href ? h('a', { class: 'v', href, target: '_blank', rel: 'noopener noreferrer' }, value) : h('span', { class: 'v' }, value),
    btn('', { icon: 'copy', kind: 'ghost', size: 'sm', title: 'کپی ' + label, onclick: () => copyText(value) }));
}

// loginFields are the three things a new server is entered with.
function loginFields(user) {
  const text = (attrs) => h('input', Object.assign({ class: 'input ltr', spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' }, attrs));
  const f = {
    ip: text({ name: 'node-ip', placeholder: '203.0.113.10', inputmode: 'decimal' }),
    user: text({ name: 'node-user', value: user || 'root' }),
    password: text({ name: 'node-secret', type: 'password', autocomplete: 'new-password' }),
  };
  const eye = btn('', { icon: 'eye', kind: 'ghost', size: 'sm', title: 'نمایش رمز', onclick: () => {
    const show = f.password.type === 'password';
    f.password.type = show ? 'text' : 'password';
    eye.setAttribute('aria-pressed', String(show));
  } });
  f.passwordBox = h('div', { class: 'with-eye' }, f.password, eye);
  return f;
}

// markField shows the message of the server next to the field it is about.
function markField(fields, msgBox, err) {
  const at = { ip: 'ip', self: 'ip', exists: 'ip', user: 'user', password: 'password', login: 'password', ssh_port: 'ssh_port', host_key: 'host_key', port: 'port',
    data_dir: 'data_dir', name: 'name', rate: 'rate' }[err.body && err.body.code];
  for (const el of Object.values(fields)) if (el instanceof HTMLInputElement) el.removeAttribute('aria-invalid');
  const el = fields[at];
  if (el) {
    el.setAttribute('aria-invalid', 'true');
    const box = el.closest('details');
    if (box) box.open = true;
    el.focus();
  }
  msgBox.className = 'alert bad';
  replace(msgBox, nodeText(nodeError(err)), err.detail && h('div', { class: 'small ltr-block' }, err.detail));
}

async function pageNodeNew(ctx) {
  if (state.me.node) { go('/nodes'); return; }
  ctx.title('Node جدید');
  const num = (v, attrs) => h('input', Object.assign({ class: 'input ltr', type: 'number', value: v, min: 1, max: 65535 }, attrs));
  const f = loginFields();
  Object.assign(f, {
    name: h('input', { class: 'input', maxlength: 60, autocomplete: 'off', placeholder: 'همان IP' }),
    ssh_port: num(22), port: num(8687, { min: 1024 }),
    data_dir: h('input', { class: 'input ltr', placeholder: '/mnt', spellcheck: 'false', autocomplete: 'off' }),
    host_key: h('input', { class: 'input ltr', placeholder: 'SHA256:…', spellcheck: 'false', autocomplete: 'off' }),
    rate: h('input', { class: 'input ltr', value: '30M', autocomplete: 'off' }),
  });
  const copy = h('input', { type: 'checkbox', checked: true, onchange: () => { f.rate.disabled = !copy.checked; } });
  const scene = nodeScene();
  ctx.onDispose(scene.dispose);
  const preview = () => scene.set({ name: f.name.value.trim(), ip: f.ip.value.trim() });
  f.ip.addEventListener('input', preview);
  f.name.addEventListener('input', preview);
  const msg = h('div', { class: 'hidden', role: 'alert' });
  const start = btn('شروع نصب', { kind: 'primary', icon: 'zap', type: 'submit' });
  const have = h('p', { class: 'faint small' });

  const form = h('form', { class: 'card node-form', novalidate: true, autocomplete: 'off', onsubmit: (e) => {
    e.preventDefault();
    const rate = parseSize(f.rate.value);
    if (isNaN(rate)) { markField(f, msg, new ApiError(400, 'سرعت کپی نامعتبر است (نمونه: 30M، 0)', '', { code: 'rate' })); return; }
    busy(start, async () => {
      try {
        const n = await POST('/nodes', { ip: f.ip.value.trim(), user: f.user.value.trim(), password: f.password.value, name: f.name.value.trim(),
          ssh_port: Number(f.ssh_port.value) || 22, port: Number(f.port.value) || 0, data_dir: f.data_dir.value.trim(), host_key: f.host_key.value.trim(),
          copy: copy.checked, copy_rate: rate });
        f.password.value = '';
        go(nodePath(n.id));
      } catch (err) { if (err.status !== 401) markField(f, msg, err); }
    });
  } },
  h('div', { class: 'node-login' },
    field('IP سرور', f.ip), field('نام کاربری', f.user), h('div', { class: 'field' }, h('span', null, 'رمز سرور'), f.passwordBox), start),
  msg,
  h('p', { class: 'node-say' }, icon('lock'), 'رمز فقط برای همین نصب به کار می‌رود و هیچ‌جا ذخیره نمی‌شود. بعد از نصب، دو سرور با یک کانال رمزنگاری‌شدهٔ جدا به هم وصل‌اند و عوض شدن رمز سرور اثری ندارد.'),
  h('details', { class: 'more' }, h('summary', null, 'تنظیمات بیشتر'),
    h('div', { class: 'form-grid' },
      field('نام', f.name, 'برای شناختن این سرور در پنل'),
      field('پوشهٔ ذخیرهٔ فایل‌ها', f.data_dir, 'خالی یعنی همان مسیرهای این سرور'),
      field('پورت SSH', f.ssh_port, 'فقط هنگام نصب'),
      field('پورت کانال امن', f.port, 'فایروال سرور خودکار باز می‌شود؛ فایروال ارائه‌دهنده را خودتان باز کنید'),
      field('اثر انگشت کلید SSH', f.host_key, 'اگر آن را دارید وارد کنید تا هویت سرور پیش از فرستادن رمز بررسی شود'),
      h('div', { class: 'field' }, h('label', { class: 'check' }, copy, 'فایل‌های ذخیره‌شده هم کپی شوند'),
        h('div', { class: 'inline-field' }, h('span', { class: 'hint' }, 'سقف سرعت بر ثانیه'), f.rate), have))));

  replace(ctx.el,
    h('section', { class: 'hero on-dark' }, h('div', { class: 'hero-head' },
      h('div', null, h('a', { class: 'crumb', href: '#/nodes' }, 'Node', icon('back')), h('h1', null, 'Node جدید'),
        h('p', null, 'یک سرور خام لینوکسی: ', ltr('Ubuntu 20.04+'), '، ', ltr('Debian 11+'), ' یا ', ltr('AlmaLinux / Rocky / RHEL 8+')))), scene),
    form);
  preview();
  f.ip.focus();
  const list = await loadMirrors();
  const files = list.reduce((n, m) => n + (m.stats && m.stats.files || 0), 0), bytes = list.reduce((n, m) => n + (m.stats && m.stats.files_bytes || 0), 0);
  have.textContent = files ? `${fmtNum(files)} فایل، ${fmtBytes(bytes)}؛ پرمصرف‌های اخیر زودتر. 0 یعنی بدون سقف` : 'هنوز فایلی روی این سرور نیست';
}

// setupView follows an installation from the first connection to the login of
// the new panel.
function setupView(ctx, onLeave) {
  const h1 = h('h1'), sub = h('p');
  const stop = btn('توقف نصب', { icon: 'x', size: 'sm', onclick: async () => {
    const ok = await confirmDialog({ title: 'توقف نصب', danger: true, ok: 'متوقف شود',
      body: 'اگر نصب بسته‌ها روی آن سرور شروع شده باشد همان مرحله تا آخر می‌رود، چون قطع کردنش سیستم را خراب می‌کند. بعداً می‌توانید نصب را ادامه دهید.' });
    if (!ok) return;
    busy(stop, async () => { try { await POST(nodePath(node.id) + '/setup/cancel'); } catch (e) { showError(e); } });
  } });
  const scene = nodeScene(), steps = stepList();
  ctx.onDispose(scene.dispose);
  const over = h('div'), facts = h('div'), dash = h('div', { class: 'ticks', 'aria-hidden': 'true' }, NODE_STEP_IDS.map(() => h('i')));
  const hero = h('section', { class: 'hero on-dark setup' }, h('div', { class: 'hero-head' },
    h('div', { 'aria-live': 'polite' }, h('a', { class: 'crumb', href: '#/nodes' }, 'Node', icon('back')), h1, sub), h('span', { class: 'spacer' }), stop), scene, dash);
  const el = h('div', { class: 'stack' }, hero, over, h('div', { class: 'grid grid-main' }, card(null, { class: 'steps-card' }, steps), facts));
  let node = null, overKey = '', factsKey = '', beat = '';

  // Some steps take less than a second. They are still shown one after another,
  // so nothing jumps; the page is never more than a moment behind.
  let pos = -1, timer = 0;
  const reached = (list) => { const i = list.findIndex(x => !stepOver(x)); return i < 0 ? list.length : i; };
  const walk = () => {
    timer = 0;
    const at = reached(stepsOf(node));
    if (pos < at) pos++;
    render(node);
    if (pos < at) timer = setTimeout(walk, 420);
  };
  ctx.onDispose(() => clearTimeout(timer));
  el.set = (n) => {
    const again = node && n.setup && node.setup && n.setup.started_at !== node.setup.started_at;
    node = n;
    const at = reached(stepsOf(n));
    if (pos < 0 || again || at < pos || calmMotion.matches) pos = at;
    if (pos < at) { if (!timer) walk(); } else if (!timer) render(n);
  };

  const render = (n) => {
    const s = Object.assign({}, n.setup || { state: 'failed', error: n.error && n.error !== 'interrupted' ? n.error : 'LiveMirror در میانهٔ نصب دوباره راه‌اندازی شد', steps: [], resumable: n.joined });
    const list = stepsOf(n);
    if (pos < reached(list)) {
      s.state = 'running';
      list.forEach((x, i) => { if (i === pos) Object.assign(x, { state: 'running', finished_at: null }); else if (i > pos) list[i] = { id: x.id, state: 'pending' }; });
    }
    const at = list.findIndex(x => x.state === 'running'), done = list.filter(stepOver).length;
    const ok = s.state === 'done', running = s.state === 'running';
    const secs = s.started_at ? fmtSeconds(Math.max(1, (toDate(s.finished_at || Date.now()) - toDate(s.started_at)) / 1000)) : '';
    h1.textContent = ok ? `${n.name} آماده است` : running ? (at >= 0 ? NODE_STEPS[list[at].id][0] : 'شروع نصب') : s.state === 'cancelled' ? 'نصب متوقف شد' : 'نصب کامل نشد';
    sub.textContent = ok ? `نصب و بررسی در ${secs} تمام شد` : running ? `مرحلهٔ ${fmtNum(at + 1)} از ${fmtNum(list.length)} · ${secs}` : list.length ? `در مرحلهٔ ${fmtNum(Math.min(done + 1, list.length))} از ${fmtNum(list.length)} ایستاد` : n.ip;
    hero.dataset.state = s.state;
    stop.classList.toggle('hidden', !running);
    [...dash.children].forEach((i, k) => { i.className = list[k] ? list[k].state : 'pending'; });
    scene.set({ name: n.name === n.ip ? 'سرور جدید' : n.name, ip: n.ip, steps: list, joined: n.joined, running });
    const now = JSON.stringify([list.map(x => [x.state, x.done, (x.log || []).length])]);
    if (now !== beat || running) scene.pulse();
    beat = now;
    if (list.length) steps.set(list);
    const fk = JSON.stringify([s.facts, n.status && [n.status.version, n.status.mirrors], n.host_key, ok]);
    if (fk !== factsKey) { factsKey = fk; replace(facts, factsCard(n, s, ok)); }
    const ok2 = JSON.stringify([s.state, s.code, s.error, !!s.login]);
    if (ok2 !== overKey) {
      overKey = ok2;
      replace(over, ok ? handover(n, s, onLeave) : !running && retryCard(n, s, onLeave));
    }
  };
  return el;
}

function factsCard(n, s, ok) {
  const f = s.facts, st = n.status;
  const row = (k, v, cls) => [h('dt', null, k), h('dd', { class: cls }, v || h('span', { class: 'ghost-line' }))];
  const mirrors = st && st.mirrors || [];
  return card(ok ? 'اطلاعات سیستم جدید' : 'سرور جدید', { class: 'facts-card' }, h('dl', { class: 'kv' },
    row('IP', n.ip, 'ltr mono'),
    row('سیستم‌عامل', f && f.os, 'ltr'),
    row('نام میزبان', f && f.hostname, 'ltr mono'),
    row('پردازنده', f && `${fmtNum(f.cpus)} هسته، ${ltr(f.arch)}`),
    row('حافظه', f && fmtBytes(f.memory)),
    row('دیسک', f && `${fmtBytes(f.disk_free)} خالی از ${fmtBytes(f.disk)}`),
    ok && st && [row('LiveMirror', st.version, 'ltr mono'),
      row('میرورها', mirrors.length ? h('span', null, fmtNum(mirrors.length), ' میرور، ', fmtNum(Object.keys(st.certs || {}).length), ' گواهی') : 'هنوز میروری نیست'),
      row('کانال امن', h('span', null, 'پورت ', fmtNum(n.port).replace(/[٬,]/g, ''), '، گواهی تا ', fmtDate(st.channel_not_after)))],
    n.host_key && row('کلید SSH', n.host_key, 'ltr mono small')));
}

function handover(n, s, onLeave) {
  const mirrors = (n.status && n.status.mirrors || []).filter(m => m.enabled !== false);
  const v6 = n.ip.includes(':');
  const records = mirrors.flatMap(m => m.domains);
  const done = btn(s.login ? 'رمز را برداشتم' : 'صفحهٔ این Node', { kind: 'primary', icon: 'check', onclick: () => busy(done, async () => {
    try { await POST(nodePath(n.id) + '/setup/ack'); onLeave(); } catch (e) { showError(e); }
  }) });
  return h('section', { class: 'card handover' },
    s.login && h('div', null, h('h2', null, 'پنل این سرور'),
      h('p', null, 'این رمز ساخته شده و فقط همین‌جا، حداکثر یک ساعت، دیده می‌شود. مرورگر بار اول دربارهٔ گواهی پنل هشدار می‌دهد.'),
      copyLine('نشانی', s.login.url, s.login.url), s.login.user && copyLine('کاربر', s.login.user), s.login.password && copyLine('رمز', s.login.password)),
    h('div', null, h('h2', null, 'فرستادن کاربران به این سرور'),
      records.length ? [h('p', null, `برای هر دامنه یک رکورد ${v6 ? 'AAAA' : 'A'} اضافه کنید؛ اگر رکورد فعلی را هم نگه دارید، ترافیک بین دو سرور تقسیم می‌شود.`),
        h('div', { class: 'dns' }, records.slice(0, 40).map(d => copyLine(`${d}  ${v6 ? 'AAAA' : 'A'}`, n.ip)))]
        : h('p', null, 'هر میروری که بسازید خودکار روی این سرور هم می‌آید')),
    h('div', { class: 'handover-foot' }, done));
}

function retryCard(n, s, onLeave) {
  const code = s.code || '';
  const resumable = s.resumable || n.joined;
  const f = loginFields(n.user);
  const key = code === 'hostkey' && /shows the host key (SHA256:[A-Za-z0-9+/]{43})/.exec(s.detail || '');
  const accept = h('input', { type: 'checkbox' });
  f.ssh_port = h('input', { class: 'input ltr', type: 'number', min: 1, max: 65535, value: n.ssh_port || 22 });
  const msg = h('div', { class: 'hidden', role: 'alert' });
  const again = btn(resumable ? 'ادامهٔ نصب' : code === 'installed' ? 'جایگزینی و نصب' : 'تلاش دوباره', { kind: code === 'installed' ? 'danger solid' : 'primary', icon: 'refresh', type: 'submit' });
  const drop = btn('حذف از فهرست', { icon: 'trash', kind: 'danger', onclick: () => removeNodeDialog(n) });
  const form = h('form', { novalidate: true, autocomplete: 'off', onsubmit: (e) => {
    e.preventDefault();
    if (key && !accept.checked) { msg.className = 'alert bad'; msg.textContent = 'اگر سرور را تازه نصب کرده‌اید، کلید جدید را بپذیرید'; return; }
    busy(again, async () => {
      try {
        await POST(nodePath(n.id) + '/setup', resumable ? {} : { user: f.user.value.trim(), password: f.password.value, ssh_port: Number(f.ssh_port.value) || 22,
          host_key: key ? key[1] : '', replace: code === 'installed' });
        f.password.value = '';
        onLeave();
      } catch (err) { if (err.status !== 401) markField(f, msg, err); }
    });
  } },
  !resumable && h('div', { class: 'node-login' }, field('نام کاربری', f.user), h('div', { class: 'field' }, h('span', null, 'رمز سرور'), f.passwordBox), field('پورت SSH', f.ssh_port)),
  key && h('label', { class: 'check' }, accept, h('span', null, 'سرور را دوباره نصب کرده‌ام؛ کلید جدید درست است: ', h('code', null, key[1]))),
  code === 'installed' && h('p', { class: 'muted' }, 'با ادامه دادن، میرورها و تنظیمات LiveMirror آن سرور با این سرور یکی می‌شود. فایل‌های ذخیره‌شده‌اش پاک نمی‌شوند.'),
  msg,
  h('div', { class: 'form-actions' }, again, h('span', { class: 'spacer' }), drop));
  return h('section', { class: ['card', 'retry', s.state === 'cancelled' && 'calm'] },
    h('h2', null, nodeText(s.state === 'cancelled' ? 'نصب را متوقف کردید' : s.error || 'این مرحله کامل نشد')),
    s.detail && code !== 'hostkey' && (/[\u0600-\u06ff]/.test(s.detail) ? h('p', null, nodeText(s.detail)) : h('pre', { class: 'code wrap' }, s.detail)),
    resumable && h('p', { class: 'muted' }, 'ادامه دادن به رمز سرور نیاز ندارد.'),
    form);
}

async function removeNodeDialog(n) {
  const serving = n.joined;
  const ok = await confirmDialog({ title: `حذف ${n.name}`, danger: true, ok: 'حذف شود', body: serving ? [
    h('p', null, 'این Node از سرور جدا و به یک سرور مستقل تبدیل می‌شود. میرورها و فایل‌هایش می‌مانند و به کارش ادامه می‌دهد.'),
    h('p', null, 'از این به بعد تغییرها، توکن‌ها و گواهی‌های تمدیدشده به آن نمی‌رسد. اگر دامنه‌ای به ', h('span', { class: 'ltr mono' }, n.ip), ' اشاره می‌کند، رکورد DNS را هم بردارید.')]
    : 'این سرور از فهرست حذف می‌شود. هر چه تا این‌جا روی آن نصب شده باقی می‌ماند.' });
  if (!ok) return;
  const run = async (force) => {
    await api('DELETE', '/nodes/' + encodeURIComponent(n.id) + (force ? '?force=1' : ''));
    toast(`${n.name} حذف شد`);
    go('/nodes');
  };
  try { await run(false); } catch (e) {
    if (!(e.body && e.body.code === 'unreachable')) { showError(e); return; }
    const force = await confirmDialog({ title: 'Node پاسخ نمی‌دهد', danger: true, ok: 'با این حال حذف شود', body: [
      h('p', null, 'نمی‌شود به آن گفت که جدا شده است. اگر روشن باشد، با پیکربندی فعلی به کار ادامه می‌دهد و خودش را هنوز Node این سرور می‌داند.'),
      h('p', { class: 'muted' }, 'بعداً با اجرای ', h('code', null, 'sudo livemirror node leave'), ' روی آن سرور مستقل می‌شود.')] });
    if (!force) return;
    try { await run(true); } catch (err) { showError(err); }
  }
}

async function pageNode(ctx) {
  const id = ctx.params[0], base = nodePath(id);
  ctx.title('Node');
  let view = null, mode = '', due = 0, wait = 0;
  const load = async () => {
    let n;
    try { n = await GET(base); } catch (e) {
      if (e.status === 404 && ctx.alive) { go('/nodes'); return; }
      if (!view) throw e;
      return;
    }
    if (!ctx.alive) return;
    const next = nodeMode(n);
    if (next !== mode) {
      mode = next;
      view = mode === 'setup' ? setupView(ctx, () => { due = 0; poll.now(); }) : nodeView(ctx, () => { due = 0; poll.now(); });
      replace(ctx.el, view);
      ctx.title(n.name);
    }
    view.set(n);
    wait = n.setup && n.setup.state === 'running' ? 0 : n.copy && /running|scanning/.test(n.copy.state) || n.update ? 1900 : 4900;
    due = Date.now() + wait;
  };
  if (state.me.node) { go('/nodes'); return; }
  let first = true;
  const poll = ctx.poll(async () => {
    if (Date.now() < due) return;
    try { await load(); } catch (e) {
      if (first && ctx.alive) replace(ctx.el, h('div', { class: 'alert bad' }, 'بارگذاری صفحه ناموفق بود: ', nodeError(e)));
      throw e;
    } finally { first = false; }
  }, 1000);
}

const share = (used, total) => total > 0 ? Math.min(1, Math.max(0, used / total)) : 0;

// nodeLoads are the three things a server runs out of.
function nodeLoads(sys) {
  const disk = (sys.disks || []).reduce((a, d) => !a || share(d.total - d.free, d.total) > share(a.total - a.free, a.total) ? d : a, null);
  return [
    ['CPU', share(sys.load1, sys.cpus), fmtPct(share(sys.load1, sys.cpus)), `${ltr(sys.load1.toFixed(2))} روی ${fmtNum(sys.cpus)} هسته`],
    ['RAM', share(sys.mem_total - sys.mem_available, sys.mem_total), fmtPct(share(sys.mem_total - sys.mem_available, sys.mem_total)), `${fmtBytes(sys.mem_available)} آزاد از ${fmtBytes(sys.mem_total)}`],
    disk && ['دیسک', share(disk.total - disk.free, disk.total), fmtPct(share(disk.total - disk.free, disk.total)), `${fmtBytes(disk.free)} خالی از ${fmtBytes(disk.total)}`],
  ].filter(Boolean);
}
function loadBar([label, x, pct, title]) {
  const bar = progressBar(x, 1);
  if (x > .95) bar.classList.add('bad');
  return h('div', { class: 'load', title }, h('span', null, label), bar, h('b', null, pct));
}

function syncBadge(n) {
  if (n.state !== 'online') return null;
  if (n.update) return n.update.failed ? h('span', { class: 'badge bad' }, 'به‌روزرسانی ناموفق') : h('span', { class: 'badge info' }, 'به‌روزرسانی به ' + ltr(n.update.version));
  if (n.sync_error) return h('span', { class: 'badge bad' }, 'ناهماهنگ');
  return n.in_sync ? h('span', { class: 'badge accent' }, 'هماهنگ') : h('span', { class: 'badge info' }, 'در حال هماهنگی');
}
function stateBadge(n) { const [l, c] = NODE_STATE[n.state] || [n.state, '']; return h('span', { class: ['badge', c] }, l); }

const sumFiles = (n) => (n.status && n.status.mirrors || []).reduce((a, m) => ({ files: a.files + m.files, bytes: a.bytes + m.bytes }), { files: 0, bytes: 0 });

// nodeView is a working node.
function nodeView(ctx, refresh) {
  let node = null;
  const act = (label, ic, path, okText, opts = {}) => {
    const b = btn(label, Object.assign({ icon: ic, onclick: () => busy(b, async () => {
      try { await POST(nodePath(node.id) + path); if (okText) toast(okText); refresh(); } catch (e) { showError(e, nodeError(e)); }
    }) }, opts));
    return b;
  };
  const h1 = h('h1'), where = h('p', { class: 'route' }), badges = h('span', { class: 'row' });
  const panel = h('a', { class: 'btn', target: '_blank', rel: 'noopener noreferrer' }, icon('external'), 'پنل این سرور');
  const update = act('به‌روزرسانی', 'download', '/update', 'به‌روزرسانی شروع شد', { kind: 'primary' });
  const rename = btn('', { icon: 'edit', title: 'تغییر نام', onclick: async () => {
    const name = h('input', { class: 'input', value: node.name, maxlength: 60 });
    const ok = await confirmDialog({ title: 'تغییر نام', ok: 'ذخیره', body: field('نام', name) });
    if (!ok) return;
    try { await api('PATCH', nodePath(node.id), { name: name.value.trim() }); refresh(); } catch (e) { showError(e, nodeError(e)); }
  } });
  const head = h('div', { class: 'page-head' }, h('div', null, h('a', { class: 'crumb', href: '#/nodes' }, 'Node', icon('back')), h('div', { class: 'row' }, h1, badges), where),
    h('span', { class: 'spacer' }), panel, act('هماهنگ‌سازی', 'refresh', '/sync', 'هماهنگ شد', { title: 'فرستادن دوبارهٔ پیکربندی، گواهی‌ها و توکن‌ها' }), update,
    rename, btn('', { icon: 'trash', kind: 'danger', title: 'حذف Node', onclick: () => removeNodeDialog(node) }));

  const notes = h('div', { class: 'stack notes' }), kpis = h('div', { class: 'kpis' }), mirrors = h('div'), sys = h('div'), chan = h('div');
  // ---- files
  const copyText2 = h('p', { class: 'copy-say' }), copyBar = h('div'), rate = h('input', { class: 'input ltr sm', value: '30M', 'aria-label': 'سقف سرعت بر ثانیه' });
  const stop = act('توقف', 'x', '/copy/stop', '', { size: 'sm' });
  const start = btn('شروع کپی', { icon: 'copy', size: 'sm', onclick: () => busy(start, async () => {
    const r = parseSize(rate.value);
    rate.setAttribute('aria-invalid', String(isNaN(r)));
    if (isNaN(r)) return;
    try { await POST(nodePath(node.id) + '/copy', { rate: r }); refresh(); } catch (e) { showError(e, nodeError(e)); }
  }) });
  const rateBox = h('label', { class: 'inline-field' }, h('span', { class: 'hint' }, 'سقف سرعت بر ثانیه'), rate);
  const files = card('کپی فایل‌ها', null, copyText2, copyBar, h('div', { class: 'form-actions' }, start, stop, rateBox));

  const el = h('div', null, head, notes, kpis, h('div', { class: 'grid grid-main' }, h('div', { class: 'stack' }, mirrors, chan), h('div', { class: 'stack' }, sys, files)));
  const keys = {};
  const fill = (name, box, data, make) => { const k = JSON.stringify(data); if (keys[name] !== k) { keys[name] = k; replace(box, make()); } };

  el.set = (n) => {
    node = n;
    const st = n.status, s = st && st.system;
    h1.textContent = n.name;
    fill('badges', badges, [n.state, n.in_sync, n.sync_error, n.update], () => [stateBadge(n), syncBadge(n)]);
    fill('where', where, [n.ip, s && s.os, st && st.version], () => [h('span', { class: 'ltr' }, n.ip), s && h('span', { class: 'ltr faint' }, s.os), st && h('span', { class: 'ltr faint' }, st.version)]);
    panel.classList.toggle('hidden', !(st && st.panel_url));
    if (st && /^https:\/\//.test(st.panel_url || '')) panel.href = st.panel_url;
    update.classList.toggle('hidden', !n.can_update || n.state !== 'online');
    fill('notes', notes, [n.state, n.error, n.sync_error, n.warnings, n.update, st && st.alerts], () => {
      const line = (cls, ...kids) => h('div', { class: ['alert', cls] }, kids);
      return [
        n.state === 'offline' && line('bad', h('b', null, 'این Node پاسخ نمی‌دهد. '), 'آخرین ارتباط ', timeEl(n.last_seen_at), n.error && h('div', { class: 'small ltr-block' }, n.error)),
        n.sync_error && line('bad', h('b', null, 'پیکربندی روی این Node اعمال نشد؛ خودکار دوباره تلاش می‌شود. '), h('div', { class: 'small ltr-block' }, n.sync_error)),
        n.update && n.update.failed && line('bad', h('b', null, 'به‌روزرسانی کامل نشد. '), 'نسخهٔ قبلی همچنان کار می‌کند. جزئیات روی همان سرور: ', h('code', null, 'journalctl -u livemirror-node-update')),
        (n.warnings || []).map(w => line('warn', h('b', { class: 'ltr' }, w.mirror), ' ', nodeText(w.text))),
        (st && st.alerts || []).map(a => line(a.severity === 'critical' ? 'bad' : a.severity === 'warning' ? 'warn' : '', h('b', null, nodeText(a.title)), a.message && h('div', { class: 'msg small' }, nodeText(a.message)))),
      ];
    });
    const t = st && st.today || {}, total = (t.hit_bytes || 0) + (t.miss_bytes || 0), mine = sumFiles(n);
    const here = state.mirrors.reduce((a, m) => a + (m.enabled && m.stats && m.stats.files || 0), 0);
    fill('kpis', kpis, [t, mine, here, st && st.active, st && st.jobs], () => [
      kpi('ترافیک امروز', fmtBytes(total), srcPair(t.hits, t.misses)),
      kpi('از دیسک', total ? fmtPct(t.hit_bytes / total) : '—', 'امروز، بر حسب حجم'),
      kpi('فایل‌ها', fmtNum(mine.files), `${fmtBytes(mine.bytes)}؛ این سرور ${fmtNum(here)} فایل دارد`),
      kpi('دانلود از مبدأ', fmtNum(st && st.active), `${fmtNum(st && st.jobs && st.jobs.queued)} در صف، ${fmtNum(st && st.jobs && st.jobs.failed)} ناموفق`)]);
    fill('mirrors', mirrors, [st && st.mirrors, st && st.certs, st && st.tokens, state.mirrors.length], () => card('میرورهای این Node', { flush: true },
      table([{ label: 'میرور' }, { label: 'فایل‌ها' }, { label: 'گواهی SSL' }, { label: 'توکن مبدأ' }], (st && st.mirrors || []).map(m => {
        const c = st.certs && st.certs[m.id], local = state.mirrors.find(x => x.id === m.id);
        const all = local && local.stats && local.stats.files || 0;
        const soon = c && toDate(c.not_after) - Date.now() < 14 * 864e5;
        return h('tr', null,
          h('td', null, h('a', { class: 'ltr', href: `#/mirrors/${encodeURIComponent(m.id)}/stats` }, h('b', null, m.id)), !m.enabled && h('span', { class: 'badge' }, 'غیرفعال'),
            h('div', { class: 'ltr mono small faint' }, m.domains.join('  '))),
          h('td', { class: 'nowrap' }, `${fmtNum(m.files)} از ${fmtNum(Math.max(all, m.files))}`, h('div', { class: 'small faint' }, fmtBytes(m.bytes))),
          h('td', { class: 'nowrap' }, c ? h('span', { class: soon && 'err-text' }, 'تا ', fmtDate(c.not_after)) : h('span', { class: 'faint' }, '—')),
          h('td', { class: 'nowrap' }, st.tokens && st.tokens[m.id] ? h('span', null, 'تا ', fmtDate(st.tokens[m.id])) : h('span', { class: 'faint' }, 'ندارد')));
      }), 'هنوز میروری نیست؛ هر میروری که بسازید خودکار این‌جا هم می‌آید')));
    fill('sys', sys, [s, st && st.uptime_seconds], () => card('سیستم', null, s ? [h('div', { class: 'loads' }, nodeLoads(s).map(loadBar)),
      h('dl', { class: 'kv' }, h('dt', null, 'نام میزبان'), h('dd', { class: 'ltr mono' }, s.hostname), h('dt', null, 'پردازنده'), h('dd', { class: 'ltr' }, s.cpu || s.arch),
        h('dt', null, 'کرنل'), h('dd', { class: 'ltr mono small' }, s.kernel), h('dt', null, 'روشن از'), h('dd', null, fmtSeconds(s.uptime_seconds) + ' پیش'))] : h('div', { class: 'empty slim' }, 'هنوز ارتباطی برقرار نشده است')));
    fill('chan', chan, [n.port, n.last_seen_at, st && st.applied_at, st && st.channel_not_after], () => card('کانال امن', null, h('dl', { class: 'kv' },
      h('dt', null, 'پروتکل'), h('dd', null, ltr('TLS 1.3'), '، هر دو سمت با گواهی اختصاصی'),
      h('dt', null, 'نشانی'), h('dd', { class: 'ltr mono' }, `${n.ip.includes(':') ? `[${n.ip}]` : n.ip}:${n.port}`),
      h('dt', null, 'آخرین ارتباط'), h('dd', null, timeEl(n.last_seen_at)),
      st && [h('dt', null, 'آخرین تغییر'), h('dd', null, timeEl(st.applied_at)), h('dt', null, 'گواهی کانال'), h('dd', null, 'تا ', fmtDate(st.channel_not_after), '؛ خودکار تمدید می‌شود')])));
    // files
    const c = n.copy, busyCopy = c && /running|scanning/.test(c.state);
    stop.classList.toggle('hidden', !busyCopy);
    start.classList.toggle('hidden', !!busyCopy);
    rateBox.classList.toggle('hidden', !!busyCopy);
    start.disabled = n.state !== 'online';
    copyText2.textContent = !c ? 'فایل‌هایی که این‌جا هست و روی Node نیست، پرمصرف‌های اخیر زودتر. هر فایلی که نباشد با اولین درخواست هم گرفته می‌شود.'
      : c.state === 'scanning' ? 'در حال مقایسهٔ فایل‌های دو سرور'
        : c.state === 'running' ? `${fmtNum(c.files_done)} از ${fmtNum(c.files)} فایل، ${fmtBytes(c.bytes_done)} از ${fmtBytes(c.bytes)}`
          : c.state === 'done' ? (c.files ? `${fmtNum(c.files_done)} فایل کپی شد (${fmtBytes(c.bytes_done)})` : 'همهٔ فایل‌ها از قبل روی این Node بود') + (c.skipped ? `؛ ${fmtNum(c.skipped)} فایل رد شد` : '') + (c.no_space ? '؛ دیسک Node جای بیشتری نداشت' : '')
            : c.state === 'stopped' ? `متوقف شد؛ ${fmtNum(c.files_done)} از ${fmtNum(c.files)} فایل کپی شده است` : 'کپی فایل‌ها ناتمام ماند: ' + nodeText(c.error);
    replace(copyBar, busyCopy && progressBar(c.bytes_done, c.state === 'scanning' ? 0 : c.bytes));
  };
  if (!state.mirrors.length) loadMirrors().then(() => { if (node && ctx.alive) el.set(node); }).catch(() => {});
  return el;
}

async function pageNodes(ctx) {
  ctx.title('Node');
  if (state.me.node) { nodeSelfPage(ctx); return; }
  const sub = h('p'), body = h('div'), kpis = h('div', { class: 'kpis' });
  const add = h('a', { class: 'btn primary', href: '#/nodes/new' }, icon('plus'), 'Node جدید');
  replace(ctx.el, h('section', { class: 'hero on-dark' }, h('div', { class: 'hero-head' }, h('div', null, h('h1', null, 'Node'), sub), h('span', { class: 'spacer' }), add), body, kpis));

  let scene = null, net = null;
  const rows = new Map();
  const makeNet = () => {
    const list = h('div', { class: 'net-list' }), cables = svg('svg', { class: 'net-cables', 'aria-hidden': 'true' });
    const r = rack({ x: 10, y: 10, w: 150, uh: 24, gap: 5, filled: true });
    const hub = h('div', { class: 'net-hub' }, svg('svg', { viewBox: `0 0 170 ${r.bottom + 1}`, width: 170, height: r.bottom + 1, 'aria-hidden': 'true' }, r.el),
      h('div', null, h('b', null, 'این سرور'), h('span', { class: 'ltr mono' }, location.hostname), h('span', { class: 'ltr' }, state.me.version || '')));
    const el = h('div', { class: 'net' }, cables, hub, list);
    const paths = new Map();
    const layer = svg('g');
    const draw = () => {
      const box = el.getBoundingClientRect(), a = (hub.firstChild.getClientRects()[0] || hub.getBoundingClientRect()), all = [...rows.entries()];
      if (!box.width || !all.length) return;
      setAttrs(cables, { width: box.width, height: box.height });
      paths.clear();
      const stacked = a.bottom <= all[0][1].el.getBoundingClientRect().top + 1;
      replace(cables, all.map(([id, row], i) => {
        const c = row.el.getBoundingClientRect(), y = c.top - box.top + (stacked ? 34 : c.height / 2), x = c.right - box.left;
        let d;
        if (stacked) {
          const tx = a.right - box.left - 11;
          d = `M${tx},${a.bottom - box.top}V${y - 12}Q${tx},${y} ${tx - 12},${y}H${x}`;
        } else {
          const x0 = a.left - box.left + 1, y0 = a.top - box.top + r.bottom / 2 + (i - (all.length - 1) / 2) * Math.min(20, 130 / all.length), m = (x0 + x) / 2;
          d = `M${x0},${y0}C${m},${y0} ${m},${y} ${x},${y}`;
        }
        paths.set(id, d);
        return svg('path', { class: 'cable s-' + row.state, d });
      }), layer);
    };
    const ro = new ResizeObserver(draw);
    ro.observe(el); ro.observe(list);
    ctx.onDispose(() => ro.disconnect());
    return { el, list, draw, pulse: (id) => { if (paths.has(id)) runBeam(layer, paths.get(id), 'tls'); } };
  };

  const rowBody = (n) => {
    const st = n.status, name = h('div', { class: 'nn' },
      h('div', { class: 'row' }, h('a', { href: '#' + nodePath(n.id) }, n.name), stateBadge(n), syncBadge(n)),
      h('span', { class: 'ltr mono' }, n.ip + (st ? '  ' + st.version : '')));
    if (nodeMode(n) === 'setup') {
      const list = stepsOf(n), at = list.find(s => s.state === 'running'), k = list.filter(stepOver).length;
      const done = n.setup && n.setup.state === 'done';
      return [name, h('div', { class: 'ns' }, h('div', { class: 'ticks' }, NODE_STEP_IDS.map((_, i) => h('i', { class: list[i] ? list[i].state : 'pending' }))),
        h('span', null, done ? 'نصب تمام شد؛ برای اطلاعات سرور باز کنید' : at ? `مرحلهٔ ${fmtNum(k + 1)} از ${fmtNum(list.length)}: ${NODE_STEPS[at.id][0]}` : nodeText((n.setup && n.setup.error) || (n.error !== 'interrupted' && n.error) || 'نصب ناتمام مانده است')))];
    }
    if (!st) return [name, h('div', { class: 'ns' }, h('span', null, nodeText(n.error) || 'در انتظار اولین پاسخ'))];
    const t = st.today || {}, total = (t.hit_bytes || 0) + (t.miss_bytes || 0), f = sumFiles(n), c = n.copy;
    return [name, h('div', { class: 'loads' }, nodeLoads(st.system).map(loadBar)),
      h('div', { class: 'nf' }, h('div', null, h('b', null, fmtBytes(total)), 'ترافیک امروز'),
        h('div', null, h('b', null, fmtNum(f.files)), c && c.state === 'running' ? `کپی ${fmtPct(share(c.bytes_done, c.bytes))}` : 'فایل')),
      n.state === 'offline' && h('div', { class: 'nx' }, 'آخرین ارتباط ', timeEl(n.last_seen_at)),
      n.state !== 'offline' && n.warnings && n.warnings.length > 0 && h('div', { class: 'nx' }, `${fmtNum(n.warnings.length)} هشدار`)];
  };

  let due = 0;
  const render = (list) => {
    const up = list.filter(n => n.state === 'online').length, wrong = list.filter(n => n.state === 'offline' || n.sync_error).length;
    replace(sub, !list.length ? 'یک کپی زنده از همین سرور روی سرور دیگر: میرورها، گواهی‌ها و هر تغییر بعدی خودکار به آن می‌رسد'
      : wrong ? `${fmtNum(wrong)} Node به رسیدگی نیاز دارد` : `${fmtNum(up)} از ${fmtNum(list.length)} آنلاین؛ هر تغییر روی این سرور خودکار به همه می‌رسد`);
    kpis.classList.toggle('hidden', !list.length);
    if (!list.length) {
      if (!scene) { scene = nodeScene(); ctx.onDispose(scene.dispose); rows.clear(); net = null; replace(body, scene); scene.set({ name: 'سرور بعدی شما', ip: 'IP' }); }
      return;
    }
    if (!net) { if (scene) scene.dispose(); scene = null; net = makeNet(); replace(body, net.el); }
    let shape = false;
    for (const [id, row] of rows) if (!list.some(n => n.id === id)) { row.el.remove(); rows.delete(id); shape = true; }
    const pulses = [];
    for (const n of list) {
      let row = rows.get(n.id);
      if (!row) { row = { el: h('article', { class: 'nrow' }), key: '', seen: '' }; rows.set(n.id, row); net.list.append(row.el); shape = true; }
      const st = n.state === 'online' && n.sync_error ? 'offline' : n.state;
      if (row.state !== st) { row.state = st; row.el.dataset.state = st; shape = true; }
      const key = JSON.stringify([n.name, n.state, n.in_sync, n.sync_error, n.warnings, n.setup, n.copy, n.update, n.status && [n.status.system, n.status.today, n.status.mirrors, n.status.version], n.state === 'offline' && fmtRel(n.last_seen_at)]);
      if (key !== row.key) { row.key = key; replace(row.el, rowBody(n)); }
      if (n.state === 'online' && row.seen !== n.last_seen_at || n.state === 'installing') pulses.push(n.id);
      row.seen = n.last_seen_at;
    }
    if (shape) net.draw();
    pulses.forEach((id, i) => setTimeout(() => net && net.pulse(id), i * 180));
    const sum = list.reduce((a, n) => { const t = n.status && n.status.today || {}; const f = sumFiles(n); return { hits: a.hits + (t.hits || 0), misses: a.misses + (t.misses || 0), hb: a.hb + (t.hit_bytes || 0), mb: a.mb + (t.miss_bytes || 0), files: a.files + f.files, bytes: a.bytes + f.bytes }; },
      { hits: 0, misses: 0, hb: 0, mb: 0, files: 0, bytes: 0 });
    replace(kpis, kpi('آنلاین', `${fmtNum(up)} از ${fmtNum(list.length)}`, 'هر 30 ثانیه بررسی می‌شود'), kpi('ترافیک امروز', fmtBytes(sum.hb + sum.mb), srcPair(sum.hits, sum.misses)),
      kpi('از دیسک', sum.hb + sum.mb ? fmtPct(sum.hb / (sum.hb + sum.mb)) : '—', 'امروز، همهٔ Nodeها'), kpi('فایل‌ها', fmtNum(sum.files), fmtBytes(sum.bytes)));
  };
  const first = (await GET('/nodes')).nodes;
  if (!ctx.alive) return;
  render(first);
  due = Date.now() + 2000;
  ctx.poll(async () => {
    if (Date.now() < due) return;
    const { nodes } = await GET('/nodes');
    if (!ctx.alive) return;
    render(nodes);
    due = Date.now() + (nodes.some(n => n.state === 'installing') ? 900 : 4900);
  }, 1000);
}

// nodeSelfPage is what a node shows about itself.
function nodeSelfPage(ctx) {
  const m = state.me.node;
  const leave = btn('جدا شدن از سرور اصلی', { kind: 'danger', onclick: async () => {
    const ok = await confirmDialog({ title: 'جدا شدن از سرور اصلی', danger: true, ok: 'جدا شود', body: [
      h('p', null, 'این سرور مستقل می‌شود. میرورها، گواهی‌ها و فایل‌هایش می‌مانند و از همین پنل قابل ویرایش خواهند بود.'),
      h('p', null, 'از این به بعد تغییرهای سرور اصلی به این‌جا نمی‌رسد و تمدید گواهی‌ها با خود این سرور است.')] });
    if (!ok) return;
    busy(leave, async () => {
      try { await POST('/node/leave'); state.me = await GET('/auth/me'); renderShell(); toast('این سرور مستقل شد'); go('/'); } catch (e) { showError(e, nodeError(e)); }
    });
  } });
  replace(ctx.el, h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'این سرور یک Node است'),
    h('p', null, 'میرورها، گواهی‌ها و توکن‌ها را سرور اصلی می‌فرستد؛ تغییرها را همان‌جا انجام دهید')), h('span', { class: 'spacer' }),
  /^https:\/\//.test(m.panel_url || '') && h('a', { class: 'btn primary', href: m.panel_url }, icon('external'), 'پنل سرور اصلی')),
  card('ارتباط با سرور اصلی', null, h('dl', { class: 'kv' },
    h('dt', null, 'نام این Node'), h('dd', null, m.name), h('dt', null, 'سرور اصلی'), h('dd', { class: 'ltr mono' }, [primaryName(m), m.primary_ip].filter(Boolean).join('  ')),
    h('dt', null, 'کانال'), h('dd', null, ltr('TLS 1.3'), ' دوطرفه، پورت ', String(m.port)), h('dt', null, 'عضو از'), h('dd', null, fmtDate(m.joined_at)),
    h('dt', null, 'آخرین تغییر'), h('dd', null, timeEl(m.applied_at)), h('dt', null, 'گواهی کانال'), h('dd', null, 'تا ', fmtDate(m.channel_not_after))),
  h('div', { class: 'form-actions' }, leave)));
}

// ================================================================ settings

async function pageSettings(ctx) {
  ctx.title('تنظیمات');
  const [me, sys] = await Promise.all([GET('/auth/me'), GET('/system')]);
  if (!ctx.alive) return;
  state.me = Object.assign(state.me || {}, me);

  // ---- password
  const cur = h('input', { class: 'input ltr', type: 'password', autocomplete: 'current-password', required: true });
  const nw = h('input', { class: 'input ltr', type: 'password', autocomplete: 'new-password', required: true, minlength: 10 });
  const nw2 = h('input', { class: 'input ltr', type: 'password', autocomplete: 'new-password', required: true });
  const pwMsg = h('div', { class: 'hidden', role: 'alert' });
  const pwBtn = btn('تغییر رمز', { kind: 'primary', type: 'submit' });
  const pwForm = h('form', { class: 'stack', onsubmit: (e) => {
    e.preventDefault();
    pwMsg.className = 'hidden';
    if (nw.value !== nw2.value) { pwMsg.className = 'alert bad'; pwMsg.textContent = 'رمز جدید و تکرار آن یکسان نیستند'; return; }
    busy(pwBtn, async () => {
      try {
        const r = await POST('/auth/password', { current: cur.value, new: nw.value });
        pwMsg.className = 'alert good';
        pwMsg.textContent = `رمز عبور تغییر کرد${r.revoked_sessions ? ` و ${fmtNum(r.revoked_sessions)} نشست دیگر خارج شد` : ''}.`;
        pwForm.reset();
        loadSessions();
      } catch (err) { pwMsg.className = 'alert bad'; pwMsg.textContent = translateError(err.message) || err.message; }
    });
  } },
  h('div', { class: 'form-grid' },
    field('رمز فعلی', cur, null, { full: true }),
    field('رمز جدید', nw, 'دست‌کم 10 نویسه؛ عبارت طولانی بهتر از رمز پیچیدهٔ کوتاه است.'),
    field('تکرار رمز جدید', nw2)),
  pwMsg, h('div', { class: 'form-actions' }, pwBtn));

  // ---- 2FA
  const totpBox = h('div', { class: 'stack' });
  const renderTOTP = (enabled) => {
    if (enabled) {
      const pw = h('input', { class: 'input ltr', type: 'password', autocomplete: 'current-password', required: true });
      const off = btn('غیرفعال‌سازی', { kind: 'danger', type: 'submit' });
      replace(totpBox,
        h('div', { class: 'alert good' }, 'ورود دومرحله‌ای فعال است. برای ورود، کد برنامهٔ احراز هویت هم لازم است.'),
        h('form', { class: 'row', onsubmit: (e) => {
          e.preventDefault();
          busy(off, async () => {
            try { await POST('/auth/totp/disable', { password: pw.value }); toast('ورود دومرحله‌ای غیرفعال شد'); renderTOTP(false); } catch (err) { showError(err); }
          });
        } }, h('div', { class: 'grow' }, field('برای غیرفعال‌سازی، رمز عبور را وارد کنید', pw)), h('div', { css: { alignSelf: 'flex-end' } }, off)));
      return;
    }
    const start = btn('فعال‌سازی ورود دومرحله‌ای', { kind: 'primary', icon: 'shield', onclick: () => busy(start, async () => {
      try {
        const s = await POST('/auth/totp/setup');
        const code = h('input', { class: 'input ltr', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: 6, required: true, placeholder: '123456' });
        const ok = btn('تأیید و فعال‌سازی', { kind: 'primary', type: 'submit' });
        replace(totpBox,
          h('ol', { class: 'small', css: { margin: 0, paddingInlineStart: '20px' } },
            h('li', null, 'در برنامهٔ احراز هویت (Google Authenticator، Aegis، 1Password و …) گزینهٔ «وارد کردن کلید» را بزنید.'),
            h('li', null, 'نوع کلید را «مبتنی بر زمان» انتخاب و کلید زیر را وارد کنید'),
            h('li', null, 'کد 6 رقمی نمایش‌داده‌شده را در کادر پایین وارد کنید')),
          h('div', { class: 'secret' }, s.secret.replace(/(.{4})/g, '$1 ').trim()),
          h('div', { class: 'row' },
            btn('کپی کلید', { size: 'sm', icon: 'copy', onclick: () => copyText(s.secret) }),
            btn('کپی نشانی otpauth', { size: 'sm', icon: 'copy', onclick: () => copyText(s.uri) })),
          h('form', { class: 'row', onsubmit: (e) => {
            e.preventDefault();
            busy(ok, async () => {
              try { await POST('/auth/totp/enable', { code: code.value.trim() }); toast('ورود دومرحله‌ای فعال شد'); renderTOTP(true); } catch (err) { showError(err); }
            });
          } }, h('div', { class: 'grow' }, field('کد 6 رقمی', code)), h('div', { css: { alignSelf: 'flex-end' } }, ok)));
        code.focus();
      } catch (err) { showError(err); }
    }) });
    replace(totpBox,
      h('div', { class: 'alert warn' }, 'ورود دومرحله‌ای غیرفعال است. فعال کردن آن به‌شدت توصیه می‌شود.'),
      h('div', null, start),
      h('p', { class: 'faint small', css: { margin: 0 } }, 'در صورت گم شدن گوشی، روی سرور اجرا کنید: ', h('code', { class: 'ltr' }, 'sudo livemirror panel totp-disable')));
  };
  renderTOTP(me.totp_enabled);

  // ---- sessions
  const sessBox = h('div');
  const loadSessions = async () => {
    try {
      const list = await GET('/auth/sessions');
      if (!ctx.alive) return;
      replace(sessBox, table([{ label: 'دستگاه' }, { label: 'IP' }, { label: 'ورود' }, { label: 'آخرین فعالیت' }, { label: '' }],
        list.map(s => h('tr', null,
          h('td', { class: 'small' }, s.current && h('span', { class: 'badge good' }, 'همین دستگاه'), ' ', h('span', { class: 'ltr faint' }, uaText(s.user_agent))),
          h('td', { class: 'ltr mono' }, s.ip),
          h('td', null, timeEl(s.created_at)),
          h('td', null, timeEl(s.last_seen_at)),
          h('td', { class: 'actions' }, !s.current && btn('خروج', { size: 'sm', kind: 'danger', onclick: (e) => busy(e.currentTarget, async () => {
            try { await api('DELETE', '/auth/sessions/' + s.id); toast('نشست بسته شد'); loadSessions(); } catch (err) { showError(err); }
          }) }))))));
    } catch (e) { showError(e); }
  };
  const othersBtn = btn('خروج همهٔ نشست‌های دیگر', { size: 'sm', kind: 'danger', onclick: () => busy(othersBtn, async () => {
    try { const r = await POST('/auth/sessions/revoke-others'); toast(`${fmtNum(r.revoked)} نشست بسته شد`); loadSessions(); } catch (err) { showError(err); }
  }) });

  // ---- system
  const sysRows = [
    ['نسخه', sys.version], ['میزبان', sys.hostname], ['Go', sys.go],
    ['مدت فعالیت', fmtSeconds(sys.uptime_seconds)], ['حافظه', fmtBytes(sys.memory_bytes)], ['goroutine', fmtNum(sys.goroutines)],
    ['نشانی پنل', (sys.panel_urls || []).join('  ')], ['TLS پنل', sys.panel_tls],
    ['اثر انگشت گواهی پنل (SHA-256)', sys.panel_cert_sha256],
    ['اعتبار نشست / بیکاری', `${sys.session_ttl || '—'} / ${sys.idle_timeout || '—'}`],
    ['تعداد دانلودگر', sys.workers], ['دانلودگر بازبینی', sys.revalidate_wks], ['حداکثر تلاش', sys.max_attempts],
    ['کش منفی', sys.negative_ttl], ['پهنای باند کل', sys.max_bandwidth ? fmtRate(sys.max_bandwidth) : 'نامحدود'],
    ['حداقل فضای آزاد', `${fmtBytes(sys.disk_min_free)} یا ${sys.disk_min_pct}٪` + (sys.disk_max_rsv > 0 ? ` (حداکثر ${fmtBytes(sys.disk_max_rsv)})` : '')], ['حداقل سن برای حذف', sys.evict_min_age],
    ['فایل پیکربندی', sys.config_path], ['پایگاه داده', sys.db_path], ['پیکربندی nginx', sys.nginx_sites],
  ].filter(([, v]) => v !== undefined && v !== null && v !== '');
  const sysBox = h('dl', { class: 'kv' }, sysRows.map(([k, v]) => [h('dt', null, k),
    h('dd', { class: /^[\x20-\x7e]*$/.test(String(v)) ? 'ltr mono' : null }, String(v))]));

  replace(ctx.el,
    h('div', { class: 'page-head' }, h('div', null, h('h1', null, 'تنظیمات'),
      h('p', null, 'حساب مدیر: ', h('b', { class: 'ltr' }, me.user)))),
    h('div', { class: 'fsecs' },
      section('رمز عبور', { sub: 'با تغییر رمز، نشست‌های دیگر خارج می‌شوند' }, pwForm),
      section('ورود دومرحله‌ای', { sub: 'کد یک‌بارمصرف از برنامهٔ احراز هویت (TOTP)' }, totpBox),
      section('نشست‌های فعال', { flush: true, sub: 'دستگاه‌هایی که اکنون وارد پنل هستند', actions: othersBtn }, sessBox),
      allowCard(ctx),
      ipMirrorCard(ctx),
      backupCard(ctx),
      section('سیستم', { sub: 'از فایل پیکربندی سرویس خوانده می‌شود' }, sysBox)));
  loadSessions();
}

// "24h0m0s" / "36h" / "90m" → "1 روز" / "36 ساعت" / "90 دقیقه"; anything else as-is (LTR).
function goDurFa(d) {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:0s)?$/.exec(String(d || ''));
  if (!m || (!m[1] && !m[2])) return ltr(String(d));
  const mins = (+m[1] || 0) * 60 + (+m[2] || 0);
  if (mins % 1440 === 0) return mins === 1440 ? 'روز' : `${fmtNum(mins / 1440)} روز`;
  if (mins % 60 === 0) return `${fmtNum(mins / 60)} ساعت`;
  return `${fmtNum(mins)} دقیقه`;
}

// allowCard manages the addresses that may open the panel.
function allowCard(ctx) {
  const box = h('div', { class: 'stack' }, h('span', { class: 'spinner' }));
  const PATH = '/panel/allow';
  const one = (ip) => h('span', { class: 'ltr mono' }, ip);
  const ask = (title, text, ips, ok, danger) => confirmDialog({ title, ok, danger,
    body: [h('p', null, text), ips.length > 0 && h('p', null, ips.map(ip => h('span', { class: 'chip' }, ip + ' ')))] });
  const render = (v) => {
    if (!ctx.alive) return;
    const ip = h('input', { class: 'input ltr', required: true, placeholder: '203.0.113.7', spellcheck: 'false', autocomplete: 'off', inputmode: 'url' });
    const note = h('input', { class: 'input', maxlength: 80, placeholder: 'مثلاً دفتر' });
    // Persian and Arabic digits typed by habit.
    const value = () => ip.value.trim().replace(/[۰-۹]/g, d => '۰۱۲۳۴۵۶۷۸۹'.indexOf(d)).replace(/[٠-٩]/g, d => '٠١٢٣٤٥٦٧٨٩'.indexOf(d));
    const send = async (body) => { render(await POST(PATH, body)); };
    const addBtn = btn('افزودن', { kind: 'primary', icon: 'plus', type: 'submit' });
    const add = async (entry) => {
      if (!v.active && !await ask('محدود کردن پنل', 'از این لحظه پنل فقط از این IPها باز می‌شود و بقیه رد می‌شوند:',
        entry.ip === v.your_ip ? [entry.ip] : [entry.ip, v.your_ip], 'محدود شود')) return;
      await busy(addBtn, async () => {
        const list = [entry];
        try {
          try { await send({ add: list }); } catch (e) {
            // The range did not cover this browser: keep it on the list as confirmed above.
            if (v.active || !/lock you out/.test(e.message)) throw e;
            await send({ add: [...list, { ip: v.your_ip, note: 'IP من' }] });
          }
          toast(v.active ? 'به فهرست اضافه شد' : 'پنل محدود شد');
        } catch (e) { showError(e); }
      });
    };
    const remove = async (e) => {
      const last = v.entries.length === 1 && !v.config.length;
      if (!await ask(last ? 'برداشتن محدودیت' : 'حذف از فهرست', last ? 'این آخرین IP فهرست است. با حذف آن، پنل دوباره از هر IP باز می‌شود.' : 'این IP دیگر نمی‌تواند پنل را باز کند:',
        last ? [] : [e.ip], last ? 'برای همه باز شود' : 'حذف شود', true)) return;
      try { await send({ remove: [e.ip] }); toast(last ? 'پنل از هر IP باز می‌شود' : 'از فهرست حذف شد'); } catch (err) { showError(err); }
    };
    const rows = [...v.entries.map(e => h('tr', null, h('td', null, one(e.ip)), h('td', null, e.note || h('span', { class: 'faint' }, '—')),
      h('td', null, timeEl(e.added_at)),
      h('td', { class: 'actions' }, btn('', { icon: 'trash', size: 'sm', kind: 'ghost', title: 'حذف ' + e.ip, onclick: () => remove(e) })))),
    ...v.config.map(c => h('tr', null, h('td', null, one(c)), h('td', { class: 'faint' }, 'از فایل پیکربندی سرویس'), h('td'), h('td')))];
    replace(box,
      h('div', { class: ['alert', v.active ? 'good' : 'warn'] }, v.active ? 'پنل فقط از IPهای این فهرست باز می‌شود' : 'پنل از هر IP باز می‌شود. با افزودن اولین IP، بقیه رد می‌شوند.'),
      rows.length > 0 && table([{ label: 'IP یا رنج' }, { label: 'توضیح' }, { label: 'افزوده‌شده' }, { label: '' }], rows),
      h('form', { class: 'stack', onsubmit: (e) => { e.preventDefault(); add({ ip: value(), note: note.value.trim() }); } },
        h('div', { class: 'form-grid' },
          field('IP یا رنج', ip, ['IP شما الان ', one(v.your_ip), ' است']),
          field('توضیح (اختیاری)', note)),
        h('div', { class: 'form-actions' }, addBtn,
          !v.covered && btn('گذاشتن IP من', { onclick: () => { ip.value = v.your_ip; if (!note.value) note.value = 'IP من'; note.focus(); } }))),
      h('p', { class: 'faint small', css: { margin: 0 } }, 'اگر IP شما عوض شد و پنل باز نشد، روی سرور اجرا کنید: ', h('code', { class: 'ltr' }, 'sudo livemirror panel allow IP')));
  };
  GET(PATH).then(render).catch((e) => replace(box, h('div', { class: 'alert bad' }, translateError(e.message) || e.message)));
  return section('محدودیت IP پنل', { sub: 'چه IPهایی می‌توانند پنل مدیریت را باز کنند. روی خود میرورها اثری ندارد' }, box);
}

// ipMirrorCard chooses the mirror that opens on the server's bare IP.
function ipMirrorCard(ctx) {
  const box = h('div', { class: 'stack' }, h('span', { class: 'spinner' }));
  const render = (v, mirrors) => {
    if (!ctx.alive) return;
    const sel = h('select', { class: 'input', onchange: () => { save.disabled = sel.value === v.mirror; } },
      h('option', { value: '', selected: !v.mirror }, 'هیچ‌کدام (nginx خودش یک سایت را انتخاب می‌کند)'),
      mirrors.filter(m => m.enabled || m.id === v.mirror).map(m => h('option', { value: m.id, selected: m.id === v.mirror }, `${m.id} (${m.domains[0]})`)));
    const save = btn('ذخیره', { kind: 'primary', icon: 'check', type: 'submit', disabled: true });
    replace(box,
      v.mirror && !v.active && h('div', { class: 'alert warn' }, 'میرور انتخاب‌شده غیرفعال است و تا فعال شدنش روی IP باز نمی‌شود'),
      h('form', { class: 'stack', onsubmit: (e) => {
        e.preventDefault();
        busy(save, async () => {
          try {
            const next = await api('PUT', '/ip-mirror', { mirror: sel.value });
            toast(next.mirror ? 'ذخیره شد' : 'انتخاب برداشته شد', { detail: next.mirror ? `از حالا IP سرور ${ltr(next.mirror)} را باز می‌کند` : null });
            render(next, mirrors);
          } catch (err) { showError(err); }
        }).then(() => { save.disabled = sel.value === v.mirror; });
      } },
      field('میرور', sel, !v.active ? null : v.https ? 'با http و https باز می‌شود. روی https مرورگر هشدار گواهی می‌دهد، چون گواهی برای دامنه است نه IP'
        : 'این میرور گواهی ندارد و روی IP فقط با http باز می‌شود'),
      h('div', { class: 'form-actions' }, save)));
  };
  Promise.all([GET('/ip-mirror'), GET('/mirrors')]).then(([v, m]) => render(v, m))
    .catch((e) => replace(box, h('div', { class: 'alert bad' }, translateError(e.message) || e.message)));
  return section('باز شدن IP سرور', { sub: 'وقتی کسی به‌جای دامنه، IP این سرور را باز کند کدام میرور بیاید. پنل روی دامنه و پورت خودش می‌ماند' }, box);
}

function backupCard(ctx) {
  const box = h('div', null, h('span', { class: 'spinner' }));
  const load = async () => {
    try {
      const r = await GET('/backups');
      if (!ctx.alive) return;
      replace(box,
        h('p', { class: 'muted small' }, r.interval && r.interval !== '0s' && r.interval !== '0'
          ? [`هر ${goDurFa(r.interval)} یک نسخه از دیتابیس در `, h('code', { class: 'ltr' }, r.dir), ` ذخیره و ${fmtNum(r.keep)} نسخهٔ آخر نگه داشته می‌شود.`]
          : ['پشتیبان‌گیری خودکار خاموش است؛ نسخه‌ها در ', h('code', { class: 'ltr' }, r.dir), ' ذخیره می‌شوند']),
        table([{ label: 'زمان' }, { label: 'حجم', cls: 'num' }, { label: 'فایل' }],
          r.backups.map(b => h('tr', null, h('td', null, timeEl(b.time)), h('td', { class: 'num' }, fmtBytes(b.size)),
            h('td', { class: 'ltr mono small' }, b.name))), 'هنوز نسخهٔ پشتیبانی ساخته نشده است'),
        h('p', { class: 'faint small' }, 'نسخه‌ها شامل تنظیمات محرمانه (توکن‌ها و رمزها) هستند و فقط از طریق SSH قابل برداشت‌اند. بازگردانی: ',
          h('code', { class: 'ltr' }, 'sudo livemirror restore FILE')));
    } catch (e) { replace(box, h('div', { class: 'alert bad' }, translateError(e.message) || e.message)); }
  };
  const now = btn('پشتیبان‌گیری اکنون', { size: 'sm', icon: 'disk', onclick: () => busy(now, async () => {
    try { const b = await POST('/backups'); toast('نسخهٔ پشتیبان ساخته شد', { detail: b.name }); load(); } catch (e) { showError(e); }
  }) });
  load();
  return section('پشتیبان دیتابیس', { sub: 'تنظیمات، صف و آمار', actions: now }, box);
}

function uaText(ua) {
  if (!ua) return 'نامشخص';
  const b = /(Edg|OPR|Firefox|Chrome|Safari|curl)\/([\d.]+)/.exec(ua);
  const os = /(Windows|Android|iPhone|iPad|Mac OS X|Linux)/.exec(ua);
  return [b ? `${b[1] === 'Edg' ? 'Edge' : b[1] === 'OPR' ? 'Opera' : b[1]} ${b[2].split('.')[0]}` : ua.slice(0, 40), os && os[1]].filter(Boolean).join(' · ');
}

// ================================================================ start

boot();

})();
