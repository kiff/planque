// formread.js: what a held form would send, read in an isolated world
// (formfields.go), where the page's own script can't stand in for a getter or
// a built-in, and where no constructor fires the page's formdata listeners.
// ("snap") Every form's fields as the read finds them, in tree order: each
// field's tag, type, name, value, checked and chosen options (with each
// option's value and words), and the planque refs of its own submit
// controls. ("touch", {forms, step}) No page: the snapshot as the step leaves
// it, exactly: typed words in their field, a box ticked or not, a radio
// picked and the rest of its group unpicked, a select's option chosen as
// step.js chooses it. ("arm", {control, forms}) The form of that control,
// read again: every field must be as the snapshot has it; then the request
// it would send, built by hand (the HTML entry list, UTF-8), as {body}, its
// urlencoded bytes, or as {parts}, a multipart form's names and values in
// their order, or {why} for a form the hold can't hold. With it, the whole address it goes to (as the
// snapshot has it, its query too), its fields' refs, the page's address,
// whether it posts,
// and what nobody was shown of it, given the refs that the call wrote (wrote):
// secret, where the form has a password, a card, a code or a file in it, sent
// or not; unsaid, the refs of fields the page shows filled or chosen that no
// step of the call wrote; unshown, where what a person can't see holds
// something of theirs.
(mode, arg) => {
  if (mode === 'touch') {
    const step = arg.step;
    const ref = step.fill || step.select;
    for (const form of arg.forms) {
      const f = form.fields.find(x => x.ref === ref);
      if (!f) continue;
      if (step.fill) {
        if (f.type === 'checkbox' || f.type === 'radio') {
          f.checked = step.value !== '' && step.value !== 'off';
          if (f.type === 'radio' && f.checked) {
            for (const x of form.fields) if (x !== f && x.type === 'radio' && x.name === f.name) x.checked = false;
          }
        } else {
          f.value = step.value || '';
        }
      } else if (f.tag === 'SELECT') {
        const want = (step.option || '').trim();
        const opt = f.options.find(o => o.text === want) || f.options.find(o => o.value === want);
        if (!opt) continue;
        // As setting a select's value does: the first option with that
        // value chosen, every other not.
        const first = f.options.findIndex(o => o.value === opt.value);
        f.chosen = f.options.map((o, i) => i === first && !o.disabled ? o.value : null);
      }
    }
    return JSON.stringify(arg.forms);
  }
  const byRef = r => document.querySelector('[data-planque-ref="' + CSS.escape(r) + '"]');
  const lower = x => (x || '').toLowerCase();
  const submits = el => (el.tagName === 'BUTTON' && lower(el.getAttribute('type') || 'submit') === 'submit') ||
    (el.tagName === 'INPUT' && ['submit', 'image'].includes(lower(el.type)));
  // The whole address the form goes to when control sends it, by the
  // elements' own getters: a field named action never stands in for it.
  const got = (proto, name) => Object.getOwnPropertyDescriptor(proto, name).get;
  const goesTo = (form, control) => {
    const own = control.hasAttribute('formaction');
    const to = new URL(got(own ? (control.tagName === 'BUTTON' ? HTMLButtonElement : HTMLInputElement).prototype : HTMLFormElement.prototype, own ? 'formAction' : 'action').call(own ? control : form));
    to.hash = '';
    return to.href;
  };
  // It posts, by the control's own word where it has one, else the form's.
  const posts = (form, control) => {
    const own = control.hasAttribute('formmethod');
    return got(own ? (control.tagName === 'BUTTON' ? HTMLButtonElement : HTMLInputElement).prototype : HTMLFormElement.prototype, own ? 'formMethod' : 'method').call(own ? control : form) === 'post';
  };
  /* page.js: a field's kind */
  // Something of a person's by what the page says of the field, or by an
  // address of theirs in it, wherever it stands: a country is one here, since
  // it goes with the address.
  const theirs = (el, value) => personalField(el) || lower(el.getAttribute('autocomplete')).split(/\s+/).some(w => PERSONAL_AUTOCOMPLETE.includes(w) || w === 'country' || w === 'country-name') ||
    /[^\s@]@[^\s@]+\.[^\s@]/.test(value);
  // A field that a secret goes in, a hidden one only by the page's own token.
  const secretField = el => el.type === 'file' || /cc-|one-time-code|current-password|new-password/.test(lower(el.getAttribute('autocomplete'))) ||
    el.tagName !== 'BUTTON' && !(el.tagName === 'INPUT' && ['hidden', 'submit', 'button', 'image', 'reset'].includes(el.type)) && secret(kindOf(el));
  const fieldsOf = form => [...form.elements].map(el => {
    const f = {tag: el.tagName, type: lower(el.type), name: el.name || '', ref: el.dataset ? el.dataset.planqueRef || '' : '',
      disabled: el.matches(':disabled'), datalist: !!el.closest('datalist'), autocomplete: lower(el.getAttribute('autocomplete'))};
    if (el.tagName === 'SELECT') {
      f.chosen = [...el.options].map(o => o.selected && !o.disabled ? o.value : null);
      f.options = [...el.options].map(o => ({value: o.value, text: o.textContent.trim(), disabled: o.disabled}));
    }
    else if (f.type === 'checkbox' || f.type === 'radio') { f.checked = el.checked; f.value = el.value; }
    else if ('value' in el) f.value = el.value;
    if (el.hasAttribute('dirname')) f.dirname = true;
    return f;
  });
  if (mode === 'snap') {
    return JSON.stringify([...document.forms].map(form => ({
      controls: [...form.elements].filter(submits).map(el => el.dataset.planqueRef || '').filter(Boolean),
      goes: [...form.elements].filter(submits).map(el => goesTo(form, el)),
      fields: fieldsOf(form),
    })));
  }
  const control = byRef(arg.control);
  const form = control && control.form;
  if (!form) return JSON.stringify({why: 'no form'});
  const kept = (arg.forms || []).find(x => x.controls.includes(arg.control));
  if (!kept) return JSON.stringify({why: 'the read found no form for this control'});
  if (lower(document.characterSet) !== 'utf-8') return JSON.stringify({why: 'the page is not UTF-8'});
  const charsets = lower(form.acceptCharset).split(/[\s,]+/).filter(Boolean);
  if (charsets.some(c => c !== 'utf-8')) return JSON.stringify({why: 'the form asks for another charset'});
  const enctype = control.hasAttribute('formenctype') ? lower(control.formEnctype) : lower(form.enctype);
  const multipart = arg.method === 'post' && enctype === 'multipart/form-data';
  if (!multipart && enctype !== 'application/x-www-form-urlencoded') return JSON.stringify({why: 'the form goes out in another way than the hold reads'});
  if (lower(control.type) === 'image') return JSON.stringify({why: 'an image button sends where it was clicked'});
  const now = fieldsOf(form), was = kept.fields;
  if (!Array.isArray(was) || now.length !== was.length) return JSON.stringify({why: 'the form has other fields than the read'});
  for (let i = 0; i < now.length; i++) {
    const a = now[i], b = was[i];
    if (!b || a.tag !== b.tag || a.type !== b.type || a.name !== b.name || a.ref !== b.ref || a.disabled !== b.disabled || a.datalist !== b.datalist || a.autocomplete !== b.autocomplete || !!a.dirname !== !!b.dirname || JSON.stringify(a.options) !== JSON.stringify(b.options)) {
      return JSON.stringify({why: 'a field is not the one the read found'});
    }
    if (a.value !== b.value || a.checked !== b.checked || JSON.stringify(a.chosen) !== JSON.stringify(b.chosen)) {
      return JSON.stringify({why: 'a field changed since the read'});
    }
  }
  const to = goesTo(form, control);
  if (to !== (kept.goes || [])[[...form.elements].filter(submits).indexOf(control)]) return JSON.stringify({why: 'the form goes elsewhere than the read found'});
  // The entry list, as a urlencoded form builds it.
  const entries = [];
  const wrote = arg.wrote || [], unsaid = [];
  let unshown = false;
  const meant = (el, f, value) => {
    if (value === '' || f.ref && wrote.includes(f.ref)) return;
    if (f.type === 'hidden' ? theirs(el, value) : !f.ref) unshown = true;
    else if (f.type !== 'hidden' && !unsaid.includes(f.ref)) unsaid.push(f.ref);
  };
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
    if (f.type === 'checkbox' || f.type === 'radio') { if (f.checked) { entries.push([f.name, f.value]); meant(el, f, f.value); } continue; }
    if (el.tagName === 'SELECT') { for (const v of f.chosen) if (v !== null) { entries.push([f.name, v]); meant(el, f, v); } continue; }
    entries.push([f.name, f.value || '']);
    meant(el, f, f.value || '');
  }
  const crlf = s => String(s).replace(/\r\n|\r|\n/g, '\r\n');
  const sent = entries.map(([n, v]) => [crlf(n), crlf(v)]);
  return JSON.stringify({...(multipart ? {parts: sent} : {body: new URLSearchParams(sent).toString()}), to, refs: now.map(f => f.ref).filter(Boolean), from: location.href, posts: posts(form, control), secret: els.some(secretField), unsaid, unshown});
}
