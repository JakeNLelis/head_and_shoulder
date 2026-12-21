package share

// Shared DOM automation helpers used across CDP (Chrome/Edge/Brave/Chromium),
// Firefox BiDi, and Safari AppleScript drivers.
//
// Inspired by vercel-labs/agent-browser's ergonomic @eN snapshot-and-act loop:
//   1. GET /snapshot returns a compact interactive accessibility-style tree with
//      stable [ref=@e1], [ref=@e2], ... tags stamped onto visible elements.
//   2. POST /click, /type, /select accept either "@e1" refs or CSS selectors,
//      and verify visibility, enabled state, and non-occlusion before acting.

const snapshotJS = `(() => {
  const title = document.title || '';
  const url = location.href || '';
  const sel = 'a[href],button,input:not([type=hidden]),textarea,select,[role=button],[role=link],[role=textbox],[role=checkbox],[role=radio],[role=tab],[role=menuitem],[role=combobox],[role=option],[contenteditable="true"],[contenteditable=""]';
  document.querySelectorAll('[data-hs-ref]').forEach(el => el.removeAttribute('data-hs-ref'));

  const isVisible = (el) => {
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity) === 0) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };

  const roleOf = (el) => {
    const explicit = el.getAttribute('role');
    if (explicit) return explicit;
    const tag = el.tagName.toLowerCase();
    if (tag === 'a') return 'link';
    if (tag === 'button') return 'button';
    if (tag === 'textarea') return 'textbox';
    if (tag === 'select') return 'combobox';
    if (tag === 'input') {
      const t = (el.getAttribute('type') || 'text').toLowerCase();
      if (t === 'submit' || t === 'button' || t === 'reset') return 'button';
      if (t === 'checkbox') return 'checkbox';
      if (t === 'radio') return 'radio';
      if (t === 'search') return 'searchbox';
      return 'textbox';
    }
    if (el.isContentEditable) return 'textbox';
    return tag;
  };

  const nameOf = (el) => {
    const aria = el.getAttribute('aria-label');
    if (aria && aria.trim()) return aria.trim();
    const lbId = el.getAttribute('aria-labelledby');
    if (lbId) {
      const lb = document.getElementById(lbId);
      if (lb && lb.innerText) return lb.innerText.trim();
    }
    if (el.id) {
      const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
      if (lbl && lbl.innerText) return lbl.innerText.trim();
    }
    const ph = el.getAttribute('placeholder') || el.getAttribute('title') || el.getAttribute('alt') || '';
    const txt = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
    if (el.tagName.toLowerCase() === 'input' || el.tagName.toLowerCase() === 'textarea') {
      return (ph || el.getAttribute('name') || el.id || '').trim();
    }
    return (txt || ph || el.getAttribute('name') || el.id || '').trim();
  };

  const lines = [];
  let idx = 0;
  document.querySelectorAll(sel).forEach((el) => {
    if (idx >= 120) return;
    if (!isVisible(el)) return;
    idx++;
    const ref = 'e' + idx;
    el.setAttribute('data-hs-ref', ref);
    const role = roleOf(el);
    const name = nameOf(el).slice(0, 80).replace(/"/g, '\\"');
    let extra = '';
    if (el.disabled || el.getAttribute('aria-disabled') === 'true') extra += ' disabled';
    if ((role === 'checkbox' || role === 'radio') && el.checked) extra += ' checked';
    if (el.tagName.toLowerCase() === 'select') {
      const opt = el.options[el.selectedIndex];
      if (opt) extra += ' value="' + (opt.text || opt.value).slice(0, 40).replace(/"/g, '\\"') + '"';
    } else if ('value' in el && el.value && el.type !== 'password' && role !== 'button') {
      extra += ' value="' + String(el.value).slice(0, 50).replace(/"/g, '\\"') + '"';
    }
    if (role === 'link' && el.getAttribute('href')) {
      const href = el.getAttribute('href').slice(0, 70);
      if (!href.startsWith('javascript:')) extra += ' href="' + href.replace(/"/g, '\\"') + '"';
    }
    lines.push('- ' + role + (name ? ' "' + name + '"' : '') + extra + ' [ref=@' + ref + ']');
  });

  const text = (document.body && document.body.innerText ? document.body.innerText : '').replace(/\n{3,}/g, '\n\n').trim().slice(0, 6000);
  return 'Title: ' + title + '\nURL: ' + url + '\n\n--- Interactive Elements (' + idx + ') ---\n' + (lines.length ? lines.join('\n') : '(none visible)') + '\n\n--- Page Text ---\n' + text;
})()`

const pageExtractJS = snapshotJS

const clickJS = `((sel) => {
  const find = (s) => {
    if (!s) return null;
    if (s.startsWith('@e') || /^e\d+$/.test(s)) {
      const ref = s.startsWith('@') ? s.slice(1) : s;
      return document.querySelector('[data-hs-ref="' + ref + '"]');
    }
    return document.querySelector(s);
  };
  const el = find(sel);
  if (!el) return 'ERR:element not found: ' + sel + ' (take a fresh GET /snapshot)';
  if (el.disabled || el.getAttribute('aria-disabled') === 'true') return 'ERR:element is disabled: ' + sel;
  const cs = getComputedStyle(el);
  if (cs.display === 'none' || cs.visibility === 'hidden') return 'ERR:element is hidden: ' + sel;
  el.scrollIntoView({block: 'center', inline: 'center'});
  const r = el.getBoundingClientRect();
  if (r.width === 0 || r.height === 0) return 'ERR:element has zero size: ' + sel;
  const cx = r.left + r.width / 2;
  const cy = r.top + r.height / 2;
  const hit = document.elementFromPoint(cx, cy);
  if (hit && hit !== el && !el.contains(hit) && !hit.contains(el)) {
    const desc = hit.tagName.toLowerCase() + (hit.id ? '#' + hit.id : '') + (hit.getAttribute('role') ? '[role=' + hit.getAttribute('role') + ']' : '');
    return 'ERR:element ' + sel + ' is covered by ' + desc + ' (dismiss overlay and take a fresh GET /snapshot)';
  }
  el.focus();
  el.click();
  return 'OK';
})(%s)`

const typeJS = `((sel, txt) => {
  const find = (s) => {
    if (!s) return document.activeElement;
    if (s.startsWith('@e') || /^e\d+$/.test(s)) {
      const ref = s.startsWith('@') ? s.slice(1) : s;
      return document.querySelector('[data-hs-ref="' + ref + '"]');
    }
    return document.querySelector(s);
  };
  const el = find(sel);
  if (!el) return 'ERR:element not found: ' + sel + ' (take a fresh GET /snapshot)';
  if (el.disabled || el.getAttribute('aria-disabled') === 'true') return 'ERR:element is disabled: ' + sel;
  el.scrollIntoView({block: 'center', inline: 'center'});
  el.focus();
  if (el.tagName && (el.tagName.toLowerCase() === 'input' || el.tagName.toLowerCase() === 'textarea')) {
    const proto = el.tagName.toLowerCase() === 'textarea' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) desc.set.call(el, txt);
    else el.value = txt;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
  } else if (el.isContentEditable) {
    el.textContent = txt;
    el.dispatchEvent(new Event('input', {bubbles: true}));
  } else if ('value' in el) {
    el.value = txt;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
  } else {
    return 'ERR:element is not editable: ' + sel;
  }
  return 'OK';
})(%s, %s)`

const pressJS = `((key) => {
  const el = document.activeElement || document.body;
  const opts = {key, code: key, bubbles: true, cancelable: true};
  el.dispatchEvent(new KeyboardEvent('keydown', opts));
  el.dispatchEvent(new KeyboardEvent('keypress', opts));
  if (key === 'Enter' && el && el.form) {
    if (typeof el.form.requestSubmit === 'function') el.form.requestSubmit();
    else el.form.submit();
  }
  el.dispatchEvent(new KeyboardEvent('keyup', opts));
  return 'OK';
})(%s)`

const scrollJS = `((dir, amount, sel) => {
  if (sel) {
    const el = (sel.startsWith('@e') || /^e\d+$/.test(sel))
      ? document.querySelector('[data-hs-ref="' + (sel.startsWith('@') ? sel.slice(1) : sel) + '"]')
      : document.querySelector(sel);
    if (!el) return 'ERR:element not found: ' + sel;
    el.scrollIntoView({block: 'center', behavior: 'instant'});
    return 'OK';
  }
  const px = amount > 0 ? amount : 600;
  switch ((dir || 'down').toLowerCase()) {
    case 'up': window.scrollBy(0, -px); break;
    case 'top': window.scrollTo(0, 0); break;
    case 'bottom': window.scrollTo(0, document.documentElement.scrollHeight); break;
    default: window.scrollBy(0, px); break;
  }
  return 'OK';
})(%s, %d, %s)`

const selectJS = `((sel, val) => {
  const el = (sel.startsWith('@e') || /^e\d+$/.test(sel))
    ? document.querySelector('[data-hs-ref="' + (sel.startsWith('@') ? sel.slice(1) : sel) + '"]')
    : document.querySelector(sel);
  if (!el || el.tagName.toLowerCase() !== 'select') return 'ERR:select element not found: ' + sel;
  let matched = false;
  for (const opt of el.options) {
    if (opt.value === val || (opt.text || '').trim().toLowerCase() === String(val).trim().toLowerCase()) {
      el.value = opt.value;
      matched = true;
      break;
    }
  }
  if (!matched) return 'ERR:option not found: ' + val;
  el.dispatchEvent(new Event('input', {bubbles: true}));
  el.dispatchEvent(new Event('change', {bubbles: true}));
  return 'OK';
})(%s, %s)`
