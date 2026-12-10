// formread.js: what a held form would send, read in an isolated world
// (formfields.go), where the page's own script can't stand in for a getter or
// a built-in, and where no constructor fires the page's formdata listeners.
// ("snap") Every form's fields as the read finds them, in tree order: each
// field's tag, type, name, value, checked and chosen options, and the
// planque refs of its own submit controls. ("arm", {control, snap, pinned,
// free}) The form of that control, read again: every field must be as the
// snapshot had it, except one a step typed into (pinned: its value is the
// typed one exactly) or chose or ticked (free); then the request it would
// send, built by hand (the HTML entry list, application/x-www-form-urlencoded,
// UTF-8), as {body}, or {why} for a form the hold can't hold.
(mode, arg) => {
  const byRef = r => document.querySelector('[data-planque-ref="' + CSS.escape(r) + '"]');
  const lower = x => (x || '').toLowerCase();
  const submits = el => (el.tagName === 'BUTTON' && lower(el.getAttribute('type') || 'submit') === 'submit') ||
    (el.tagName === 'INPUT' && ['submit', 'image'].includes(lower(el.type)));
  const fieldsOf = form => [...form.elements].map(el => {
    const f = {tag: el.tagName, type: lower(el.type), name: el.name || '', ref: el.dataset ? el.dataset.planqueRef || '' : '',
      disabled: el.matches(':disabled'), datalist: !!el.closest('datalist')};
    if (el.tagName === 'SELECT') f.chosen = [...el.options].map(o => o.selected && !o.disabled ? o.value : null);
    else if (f.type === 'checkbox' || f.type === 'radio') { f.checked = el.checked; f.value = el.value; }
    else if ('value' in el) f.value = el.value;
    if (el.hasAttribute('dirname')) f.dirname = true;
    return f;
  });
  if (mode === 'snap') {
    return JSON.stringify([...document.forms].map(form => ({
      controls: [...form.elements].filter(submits).map(el => el.dataset.planqueRef || '').filter(Boolean),
      fields: fieldsOf(form),
    })));
  }
  const control = byRef(arg.control);
  const form = control && control.form;
  if (!form) return JSON.stringify({why: 'no form'});
  if (lower(document.characterSet) !== 'utf-8') return JSON.stringify({why: 'the page is not UTF-8'});
  const charsets = lower(form.acceptCharset).split(/[\s,]+/).filter(Boolean);
  if (charsets.some(c => c !== 'utf-8')) return JSON.stringify({why: 'the form asks for another charset'});
  const enctype = control.hasAttribute('formenctype') ? lower(control.formEnctype) : lower(form.enctype);
  if (enctype !== 'application/x-www-form-urlencoded') return JSON.stringify({why: 'the form is not urlencoded'});
  if (lower(control.type) === 'image') return JSON.stringify({why: 'an image button sends where it was clicked'});
  const now = fieldsOf(form), was = arg.snap;
  if (!Array.isArray(was) || now.length !== was.length) return JSON.stringify({why: 'the form has other fields than the read'});
  for (let i = 0; i < now.length; i++) {
    const a = now[i], b = was[i];
    if (a.tag !== b.tag || a.type !== b.type || a.name !== b.name || a.ref !== b.ref || a.disabled !== b.disabled || a.datalist !== b.datalist || !!a.dirname !== !!b.dirname) {
      return JSON.stringify({why: 'a field is not the one the read found'});
    }
    if (a.ref && arg.free && arg.free.includes(a.ref)) continue;
    if (a.ref && arg.pinned && Object.prototype.hasOwnProperty.call(arg.pinned, a.ref)) {
      if (a.value !== arg.pinned[a.ref]) return JSON.stringify({why: 'a typed field holds other words than the step typed'});
      continue;
    }
    if (a.value !== b.value || a.checked !== b.checked || JSON.stringify(a.chosen) !== JSON.stringify(b.chosen)) {
      return JSON.stringify({why: 'a field changed since the read'});
    }
  }
  // The entry list, as a urlencoded form builds it.
  const entries = [];
  const els = [...form.elements];
  for (let i = 0; i < els.length; i++) {
    const el = els[i], f = now[i];
    if (f.datalist || f.disabled) continue;
    if (f.dirname) return JSON.stringify({why: 'a field sends its direction'});
    if (el.tagName === 'BUTTON' || (el.tagName === 'INPUT' && ['submit', 'image', 'reset', 'button'].includes(f.type))) {
      if (el === control && f.name !== '') entries.push([f.name, el.value]);
      continue;
    }
    if (el.tagName === 'OBJECT' || el.tagName === 'FIELDSET' || el.tagName === 'OUTPUT') continue;
    if (f.name === '') continue;
    if (f.type === 'file') return JSON.stringify({why: 'a file field'});
    if (f.name === '_charset_' && f.type === 'hidden') return JSON.stringify({why: 'a _charset_ field'});
    if (f.type === 'checkbox' || f.type === 'radio') { if (f.checked) entries.push([f.name, f.value]); continue; }
    if (el.tagName === 'SELECT') { for (const v of f.chosen) if (v !== null) entries.push([f.name, v]); continue; }
    entries.push([f.name, f.value || '']);
  }
  const crlf = s => String(s).replace(/\r\n|\r|\n/g, '\r\n');
  const q = new URLSearchParams();
  for (const [n, v] of entries) q.append(crlf(n), crlf(v));
  return JSON.stringify({body: q.toString()});
}
