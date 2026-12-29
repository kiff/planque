// The page as facts, for planque: fields with their kind, controls, links,
// a payment frame, a checkout's total. Secret values never leave here.
// Each element gets a stable ref (data-planque-ref) later steps name.
(() => {
  const MAX_TEXT = 65536;
  const n = window.__planqueRefs || (window.__planqueRefs = {f: 0, c: 0, l: 0});
  const ref = (el, k) => {
    if (!el.dataset.planqueRef) el.dataset.planqueRef = k + (++n[k]);
    return el.dataset.planqueRef;
  };
  const visible = el => {
    const s = getComputedStyle(el);
    if (s.visibility === 'hidden' || s.display === 'none') return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 || r.height > 0;
  };
  const clean = s => (s || '').replace(/\s+/g, ' ').trim().slice(0, 120);
  const name = el => clean(
    el.getAttribute('aria-label') ||
    (el.labels && el.labels[0] && el.labels[0].textContent) ||
    (el.getAttribute('aria-labelledby') && (document.getElementById(el.getAttribute('aria-labelledby')) || {}).textContent) ||
    el.getAttribute('placeholder') || el.getAttribute('title') ||
    (el.querySelector && el.querySelector('img[alt]') && el.querySelector('img[alt]').alt) ||
    (el.tagName === 'INPUT' ? el.value && ['submit', 'button', 'image'].includes(el.type) && el.value : el.textContent) ||
    el.getAttribute('name') || '');
  // A field's kind by its names and words, the same in both browsers
  // (vectors/page-look.json, kinds): a password by its names, or because it
  // was ever one (data-planque-was-password, session.go); a card or a code
  // by whole words of its name, id, aria-label, placeholder and
  // data-elements, split at anything but a letter or a digit, between a
  // letter and a digit, before an upper-case letter after a lower-case one,
  // and before the last of an acronym's capitals when a lower-case letter
  // follows (pinCode, PINCode and pin_code are all "pin code").
  const PASSWORD_NAMES = /passw(or)?d|passwd|pwd|passphrase/i;
  const PASSWORD_WORDS = ["pass", "pw", "mdp", "motdepasse"];
  // The word for a password in the apps' languages, from their own strings.
  const PASSWORD_PHRASES = [
    "contrasenya", "contraseña", "fjalëkalim", "fjalëkalimi", "geslo", "hasło", "heslo", "jelszó", "kata sandi",
    "kennwort", "lozinka", "mot de passe", "mật khẩu", "palavra passe", "parol", "parola", "parola d accesso",
    "parole", "parolă", "parool", "passphrase", "password", "passwort", "salasõna", "senha", "slaptažodis",
    "wachtwoord", "zaporka", "şifre", "şifrə", "κωδικός πρόσβασης", "συνθηματικό", "лозинка", "нууц үг", "парола",
    "пароль", "գաղտնաբառ", "סיסמא", "סיסמה", "كلمة السر", "كلمة المرور", "پاس ورڈ", "पासवर्ड", "পাসওয়ার্ড",
    "รหัสผ่าน", "ລະຫັດຜ່ານ", "პაროლი", "ពាក្យសម្ងាត់", "パスワード", "密码", "密碼", "비밀번호", "암호", "contrasena", "haslo",
    "sifre"];
  const CARD_NAMES = /card.?number|cardnum|cc.?num|cvc|cvv|csc|card.?code|security.?code|expir|exp.?date|cc-?exp|pan\b/i;
  const CODE_NAMES = /otp|one.?time|verification.?code|2fa|mfa|sms.?code|auth.?code|passcode|pin\b/i;
  const CARD_WORDS = ["card no", "cardno", "credit card", "creditcard", "ccn"];
  const CODE_WORDS = ["otp", "totp", "pin", "pincode", "passcode", "token", "2 fa", "tfa", "mfa", "one time", "two factor",
    "verification code", "confirmation code", "auth code", "login code", "access code", "sms code"];
  const LETTER = /[\p{L}\p{M}]/u, DIGIT = /\p{Nd}/u, UPPER = /\p{Lu}/u;
  const classOf = (c) => (LETTER.test(c) ? 1 : DIGIT.test(c) ? 2 : 0);
  function nameWords(s) {
    const cs = Array.from(String(s || ""));
    const words = [];
    let cur = "";
    let prev = "";
    for (let i = 0; i < cs.length; i++) {
      const c = cs[i], k = classOf(c);
      if (!k) {
        if (cur) words.push(cur.toLowerCase());
        cur = "";
        continue;
      }
      if (cur) {
        const pk = classOf(prev);
        const next = cs[i + 1] || "";
        if (pk !== k || (k === 1 && UPPER.test(c) && (!UPPER.test(prev) || (classOf(next) === 1 && !UPPER.test(next))))) {
          words.push(cur.toLowerCase());
          cur = "";
        }
      }
      cur += c;
      prev = c;
    }
    if (cur) words.push(cur.toLowerCase());
    return words.join(" ");
  }
  const namesOf = (el) => ["name", "id", "aria-label", "placeholder", "data-elements"].map((a) => el.getAttribute(a) || "").join(" ");
  const hasWords = (words, list) => list.some((w) => (" " + words + " ").includes(" " + w + " "));
  // A phrase in Latin, Cyrillic or Greek letters holds where a word starts; any other anywhere in the words, since some
  // languages don't put spaces between words and some join particles on.
  const SPACED = /^[\p{Script=Latin}\p{Script=Cyrillic}\p{Script=Greek}]/u;
  const phraseHeld = (words, p) => (SPACED.test(p) ? (" " + words).includes(" " + p) : words.includes(p));
  // The text of a field's first LABELS_MOST <label>s, each cut to LABEL_CHARS code points (vectors/page-look.json
  // labels): nested labels all label one field, and their text, read whole, grows with the square of their number.
  const LABELS_MOST = 8, LABEL_CHARS = 256;
  function labelsOf(el) {
    const out = [];
    for (const l of el.labels || []) {
      if (out.length === LABELS_MOST) break;
      let text = "", n = 0;
      const walk = document.createTreeWalker(l, NodeFilter.SHOW_TEXT);
      for (let t = walk.nextNode(); t && n < LABEL_CHARS; t = walk.nextNode()) {
        for (const c of t.nodeValue) {
          if (n === LABEL_CHARS) break;
          text += c;
          n++;
        }
      }
      out.push(text);
    }
    return out.join(" ");
  }
  // A password by its text: its names and its labels.
  function passwordNamed(el) {
    const text = namesOf(el) + " " + labelsOf(el);
    const words = nameWords(text);
    return PASSWORD_NAMES.test(text) || hasWords(words, PASSWORD_WORDS) || PASSWORD_PHRASES.some((p) => phraseHeld(words, p));
  }
  // A field a password could be typed into: not a box to tick, a choice or a button.
  const typable = (type) => !["checkbox", "radio", "hidden", "submit", "button", "image", "reset", "file", "range", "color"].includes(type);
  const kindOf = el => {
    const ac = (el.getAttribute('autocomplete') || '').toLowerCase();
    const t = (el.type || 'text').toLowerCase();
    const names = namesOf(el);
    const words = nameWords(names);
    if (t === 'password' || /current-password|new-password/.test(ac) ||
      (typable(t) && (el.hasAttribute('data-planque-was-password') || passwordNamed(el)))) return 'password';
    // The card and code names are the vector's (kinds.card_names,
    // kinds.code_names), over the name, id, aria-label and data-elements.
    const named = ['name', 'id', 'aria-label', 'data-elements'].map(a => el.getAttribute(a) || '').join(' ');
    if (/cc-number|cc-csc|cc-exp/.test(ac) || CARD_NAMES.test(named) || hasWords(words, CARD_WORDS)) return 'card';
    if (ac === 'one-time-code' || CODE_NAMES.test(named) || hasWords(words, CODE_WORDS)) return 'code';
    if (el.tagName === 'SELECT') return 'select';
    if (el.tagName === 'TEXTAREA') return 'textarea';
    if (['checkbox', 'radio', 'email', 'tel', 'number', 'search', 'url', 'date'].includes(t)) return t;
    return 'text';
  };
  const secret = k => k === 'password' || k === 'card' || k === 'code';
  // The person's own details, by the field's input type or autocomplete
  // token: an email, a phone, a name, a street address or a birthday
  // (kiff/tafs vectors/browser-acts.json `personal`, the extension's lists
  // word for word; a test keeps them the same). A fill into one sends it
  // (browser.Submitting). A search or filter box isn't one.
  const PERSONAL_TYPES = ['email', 'tel'];
  const PERSONAL_AUTOCOMPLETE = ['email', 'tel', 'tel-country-code', 'tel-national', 'tel-area-code', 'tel-local', 'tel-extension', 'name', 'given-name', 'additional-name', 'family-name', 'honorific-prefix', 'honorific-suffix', 'nickname', 'street-address', 'address-line1', 'address-line2', 'address-line3', 'address-level1', 'address-level2', 'address-level3', 'address-level4', 'postal-code', 'bday', 'bday-day', 'bday-month', 'bday-year'];
  const personalField = el => {
    if (el.tagName !== 'INPUT' && el.tagName !== 'TEXTAREA') return false;
    if (PERSONAL_TYPES.includes((el.getAttribute('type') || '').toLowerCase())) return true;
    return (el.getAttribute('autocomplete') || '').toLowerCase().split(/\s+/).some(w => PERSONAL_AUTOCOMPLETE.includes(w));
  };
  // What a submit sends (row 5, `form`; the owner's Chrome's formMark, case
  // for case in vectors/browser-acts.json `forms`): {method, action}, and
  // for a GET, or a POST in that enctype, with a name to send also
  // {enctype, fields} (formNames), a GET with
  // search: true where the page says it's one (searchForm), from
  // the submitter's own formmethod and formaction when it has them, else the
  // form's, read with the prototypes' own getters so a field the page names
  // method or action never stands in. method is get, post or dialog (one
  // that can't be read is post); action is the absolute address with no
  // query or fragment, which planque masks and holds to https. {host} alone,
  // the whole origin the form goes to and nothing of what's in it, when the
  // form holds a password, card, code, personal or file field, or is a GET
  // that shows no field to type in or choose from (shownField: KIFF lowers a
  // GET form's submit to a write only with its whole mark, and a GET of only
  // buttons and hidden fields, an unsubscribe or a confirm, sends what the
  // page chose, not a search); the host is empty when it can't be read (an
  // action that isn't an https address). Any other POST keeps its whole mark:
  // KIFF never lowers one, and a reviewed order's POST is held to it. Null
  // for what's no form, and a held form's dialog, which sends nothing. The
  // page's structure decides, never a word on it.
  const formSubmits = el => {
    if (el.tagName === 'BUTTON') return (el.type || 'submit') === 'submit' && !!el.form;
    return el.tagName === 'INPUT' && (el.type === 'submit' || el.type === 'image');
  };
  // The form's default button, as the browser picks it for Enter: the first
  // control in tree order that sends this form, an image button or one
  // outside it that names it by form= included.
  const defaultButton = form => [...document.querySelectorAll('button, input[type=submit], input[type=image]')].find(x => x.form === form && formSubmits(x)) || null;
  const getterOf = (proto, key) => Object.getOwnPropertyDescriptor(proto, key).get;
  const FORM_GETS = {method: getterOf(HTMLFormElement.prototype, 'method'), action: getterOf(HTMLFormElement.prototype, 'action'), enctype: getterOf(HTMLFormElement.prototype, 'enctype')};
  const SUBMITTER_GETS = {
    BUTTON: {method: getterOf(HTMLButtonElement.prototype, 'formMethod'), action: getterOf(HTMLButtonElement.prototype, 'formAction'), enctype: getterOf(HTMLButtonElement.prototype, 'formEnctype')},
    INPUT: {method: getterOf(HTMLInputElement.prototype, 'formMethod'), action: getterOf(HTMLInputElement.prototype, 'formAction'), enctype: getterOf(HTMLInputElement.prototype, 'formEnctype')},
  };
  const FORM_UNHELD = ['hidden', 'submit', 'button', 'image', 'reset'];
  // A field the person can see and type in or choose from (the owner's
  // Chrome's shownField, line for line, case for case in the vector's
  // forms): a one-line text or search field (by the input's own type getter,
  // so a type the browser doesn't know reads as text), a textarea or a
  // select; enabled (a disabled fieldset included), not read-only and not
  // under an inert box; rendered, with no hidden, collapsed or fully
  // transparent box on it or above it, and no clip-path or clip on it or
  // above it; and at least FORM_SHOWN_MIN pixels each way after every box
  // around it that clips its overflow or its paint (contain: paint) has cut it (one that scrolls cuts at
  // what its scrolling reaches, and shows the field in its own view) and
  // after the page has: further down a page that scrolls counts, past the
  // edge of one that can't (overflow hidden on the root, or on the body,
  // which passes it to the page) doesn't.
  const FORM_SHOWN_TYPES = new Set(['text', 'search']);
  const FORM_SHOWN_MIN = 8;
  const shownField = x => {
    if (x.tagName === "INPUT" ? !FORM_SHOWN_TYPES.has(x.type) : x.tagName !== "TEXTAREA" && x.tagName !== "SELECT") return false;
    if (x.matches(":disabled") || x.readOnly === true || x.closest("[inert]")) return false;
    if (typeof x.checkVisibility !== "function" || !x.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) return false;
    const root = document.documentElement;
    const rootStyle = getComputedStyle(root);
    const bodyStyle = document.body ? getComputedStyle(document.body) : rootStyle;
    // The root's overflow, else the body's, is the page's own (the body's passes to the page when the root's is visible).
    const pageOverflowX = rootStyle.overflowX !== "visible" ? rootStyle.overflowX : bodyStyle.overflowX;
    const pageOverflowY = rootStyle.overflowY !== "visible" ? rootStyle.overflowY : bodyStyle.overflowY;
    const bodyIsPage = rootStyle.overflowX === "visible" && rootStyle.overflowY === "visible";
    const r = x.getBoundingClientRect();
    let left = r.left;
    let top = r.top;
    let right = r.right;
    let bottom = r.bottom;
    const scrolls = (v) => v === "auto" || v === "scroll";
    for (let a = x; a; a = a.parentElement) {
      const style = a === root ? rootStyle : getComputedStyle(a);
      if (style.clipPath !== "none" || (style.clip && style.clip !== "auto")) return false;
      if (a === x || a === root || (a === document.body && bodyIsPage)) continue;
      const box = a.getBoundingClientRect();
      // `contain: paint` (also in `content` and `strict`) clips as overflow other than visible does.
      const paints = /\b(paint|content|strict)\b/.test(style.contain || "");
      // A box that clips cuts the field to itself. One that scrolls cuts it to what its scrolling reaches, then shows it in
      // its own view, where scrolling brings it, for the boxes and the page around it to cut in turn.
      if (scrolls(style.overflowX)) {
        const from = box.left - a.scrollLeft;
        const width = Math.min(Math.min(right, from + Math.max(a.scrollWidth, box.width)) - Math.max(left, from), box.width);
        left = box.left;
        right = box.left + width;
      } else if (style.overflowX !== "visible" || paints) {
        left = Math.max(left, box.left);
        right = Math.min(right, box.right);
      }
      if (scrolls(style.overflowY)) {
        const from = box.top - a.scrollTop;
        const height = Math.min(Math.min(bottom, from + Math.max(a.scrollHeight, box.height)) - Math.max(top, from), box.height);
        top = box.top;
        bottom = box.top + height;
      } else if (style.overflowY !== "visible" || paints) {
        top = Math.max(top, box.top);
        bottom = Math.min(bottom, box.bottom);
      }
    }
    // The page: all of it where it scrolls, only what's in view where it can't.
    if (scrolls(pageOverflowX) || pageOverflowX === "visible") {
      left = Math.max(left, -window.scrollX);
      right = Math.min(right, -window.scrollX + Math.max(root.scrollWidth, root.clientWidth));
    } else {
      left = Math.max(left, 0);
      right = Math.min(right, root.clientWidth);
    }
    if (scrolls(pageOverflowY) || pageOverflowY === "visible") {
      top = Math.max(top, -window.scrollY);
      bottom = Math.min(bottom, -window.scrollY + Math.max(root.scrollHeight, root.clientHeight));
    } else {
      top = Math.max(top, 0);
      bottom = Math.min(bottom, root.clientHeight);
    }
    return right - left >= FORM_SHOWN_MIN && bottom - top >= FORM_SHOWN_MIN;
  };
  // What a GET form can send, by its structure at the read (the owner's
  // Chrome's formNames, case for case): each name with the most times it can
  // go out. Every enabled field with a name counts once (a hidden one too, a
  // radio group once in all, a multiple select once per option that can be
  // picked), and of the buttons only the submitter, by its own name (an image
  // button as name.x and name.y). Never a value. Null for a form with a
  // custom element or a dirname, and when it passes KIFF's bounds (FORM_MAX:
  // 64 names, each sent at most 64 times, each at most 128 bytes of UTF-8
  // with no control character, 2,048 bytes in all): such a form says its
  // host alone.
  const FORM_MAX = {names: 64, count: 64, name: 128, total: 2048};
  const FORM_ELEMENTS = getterOf(HTMLFormElement.prototype, 'elements');
  const NAME_OF = el => Element.prototype.getAttribute.call(el, 'name') || '';
  const formNames = (submitter, fields, form) => {
    // A form-associated custom element sends whatever names its script sets
    // (setFormValue), and a dirname sends a name the structure doesn't show
    // for every input type: either says its host alone.
    const listed = [...FORM_ELEMENTS.call(form)];
    if (listed.some(e => e.localName.includes('-'))) return null;
    if ([...fields, ...(submitter ? [submitter] : [])].some(x => Element.prototype.hasAttribute.call(x, 'dirname'))) return null;
    // No prototype: a field named constructor, toString or __proto__ is a name
    // like any other.
    const names = Object.create(null);
    const radios = new Set();
    const add = name => {
      if (name) names[name] = (names[name] || 0) + 1;
    };
    for (const x of fields) {
      if (Element.prototype.matches.call(x, ':disabled')) continue;
      const name = NAME_OF(x);
      const t = x.tagName === 'INPUT' ? (Element.prototype.getAttribute.call(x, 'type') || '').toLowerCase() : '';
      if (x.tagName === 'INPUT' && ['submit', 'button', 'image', 'reset'].includes(t)) continue;
      if (t === 'radio') {
        if (name && !radios.has(name)) {
          radios.add(name);
          add(name);
        }
        continue;
      }
      if (x.tagName === 'SELECT' && x.multiple) {
        // Only an option that can be picked goes out.
        for (let i = 0; i < x.options.length; i++) {
          if (!Element.prototype.matches.call(x.options[i], ':disabled')) add(name);
        }
      } else {
        add(name);
      }
    }
    if (submitter && !Element.prototype.matches.call(submitter, ':disabled')) {
      const name = NAME_OF(submitter);
      if (submitter.tagName === 'INPUT' && (Element.prototype.getAttribute.call(submitter, 'type') || '').toLowerCase() === 'image') {
        add(name ? name + '.x' : 'x');
        add(name ? name + '.y' : 'y');
      } else {
        add(name);
      }
    }
    const list = Object.keys(names);
    if (list.length > FORM_MAX.names) return null;
    let total = 0;
    for (const name of list) {
      const bytes = new TextEncoder().encode(name).length;
      if (names[name] > FORM_MAX.count || bytes > FORM_MAX.name || !name.isWellFormed() || /[\u0000-\u001f\u007f-\u009f]/.test(name)) return null;
      total += bytes;
    }
    return total > FORM_MAX.total ? null : names;
  };
  // How and where form goes when submitter sends it: the submitter's own
  // formmethod and formaction, else the form's; an action that isn't there is
  // the page's own address. Null when it can't be read.
  const formGoes = (submitter, form) => {
    const own = submitter ? SUBMITTER_GETS[submitter.tagName] : null;
    let method, to;
    try {
      method = own && submitter.hasAttribute('formmethod') ? own.method.call(submitter) : FORM_GETS.method.call(form);
      to = new URL(String(own && submitter.hasAttribute('formaction') ? own.action.call(submitter) : FORM_GETS.action.call(form)));
    } catch (e) {
      return null;
    }
    method = typeof method === 'string' ? method.toLowerCase() : '';
    if (!['get', 'post', 'dialog'].includes(method)) method = 'post';
    return {method, to};
  };
  // Whether the page itself says that form is a search (the owner's Chrome's
  // searchForm, case for case): it, or a box around it, is a search landmark
  // (role=search, or the search element), or each of its fields that a person
  // types in is of type search. Never with a field of several lines or an
  // editable box in it, which take a message. No word on the page is read.
  const FORM_UNTYPED = [...FORM_UNHELD, 'checkbox', 'radio', 'range', 'color'];
  const FORM_EDITABLE = '[contenteditable]:not([contenteditable="false" i])';
  const searchForm = (fields, form) => {
    if (fields.some(x => x.tagName === 'TEXTAREA') || Element.prototype.querySelector.call(form, FORM_EDITABLE)) return false;
    if (Element.prototype.closest.call(form, 'search:not([role]), [role=search i]')) return true;
    const typed = fields.filter(x => x.tagName === 'INPUT' && !FORM_UNTYPED.includes(x.type));
    return typed.length > 0 && typed.every(x => x.type === 'search');
  };
  // How a form goes out: a GET as a query, and a POST as the submitter's own
  // formenctype says, else the form's.
  const URLENCODED = 'application/x-www-form-urlencoded';
  const enctypeOf = (method, submitter, form) => {
    if (method !== 'post') return URLENCODED;
    const own = submitter && submitter.hasAttribute('formenctype') ? SUBMITTER_GETS[submitter.tagName] : null;
    return own ? own.enctype.call(submitter) : FORM_GETS.enctype.call(form);
  };
  // The kinds of a person's detail a form has a field for (browser.FormHolds,
  // in that order), for a mark that says its host alone: by the field's input
  // type and autocomplete token, never a word on it; a password, card or code
  // field as kindOf finds it. A box to tick, a radio or a select sends one of
  // the page's own values, and a hidden field the page's own: neither is a
  // detail of anybody's. Any other field it can't place is "other".
  const HOLDS = ['name', 'address', 'email', 'phone', 'password', 'card', 'code', 'file', 'other'];
  const NAME_AUTOCOMPLETE = ['name', 'given-name', 'additional-name', 'family-name', 'honorific-prefix', 'honorific-suffix', 'nickname'];
  const ADDRESS_AUTOCOMPLETE = ['street-address', 'address-line1', 'address-line2', 'address-line3', 'address-level1', 'address-level2', 'address-level3', 'address-level4', 'postal-code', 'country', 'country-name'];
  const holdOf = x => {
    const t = (x.getAttribute('type') || '').toLowerCase();
    if (x.tagName === 'INPUT' && t === 'file') return 'file';
    const k = kindOf(x);
    if (secret(k)) return k;
    const ac = (x.getAttribute('autocomplete') || '').toLowerCase().split(/\s+/);
    if (ac.includes('email') || x.tagName === 'INPUT' && t === 'email') return 'email';
    if (ac.some(w => w.startsWith('tel')) || x.tagName === 'INPUT' && t === 'tel') return 'phone';
    if (ac.some(w => NAME_AUTOCOMPLETE.includes(w))) return 'name';
    if (ac.some(w => ADDRESS_AUTOCOMPLETE.includes(w))) return 'address';
    if (x.tagName === 'SELECT' || x.tagName === 'INPUT' && (t === 'checkbox' || t === 'radio')) return null;
    return 'other';
  };
  const holdsOf = fields => {
    const kinds = new Set();
    for (const x of fields) {
      const t = (x.getAttribute('type') || '').toLowerCase();
      if (x.disabled || x.tagName === 'INPUT' && FORM_UNHELD.includes(t)) continue;
      const k = holdOf(x);
      if (k) kinds.add(k);
    }
    return HOLDS.filter(k => kinds.has(k));
  };
  const formMark = (submitter, form) => {
    if (!(form instanceof HTMLFormElement)) return null;
    const fields = [...document.querySelectorAll('input, textarea, select')].filter(x => x.form === form);
    const held = fields.some(x => {
      const t = (x.getAttribute('type') || '').toLowerCase();
      if (x.tagName === 'INPUT' && FORM_UNHELD.includes(t)) return false;
      if (t === 'file') return true;
      return secret(kindOf(x)) || personalField(x);
    });
    const goes = formGoes(submitter, form);
    if (!goes) return {host: ''};
    const {method, to} = goes;
    if (held && method === 'dialog') return null;
    const host = {host: to.protocol === 'https:' ? to.origin : ''};
    if (held && host.host) host.holds = holdsOf(fields);
    if (method !== 'dialog' && !host.host || held || method === 'get' && !fields.some(shownField)) return host;
    to.search = '';
    to.hash = '';
    const enctype = enctypeOf(method, submitter, form);
    if (method === 'dialog' || enctype !== URLENCODED && enctype !== 'multipart/form-data') return {method, action: to.href};
    const names = formNames(submitter, fields, form);
    if (names === null) return method === 'get' ? host : {method, action: to.href};
    if (Object.keys(names).length === 0) return {method, action: to.href};
    const mark = {method, action: to.href, enctype, fields: names};
    if (method === 'get' && searchForm(fields, form)) mark.search = true;
    return mark;
  };
  const formMarks = new Map();
  // Run with formWant (session.go Do: a click whose step says what its form
  // sends, a mark Matches found to be the read's), this script reads nothing.
  // It arms the submit guard and answers its state, which the worker alone
  // holds: stopped, once the guard stopped a submit. A submit whose own
  // submitter and form send otherwise than the mark (the page's script
  // changed the form after the read) is stopped before anything goes, and
  // the act then fails at its request (formhold.go). formWant is bound by the
  // worker around this script, never a name the page can set.
  if (formWant) {
    const sameNames = (a, b) => {
      const ka = Object.keys(a || {}), kb = Object.keys(b || {});
      return ka.length === kb.length && ka.every(k => Object.prototype.hasOwnProperty.call(b, k) && a[k] === b[k]);
    };
    // A mark that names its fields is held to them too (what the form can
    // send now must be what the read found); planque takes a step's form only
    // when it is the read's own mark (Matches), so a two-key mark here is one
    // the read gave. A mark that says its host alone holds the form to that
    // host, whatever else the form says by then.
    const hostOf = m => m.host !== undefined ? m.host : new URL(m.action).origin;
    const same = m => formWant.host !== undefined ? !!m && hostOf(m) === formWant.host : !!m && m.method === formWant.method && m.action === formWant.action &&
      (!formWant.fields || (m.enctype || '') === (formWant.enctype || '') && sameNames(m.fields, formWant.fields));
    const state = {stopped: false};
    const guard = e => {
      if (same(formMark(e.submitter || null, e.target))) return;
      state.stopped = true;
      e.preventDefault();
      e.stopImmediatePropagation();
    };
    window.addEventListener('submit', guard, true);
    setTimeout(() => window.removeEventListener('submit', guard, true), 10000);
    return state;
  }
  // What each press sends, all of it, what the page hides included: the
  // worker makes a digest of it (sends.go), and none of this leaves it. A
  // list of fields stands once, however many buttons send it: a press is
  // [method, address, enctype, the submitter's own name and value, which
  // lists]. A press that sends no form of its own is a script's: it may send
  // anything on the page, so it's the page's whole address and every field.
  // A secret field the person types in says only whether it's filled; what a
  // hidden one holds is the page's own. One with no name stands by its id,
  // since a script can send it. What's written in no field of a form is in
  // every press, since a mail's script reads its message there as the form
  // goes: the page's editors, and the fields in its open shadow roots and in
  // its own site's frames (written). A press whose form can't be read whole (a
  // custom element's own value, a dirname) says nothing, and nor does any
  // where the editors hold more than WRITTEN_MAX characters. What a page's
  // script adds as the form goes isn't here: nothing shows it before.
  const VALUES = {
    INPUT: getterOf(HTMLInputElement.prototype, 'value'),
    TEXTAREA: getterOf(HTMLTextAreaElement.prototype, 'value'),
    BUTTON: getterOf(HTMLButtonElement.prototype, 'value'),
  };
  const sentOf = x => {
    if (Element.prototype.matches.call(x, ':disabled')) return [];
    const name = NAME_OF(x) || '#' + (Element.prototype.getAttribute.call(x, 'id') || '');
    const t = (x.type || '').toLowerCase();
    if (x.tagName === 'INPUT' && ['submit', 'button', 'image', 'reset'].includes(t)) return [];
    if (x.tagName === 'SELECT') {
      return [...x.options].filter(o => o.selected && !Element.prototype.matches.call(o, ':disabled')).map(o => [name, o.value]);
    }
    if (t === 'checkbox' || t === 'radio') return x.checked ? [[name, VALUES.INPUT.call(x)]] : [];
    if (t === 'file') return [...(x.files || [])].map(f => [name, f.name, f.size]);
    const value = VALUES[x.tagName].call(x);
    return [t !== 'hidden' && secret(kindOf(x)) ? [name, value !== ''] : [name, value]];
  };
  const sends = {lists: [], presses: []};
  const listOf = new Map();
  const pressOf = new Map();
  const listed = (key, fields) => {
    if (!listOf.has(key)) listOf.set(key, sends.lists.push(fields.flatMap(sentOf)) - 1);
    return listOf.get(key);
  };
  const said = press => sends.presses.push(press) - 1;
  const FIELDS = 'input, textarea, select';
  const everyField = () => [...document.querySelectorAll(FIELDS)];
  // Every element that matches in root and in each open shadow root under it.
  const deepAll = (root, selector) => [...root.querySelectorAll(selector),
    ...[...root.querySelectorAll('*')].flatMap(x => x.shadowRoot ? deepAll(x.shadowRoot, selector) : [])];
  // doc, and the documents of its frames that its own scripts can read.
  const documentsOf = doc => [doc, ...deepAll(doc, 'iframe, frame').flatMap(f => f.contentDocument ? documentsOf(f.contentDocument) : [])];
  const WRITTEN_MAX = 1 << 20;
  const bare = document.implementation.createHTMLDocument('');
  // What's written in an editor, without the refs this script puts on the page.
  const textOf = x => {
    const copy = bare.importNode(x, true);
    for (const e of copy.querySelectorAll('[data-planque-ref]')) e.removeAttribute('data-planque-ref');
    return copy.innerHTML;
  };
  // The lists' own of what stands in no field of a form of this document, -1 when it's too long to say.
  const written = (() => {
    const docs = documentsOf(document);
    const texts = docs.flatMap(d => [...deepAll(d, '[contenteditable]:not([contenteditable="false"]), [role="textbox"]')
      .filter(x => !Element.prototype.matches.call(x, FIELDS)), ...(d.designMode === 'on' && d.body ? [d.body] : [])]).map(textOf);
    if (texts.reduce((n, x) => n + x.length, 0) > WRITTEN_MAX) return -1;
    const fields = docs.flatMap(d => deepAll(d, FIELDS)).filter(x => !x.form || x.getRootNode() !== document);
    return sends.lists.push([texts, fields.flatMap(sentOf)]) - 1;
  })();
  // Which press of sends.presses submitter makes of form, -1 when it can't be said.
  const pressed = (submitter, form) => {
    if (written < 0) return -1;
    if (!(form instanceof HTMLFormElement)) {
      if (!pressOf.has(document)) pressOf.set(document, said(['page', String(location.href).split('#')[0], [listed(document, everyField()), written]]));
      return pressOf.get(document);
    }
    const key = submitter || form;
    if (pressOf.has(key)) return pressOf.get(key);
    const fields = everyField().filter(x => x.form === form);
    const goes = formGoes(submitter, form);
    let press = -1;
    if (goes && ![...FORM_ELEMENTS.call(form)].some(e => e.localName.includes('-')) &&
      ![...fields, ...(submitter ? [submitter] : [])].some(x => Element.prototype.hasAttribute.call(x, 'dirname'))) {
      // A get's own query is replaced by its fields.
      if (goes.method === 'get') goes.to.search = '';
      goes.to.hash = '';
      const enctype = submitter && submitter.hasAttribute('formenctype') ? submitter.formEnctype : Element.prototype.getAttribute.call(form, 'enctype') || '';
      press = said([goes.method, goes.to.href, enctype, submitter ? [NAME_OF(submitter), VALUES[submitter.tagName].call(submitter)] : null, [listed(form, fields), written]]);
    }
    pressOf.set(key, press);
    return press;
  };
  const skip = t => ['hidden', 'submit', 'button', 'image', 'reset', 'file'].includes(t);
  const fields = [...document.querySelectorAll('input, select, textarea')]
    .filter(el => !skip((el.type || '').toLowerCase()) && !el.disabled && visible(el))
    .map(el => {
      const k = kindOf(el);
      const f = {ref: ref(el, 'f'), label: name(el), kind: k};
      if (personalField(el)) f.personal = true;
      f.press = pressed(el.form && defaultButton(el.form), el.form);
      // What a request says its value under: for planque, never for a taf.
      if (NAME_OF(el)) f.name = NAME_OF(el).slice(0, FORM_MAX.name);
      // Enter in a one-line field sends its form as its default button would.
      if (el.tagName === 'INPUT' && el.form) {
        if (!formMarks.has(el.form)) formMarks.set(el.form, formMark(defaultButton(el.form), el.form));
        const mark = formMarks.get(el.form);
        if (mark) f.form = mark;
      }
      if (secret(k)) {
        // Whether it holds anything, never what: no picture is taken while
        // a card, password or code field holds a value.
        f.masked = true;
        if ((el.value || '') !== '') f.filled = true;
      } else if (el.tagName === 'SELECT') {
        f.value = clean(el.value);
        f.options = [...el.options].map(o => clean(o.textContent)).slice(0, 50);
      } else if (k === 'checkbox' || k === 'radio') {
        f.value = el.checked ? 'on' : '';
      } else {
        f.value = (el.value || '').slice(0, 500);
      }
      return f;
    });
  const formOf = el => el.form || el.closest('form');
  const cardForm = el => {
    const f = formOf(el);
    return !!f && [...f.querySelectorAll('input')].some(i => kindOf(i) === 'card');
  };
  const orderPath = /checkout|order|pay|purchase|buy|kauf|bestell|commande|achat|pedido|compra|acquist|koop|betal/i;
  const orderAttrs = /place.?order|submit.?order|checkout.?submit|buy.?now|one.?click|pay.?now|purchase|place-order|btn-buy|btn-pay|order-button|buy-button/;
  // What says that a press places an order: a fact (a card field in its form, the page's own data, a payment provider's
  // button), or a word alone, in the address its form goes to or in its own attributes. A word is told apart
  // (order_words): an address page posts to /order too, so one asks and never refuses (browser.go, MayOrder).
  const orderFact = el => cardForm(el) ||
    !!el.closest('[itemtype*="BuyAction"], [itemtype*="PayAction"], [itemtype*="OrderAction"]') ||
    !!el.closest('[data-stripe], [id*="paypal"], [class*="paypal"], [id*="stripe"], [class*="stripe-button"], [class*="apple-pay"], [class*="google-pay"]');
  const orderWords = el => {
    const f = formOf(el);
    const action = el.getAttribute('formaction') || (f && f.getAttribute('action')) || '';
    if (action && orderPath.test(action.split('?')[0])) return true;
    const attrs = ((el.id || '') + ' ' + (el.className && el.className.baseVal !== undefined ? '' : el.className || '') + ' ' +
      (el.getAttribute('name') || '') + ' ' + (el.getAttribute('data-testid') || '') + ' ' + (el.getAttribute('data-action') || '')).toLowerCase();
    return orderAttrs.test(attrs);
  };
  const controls = [...document.querySelectorAll('button, input[type=submit], input[type=button], input[type=image], [role=button], summary')]
    .filter(el => !el.disabled && visible(el))
    .map(el => {
      const c = {ref: ref(el, 'c'), label: name(el)};
      const t = (el.type || '').toLowerCase();
      if (formOf(el) && ((el.tagName === 'BUTTON' && t !== 'button') || t === 'submit' || t === 'image')) c.submits = true;
      if (orderFact(el)) c.places_order = true;
      else if (orderWords(el)) c.places_order = c.order_words = true;
      const sender = formSubmits(el) && el.form;
      c.press = pressed(sender ? el : null, sender || null);
      if (sender) {
        const mark = formMark(el, el.form);
        if (mark) c.form = mark;
      }
      return c;
    });
  const links = [...document.querySelectorAll('a[href]')]
    .filter(el => visible(el) && /^https?:/.test(el.href))
    .slice(0, 200)
    .map(el => ({ref: ref(el, 'l'), label: name(el), url: el.href}));
  const paymentFrame = [...document.querySelectorAll('iframe')]
    .some(f => /stripe|paypal|adyen|braintree|checkout\.com|klarna|mollie|squareup|worldpay|payment|card/i.test((f.src || '') + ' ' + (f.name || '') + ' ' + (f.title || '')));

  // The checkout's total: one amount next to a "total" word, in one
  // currency. Two different candidates, or none, is no total read.
  const codes = 'EUR|USD|GBP|CHF|SEK|NOK|DKK|PLN|CZK|HUF|JPY|CAD|AUD|NZD|HKD|SGD|BRL|MXN';
  // A figure is a whole number: grouped by threes ("1,299.00", "1.299,00",
  // "1 299,00", "1'299.00") or not grouped at all ("1299", "1299,00"),
  // never a part of one. It starts after no digit or separator and ends
  // before no digit, so "€1299" is 1299, never 129 or 299, and "1,299.5" is
  // no figure.
  // A space (plain, no-break or narrow) groups thousands only where the
  // decimal mark is a comma or there is none ("1 299,00", "12 000"), and
  // never right after a quantity's x, × or word ("x2 149 EUR", "Qty 3
  // 149,00 €"): "x2 149.00" is a quantity and a price, never 2149. A figure
  // right after a digit and a space isn't read at all, nor one followed by
  // a space and three digits ("EUR 2 149.00"): such a line gives no figure
  // rather than a wrong one.
  const figure = "(?<![\\d.,'’]|\\d\\s)(\\d{1,3}(?:[.,'’]\\d{3})+(?:[.,]\\d{2})?|(?<!(?:(?:^|[^A-Za-z])[xX×]|\\b(?:[Qq]ty|QTY|[Qq]té|[Mm]enge|[Aa]nzahl|[Qq]uantity|[Qq]uantité|[Qq]uantità|[Cc]antidad|[Cc]ant|[Aa]a?ntall?|[Qq]uantidade|[Qq]td|[Ii]lość|[Ss]tk|[Ss]tück)\\.?:?)\\s?)\\d{1,3}(?:\\s\\d{3})+(?:,\\d{2})?|\\d+(?:[.,]\\d{2})?)(?![.,'’]?\\d|\\s\\d{3}(?!\\d))";
  // A "$" is a dollar, and which one is what's written beside it: "CA$12",
  // "CAD $12", "$12 CAD", "12,00 $ CA". "R$" is no dollar at all.
  const money = new RegExp('(?:(' + codes + ')\\s?[$€£]?|(?:(?<![A-Z])([A-Z]{1,3})(?=\\$))?([€$£]))\\s?' + figure + '(?:\\s?(' + codes + ')(?![A-Za-z]|\\s?\\d))?|' +
    figure + '\\s?(?:(' + codes + ')|([€$£])(?:\\s?(' + codes + '|US|CA|AU|NZ)(?![A-Za-z]))?)', 'g');
  const beside = {US: 'USD', C: 'CAD', CA: 'CAD', A: 'AUD', AU: 'AUD', NZ: 'NZD', HK: 'HKD', S: 'SGD', SG: 'SGD', MX: 'MXN', R: 'BRL'};
  // One that stands alone is the one dollar that the page names: in what it
  // tells machines of its prices, else by its code in its text. None, or two,
  // and the amount has no currency: it's said as the page shows it. What a
  // page's language says is who reads it, and never what it charges.
  const dollars = ['USD', 'CAD', 'AUD', 'NZD', 'HKD', 'SGD', 'MXN'];
  const dollar = (() => {
    const one = list => {
      const said = [...new Set(list)];
      return said.length === 1 && dollars.includes(said[0]) ? said[0] : '';
    };
    const told = [...document.querySelectorAll('meta[property$="price:currency"], [itemprop="priceCurrency"]')]
      .map(el => clean(el.getAttribute('content') || el.textContent).toUpperCase());
    for (const el of document.querySelectorAll('script[type="application/ld+json"]')) {
      for (const m of el.textContent.matchAll(/"priceCurrency"\s*:\s*"([A-Za-z]{3})"/g)) told.push(m[1].toUpperCase());
    }
    if (told.length) return one(told);
    const text = document.body ? document.body.innerText : '';
    const named = [...text.matchAll(new RegExp('\\b(' + dollars.join('|') + ')\\b', 'g'))].map(m => m[1]);
    return one(named);
  })();
  const currencyOf = (sign, near) => sign === '€' ? 'EUR' : sign === '£' ? 'GBP' : near ? beside[near] || (codes.split('|').includes(near) ? near : '') : dollar;
  // Each amount is written at its currency's ISO 4217 exponent, as planque
  // and KIFF count it: two decimals for every code above but JPY, which has
  // none ("JPY 1,200" is "1200"; HUF keeps two, as ISO has it). A yen amount
  // with decimals other than zeros keeps them ("JPY 1,200.50" is "1200.50"),
  // which no one counts as yen: no amount, never 1200 or 120050. "¥" alone
  // isn't in the symbol map, so a yen page reads only with its code.
  const exponent = {JPY: 0};
  const normalize = (s, cur) => {
    s = s.replace(/\s/g, '');
    const m = s.match(/^(.*?)([.,])(\d{2})$/);
    let whole = s, cents = '00';
    if (m) { whole = m[1]; cents = m[3]; }
    whole = whole.replace(/[.,'’]/g, '');
    if (exponent[cur] === 0 && cents === '00') return whole;
    return whole + '.' + cents;
  };
  const amounts = text => {
    const out = [];
    for (const m of text.matchAll(money)) {
      const amt = m[4] || m[6];
      if (amt) {
        const cur = m[1] || m[7] || (m[3] ? currencyOf(m[3], m[2] || m[5]) : currencyOf(m[8], m[9]));
        out.push({amount: normalize(amt, cur), currency: cur});
      }
    }
    return out;
  };
  const totalWord = /\b(total|totale|gesamt(?:betrag|summe|preis)?|summe|totaal|montant total|importe total|a pagar|à payer|zu zahlen|da pagare|te betalen|to pay|amount due)\b/i;
  const strong = /grand total|order total|total to pay|to pay|a pagar|à payer|zu zahlen|da pagare|te betalen|importe total|montant total|gesamtbetrag|amount due/i;
  const own = el => [...el.childNodes].filter(c => c.nodeType === 3).map(c => c.textContent).join(' ');
  const found = [];
  for (const el of document.body ? document.body.querySelectorAll('*') : []) {
    if (['SCRIPT', 'STYLE', 'INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName) || !visible(el)) continue;
    const text = clean(el.textContent);
    if (text.length > 160 || !totalWord.test(text)) continue;
    let candidates = amounts(text);
    if (candidates.length === 0 && el.parentElement) candidates = amounts(clean(el.parentElement.textContent).slice(0, 240));
    if (candidates.length === 0 && el.nextElementSibling) candidates = amounts(clean(el.nextElementSibling.textContent));
    if (candidates.length === 0) continue;
    // A row that names several amounts (a subtotal and a total) gives the last.
    const a = candidates[candidates.length - 1];
    found.push({...a, strong: strong.test(text)});
  }
  const distinct = list => [...new Set(list.map(a => a.amount + ' ' + a.currency))];
  let total = null;
  const strongOnes = found.filter(a => a.strong);
  if (distinct(strongOnes).length === 1) total = strongOnes[0];
  else if (distinct(found).length === 1) total = found[0];
  // The lines: rows (table rows, list items) with an amount in the total's
  // currency that aren't a total, a subtotal, shipping, tax or a discount;
  // the quantity from "× 2", "x 2" or "qty 2", else 1; the item is the
  // row's words before the amount.
  const notLine = /\b(sub.?total|total|totale|gesamt|summe|totaal|montant|importe|shipping|delivery|livraison|versand|envío|envio|spedizione|verzend|tax|vat|tva|mwst|iva|btw|discount|coupon|rabatt|remise|descuento|sconto|korting|desconto)\b/i;
  const qtyWord = /(?:×|x|qty\.?|quantity|menge|cantidad|quantité|quantità|aantal|qtd)\s*:?\s*(\d{1,4})|(\d{1,4})\s*(?:×|x)\b/i;
  const lines = [];
  if (total) {
    const seen = new Set();
    for (const row of document.querySelectorAll('tr, li, [class*="line"], [class*="item"]')) {
      if (!visible(row) || row.querySelector('tr, li')) continue;
      // Cells joined with a separator: a row's text content runs them
      // together ("Blue pen × 2" and "2.50" would read as 22.50).
      const text = row.children.length > 1 ? [...row.children].map(c => clean(c.textContent)).filter(Boolean).join(' | ') : clean(row.textContent);
      if (text.length > 200 || notLine.test(text)) continue;
      const found = amounts(text).filter(a => a.currency === total.currency);
      if (found.length === 0) continue;
      const price = found[found.length - 1];
      const q = text.match(qtyWord);
      const quantity = q ? parseInt(q[1] || q[2], 10) : 1;
      let item = text.replace(money, '').replace(qtyWord, '').replace(/[—–\-:|]+\s*$/, '').replace(/^\s*[—–\-:|]+/, '');
      item = clean(item).replace(/[—–\-:|,]+$/, '').trim();
      if (!item) continue;
      const key = item + '|' + quantity + '|' + price.amount;
      if (seen.has(key)) continue;
      seen.add(key);
      lines.push({item, quantity, price: price.amount});
    }
  }
  // Shipping and tax: the one amount, in the total's currency, on a short
  // element that names it and isn't a total ("Total incl. VAT" isn't
  // tax). None, or two that differ, is none read.
  const shippingWord = /\b(shipping|delivery|livraison|frais de port|versand|envío|envio|spedizione|verzending|verzendkosten)\b/i;
  const taxWord = /\b(tax|taxes|vat|tva|mwst|ust|iva|btw)\b/i;
  const rowAmount = word => {
    if (!total) return '';
    const vals = new Set();
    for (const el of document.body ? document.body.querySelectorAll('*') : []) {
      if (['SCRIPT', 'STYLE', 'INPUT', 'TEXTAREA', 'SELECT', 'OPTION', 'LABEL'].includes(el.tagName) || !visible(el)) continue;
      const text = clean(el.textContent);
      if (text.length > 80 || !word.test(text) || totalWord.test(text)) continue;
      let c = amounts(text);
      // An element with two different amounts in it is a whole table or
      // block, not the row that names one: its last amount isn't the row's.
      if (new Set(c.map(a => a.amount + a.currency)).size > 1) continue;
      if (c.length === 0 && el.nextElementSibling) c = amounts(clean(el.nextElementSibling.textContent).slice(0, 80));
      c = c.filter(a => a.currency === total.currency);
      if (c.length) vals.add(c[c.length - 1].amount);
    }
    return vals.size === 1 ? [...vals][0] : '';
  };
  const shipping = rowAmount(shippingWord);
  const tax = rowAmount(taxWord);
  // Whether the total includes the tax, as the page's own words say it on a
  // short element naming the tax or the total: "incl. VAT", "TTC", "inkl.
  // MwSt.", "IVA incluido" / "excl. VAT", "HT", "zzgl. MwSt.", "+ VAT". Said
  // both ways, or not at all, it's unknown (left out): never guessed.
  const taxExcl = /\b(excl\.?|excluding|exclusive of|not included|hors taxes?|ht|exkl\.?|zzgl\.?|zuzüglich|sin iva|iva esclusa|iva escluso|exclusief|excl\. btw)\b|\+\s*(vat|tax|tva|mwst|iva|btw)\b/i;
  const taxIncl = /\b(incl\.?|included|including|inclus|incluse|ttc|inkl\.?|inklusive|enthalten|incluido|incluida|incluidos|incluso|inclusa|inclusi|inclusief|inbegrepen)\b/i;
  let taxIncluded = null;
  if (total) {
    let inc = false, exc = false;
    for (const el of document.body ? document.body.querySelectorAll('*') : []) {
      if (['SCRIPT', 'STYLE', 'INPUT', 'TEXTAREA', 'SELECT', 'OPTION'].includes(el.tagName) || !visible(el) || el.children.length > 3) continue;
      const text = clean(el.textContent);
      if (text.length > 80 || !(taxWord.test(text) || totalWord.test(text) || /\b(ht|ttc)\b/i.test(text))) continue;
      if (taxExcl.test(text)) exc = true; else if (taxIncl.test(text) && taxWord.test(text) || /\bttc\b/i.test(text)) inc = true;
    }
    if (inc !== exc) taxIncluded = inc;
  }

  // The merchant: its structured data's organization or store, else the
  // site name it gives. The country only as a two-letter code it states.
  const ld = [...document.querySelectorAll('script[type="application/ld+json"]')].flatMap(el => {
    try {
      const j = JSON.parse(el.textContent);
      const list = Array.isArray(j) ? j : (j && j['@graph'] ? j['@graph'] : [j]);
      return list.filter(o => o && typeof o === 'object');
    } catch (e) { return []; }
  });
  const org = ld.find(o => /\b(Organization|Corporation|Store|OnlineStore|OnlineBusiness|LocalBusiness)\b/.test([].concat(o['@type'] || []).join(' ')));
  const og = document.querySelector('meta[property="og:site_name"]');
  const merchantName = clean(String((org && typeof org.name === 'string' && org.name) || (og && og.getAttribute('content')) || '')).slice(0, 120);
  let merchantCountry = '';
  if (org && org.address) {
    const c = typeof org.address.addressCountry === 'string' ? org.address.addressCountry : (org.address.addressCountry && org.address.addressCountry.name) || '';
    if (/^[A-Za-z]{2}$/.test(c)) merchantCountry = c.toUpperCase();
  }
  const merchant = merchantName || merchantCountry ? {name: merchantName, country: merchantCountry} : null;

  // The delivery address: the page's shipping address fields by autocomplete
  // token (billing and card fields left out), else a structured address
  // (microdata) inside the page's shipping part only: a shop's own address
  // in its footer is never a delivery. Text is never read as an address.
  // Two values for one part (a second form), or an input named for a part
  // of the address (a hidden ship_line1 with no autocomplete token) whose
  // value isn't the read one, is a conflict: no delivery, and
  // delivery_conflict, so the order is refused rather than shipped
  // somewhere the read didn't see. A two-letter country is its ISO code in
  // capitals (a name is passed as read: KIFF maps names), the postal code in
  // capitals with single spaces. A value is never cut: one over the cap, or
  // holding a control or format character (U+0085, a zero-width or direction
  // mark) or a run of combining marks, could hide more than it shows, and
  // reads as no delivery.
  const addrKey = {'name': 'name', 'address-line1': 'line1', 'street-address': 'line1', 'address-line2': 'line2', 'postal-code': 'postal_code',
    'address-level2': 'city', 'address-level1': 'region', 'country': 'country', 'country-name': 'country'};
  const norm = {
    country: v => /^[A-Za-z]{2}$/.test(v) ? v.toUpperCase() : v,
    postal_code: v => v.toUpperCase().replace(/\s+/g, ' '),
  };
  const same = (k, a, b) => {
    const n = v => String(v || '').replace(/\s+/g, ' ').trim().toLowerCase().replace(k === 'postal_code' ? /\s+/g : /$^/, '');
    return n(k === 'country' ? norm.country(String(a || '').trim()) : a) === n(k === 'country' ? norm.country(String(b || '').trim()) : b);
  };
  const MAX_ADDR = 120;
  const addrValue = raw => {
    const v = String(raw || '');
    if (/[\p{Cf}\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\u2028\u2029]/u.test(v) || /\p{M}{3,}/u.test(v)) return {unsafe: true};
    const t = v.replace(/\s+/g, ' ').trim();
    return t.length > MAX_ADDR ? {unsafe: true} : {v: t};
  };
  const addr = {};
  let conflict = false;
  let unsafe = false;
  let from = '';
  const put = (k, raw) => {
    const r = addrValue(raw);
    if (r.unsafe) { unsafe = true; return; }
    let v = r.v;
    if (!v) return;
    if (norm[k]) v = norm[k](v);
    if (addr[k] !== undefined && !same(k, addr[k], v)) conflict = true;
    addr[k] = v;
  };
  const valueOf = el => el.tagName === 'SELECT' ? (el.selectedOptions[0] ? el.selectedOptions[0].value : '') : el.value;
  const isBilling = el => {
    const toks = (el.getAttribute('autocomplete') || '').toLowerCase().split(/\s+/);
    return toks.includes('billing') || toks.some(t => t.startsWith('cc-')) || /bill|card|\bcc|cvc|cvv/i.test((el.name || '') + ' ' + (el.id || ''));
  };
  const read = new Set();
  for (const el of document.querySelectorAll('input, select, textarea')) {
    if (isBilling(el)) continue;
    const toks = (el.getAttribute('autocomplete') || '').toLowerCase().split(/\s+/);
    for (const t of toks) {
      if (!addrKey[t]) continue;
      if (t === 'name' && !toks.includes('shipping')) continue; // a name alone is anyone's
      put(addrKey[t], valueOf(el));
      read.add(el);
      from = 'fields';
    }
  }
  if (!addr.line1) {
    const shipPart = /\b(shipping|delivery|deliver to|ship to|livraison|adresse de livraison|lieferadresse|lieferung|versand|envío|envio|dirección de entrega|spedizione|consegna|bezorg\w*|verzend\w*|entrega|morada de entrega|endereço de entrega|dostaw\w*|adres dostawy|wysyłk\w*)\b/i;
    const inShipping = el => {
      for (let n = el, i = 0; n && i < 6; n = n.parentElement, i++) {
        for (const h of n.querySelectorAll(':scope > h1, :scope > h2, :scope > h3, :scope > h4, :scope > legend, :scope > caption, :scope > label')) {
          if (shipPart.test(clean(h.textContent).slice(0, 80))) return true;
        }
        if (shipPart.test(n.getAttribute('aria-label') || '')) return true;
      }
      return false;
    };
    for (const el of document.querySelectorAll('[itemtype*="PostalAddress"]')) {
      if (!inShipping(el)) continue;
      const prop = n => { const p = el.querySelector('[itemprop="' + n + '"]'); return p ? (p.getAttribute('content') || p.textContent) : ''; };
      put('line1', prop('streetAddress')); put('postal_code', prop('postalCode')); put('city', prop('addressLocality'));
      put('region', prop('addressRegion')); put('country', prop('addressCountry'));
      from = 'microdata';
    }
  }
  // An input named for a part of the address, not read by its token: its
  // value must be the read one. Only a part word counts: shipping_method or
  // delivery_date names no part, and isn't compared.
  const partOf = [[/line2|address2|addr2/i, 'line2'], [/postal|zip|postcode/i, 'postal_code'], [/city|town|locality/i, 'city'],
    [/country/i, 'country'], [/line1|address1|addr1|street|address/i, 'line1']];
  if (addr.line1) {
    for (const el of document.querySelectorAll('input, select, textarea')) {
      if (read.has(el) || isBilling(el)) continue;
      const key = (el.name || '') + ' ' + (el.id || '');
      if (/email|mail|phone|tel|coupon|promo|search|newsletter/i.test(key)) continue;
      const part = partOf.find(([re]) => re.test(key));
      if (!part) continue;
      const r = addrValue(valueOf(el));
      if (r.unsafe) { unsafe = true; continue; }
      if (!r.v) continue;
      if (!same(part[1], addr[part[1]] || '', r.v)) conflict = true;
    }
  }
  const delivery = !conflict && !unsafe && addr.line1 && addr.postal_code && addr.city
    ? {name: addr.name || '', line1: addr.line1, line2: addr.line2 || '', postal_code: addr.postal_code, city: addr.city, region: addr.region || '', country: addr.country || ''}
    : null;

  // A product page's own facts (browse_product): its schema.org Product, in
  // JSON-LD, else in microdata, as the page states them. Raw strings only:
  // planque types and checks each (browser.CheckProduct), and the page's
  // prose is never read for a price, a delivery or a return. count is how
  // many products the page states: planque reads one, never picks among
  // several.
  const product = (() => {
    const isType = (o, t) => [].concat(o && o['@type'] || []).some(x => String(x).replace(/^(https?:\/\/schema\.org\/|schema:)/, '') === t);
    const str = v => typeof v === 'string' ? v : (typeof v === 'number' && isFinite(v) ? String(v) : '');
    const list = v => v == null ? [] : (Array.isArray(v) ? v : [v]);
    const nameOf = v => typeof v === 'string' ? v : (v && typeof v === 'object' ? str(v.name) : '');
    const urlOf = v => typeof v === 'string' ? v : (v && typeof v === 'object' ? str(v.url || v.contentUrl) : '');
    const enumOf = v => str(typeof v === 'object' && v ? v['@id'] || v.name : v).replace(/^(https?:\/\/schema\.org\/|schema:)/, '');
    const found = [];
    const walk = (o, depth) => {
      if (!o || typeof o !== 'object' || depth > 3) return;
      if (Array.isArray(o)) { o.forEach(x => walk(x, depth + 1)); return; }
      if (isType(o, 'Product')) { found.push(o); return; }
      if (o.mainEntity) walk(o.mainEntity, depth + 1);
    };
    ld.forEach(o => walk(o, 0));
    // No Product, but one ProductGroup (a shop stating a product in its
    // variants, as Shopify does): of its first 50 variants, the one whose
    // address is the page's own, else its only variant (productread.go's
    // groupVariant and variantNamed, rule for rule). A variant's address is
    // its url, else its @id, each unless it's only a fragment. The page names a
    // variant whose address is the same; failing that, one whose address has
    // a query that the page's carries key for key, the page's other keys
    // aside. Several variants with none named, or more than one named, are
    // never picked from: variants is their count, and nothing else is read.
    // The variant's own offers, GTINs and reference; its name, picture,
    // brand and returns, else the group's.
    let variants = 0;
    if (!found.length) {
      const groups = [];
      const walkGroup = (o, depth) => {
        if (!o || typeof o !== 'object' || depth > 3) return;
        if (Array.isArray(o)) { o.forEach(x => walkGroup(x, depth + 1)); return; }
        if (isType(o, 'ProductGroup')) { groups.push(o); return; }
        if (o.mainEntity) walkGroup(o.mainEntity, depth + 1);
      };
      ld.forEach(o => walkGroup(o, 0));
      if (groups.length === 1) {
        const g = groups[0];
        const vs = [];
        for (const x of list(g.hasVariant)) {
          if (x && typeof x === 'object' && !Array.isArray(x) && isType(x, 'Product')) vs.push(x);
          if (vs.length === 50) break;
        }
        const cmp = (a, b) => a < b ? -1 : a > b ? 1 : 0;
        const addrOf = u => {
          let x;
          try { x = new URL(u, location.href); } catch (e) { return null; }
          if (!x.host || /%(?![0-9A-Fa-f]{2})/.test(x.pathname + x.search)) return null;
          let path;
          try { path = decodeURIComponent(x.pathname); } catch (e) { return null; }
          const query = [...x.searchParams].sort((a, b) => cmp(a[0], b[0]) || cmp(a[1], b[1]));
          return {origin: x.protocol + '//' + x.host.toLowerCase(), path: path.replace(/\/$/, ''), query};
        };
        const here = addrOf(location.href);
        const addrs = vs.map(x => {
          let u = str(x.url);
          if (u.startsWith('#')) u = '';
          if (u === '') { const id = str(x['@id']); if (!id.startsWith('#')) u = id; }
          return u === '' ? null : addrOf(u);
        });
        const has = (q, kv) => q.some(p => p[0] === kv[0] && p[1] === kv[1]);
        const names = (a, exact) => !!a && !!here && a.origin === here.origin && a.path === here.path && (exact
          ? a.query.length === here.query.length && a.query.every((kv, i) => kv[0] === here.query[i][0] && kv[1] === here.query[i][1])
          : a.query.length > 0 && a.query.every(kv => has(here.query, kv)));
        let pick = -1, several = false;
        for (const exact of [true, false]) {
          const hits = addrs.map((a, i) => names(a, exact) ? i : -1).filter(i => i >= 0);
          if (hits.length > 1) { several = true; break; }
          if (hits.length === 1) { pick = hits[0]; break; }
        }
        const v = several ? null : (pick >= 0 ? vs[pick] : (vs.length === 1 ? vs[0] : null));
        if (v) {
          const or = k => v[k] != null && v[k] !== '' ? v[k] : g[k];
          found.push(Object.assign({}, v, {name: or('name'), image: or('image'), brand: or('brand'), hasMerchantReturnPolicy: or('hasMerchantReturnPolicy')}));
        } else if (vs.length > 1) {
          variants = vs.length;
        }
      }
    }
    if (variants) return {source: 'json-ld', count: 1, variants, name: '', image: '', offers: [], returns: [], gtin: [], mpn: '', brand: ''};
    const range = q => q && typeof q === 'object' ? {min: str(q.minValue), max: str(q.maxValue), unit: str(q.unitCode)} : null;
    const shippingOf = s => {
      if (!s || typeof s !== 'object') return null;
      const rate = s.shippingRate && typeof s.shippingRate === 'object' ? s.shippingRate : null;
      const time = s.deliveryTime && typeof s.deliveryTime === 'object' ? s.deliveryTime : null;
      return {
        rate: rate ? {price: str(rate.value != null ? rate.value : rate.price), currency: str(rate.currency || rate.priceCurrency)} : null,
        handling: time ? range(time.handlingTime) : null, transit: time ? range(time.transitTime) : null,
      };
    };
    const returnsOf = r => r && typeof r === 'object' ? {category: enumOf(r.returnPolicyCategory), days: str(r.merchantReturnDays), fees: enumOf(r.returnFees)} : null;
    const offerOf = o => {
      if (!o || typeof o !== 'object') return null;
      const specs = list(o.priceSpecification).filter(p => p && typeof p === 'object');
      const strike = specs.find(p => /StrikethroughPrice$/.test(enumOf(p.priceType)));
      const plain = specs.find(p => !p.priceType);
      return {
        aggregate: isType(o, 'AggregateOffer'),
        price: str(o.price != null ? o.price : plain && plain.price), low: str(o.lowPrice),
        currency: str(o.priceCurrency || plain && plain.priceCurrency),
        was: strike ? {price: str(strike.price), currency: str(strike.priceCurrency)} : null,
        seller: nameOf(o.seller),
        shipping: list(o.shippingDetails).slice(0, 5).map(shippingOf).filter(Boolean),
        returns: list(o.hasMerchantReturnPolicy).slice(0, 5).map(returnsOf).filter(Boolean),
      };
    };
    // Its GTINs, every one stated (planque checks they agree and hold), its
    // maker's reference and its brand: the schema.org properties only.
    const gtinProps = ['gtin', 'gtin8', 'gtin12', 'gtin13', 'gtin14'];
    if (found.length) {
      const p = found[0];
      return {
        source: 'json-ld', count: found.length, name: str(p.name), image: urlOf(list(p.image)[0]),
        offers: list(p.offers).map(offerOf).filter(Boolean).slice(0, 20),
        returns: list(p.hasMerchantReturnPolicy).slice(0, 5).map(returnsOf).filter(Boolean),
        gtin: gtinProps.flatMap(k => list(p[k]).slice(0, 5).map(str)).filter(Boolean).slice(0, 10),
        mpn: str(p.mpn), brand: nameOf(p.brand),
      };
    }
    // Microdata: each Product item's own properties, never a nested item's.
    const items = [...document.querySelectorAll('[itemscope][itemtype]')].filter(el => /schema\.org\/Product$/.test(el.getAttribute('itemtype').trim()));
    if (!items.length) return null;
    const own = (scope, prop) => [...scope.querySelectorAll('[itemprop]')].filter(p =>
      p.getAttribute('itemprop').split(/\s+/).includes(prop) && (p.parentElement && p.parentElement.closest('[itemscope]')) === scope);
    const value = el => el ? (el.getAttribute('content') || el.getAttribute('src') || el.getAttribute('href') || el.textContent || '') : '';
    const sellerOf = s => !s ? '' : value(s.hasAttribute('itemscope') ? own(s, 'name')[0] : s);
    const p = items[0];
    const offers = own(p, 'offers').filter(o => o.hasAttribute('itemscope')).slice(0, 20).map(o => ({
      aggregate: /AggregateOffer$/.test(o.getAttribute('itemtype') || ''),
      price: value(own(o, 'price')[0]), low: value(own(o, 'lowPrice')[0]), currency: value(own(o, 'priceCurrency')[0]),
      was: null, seller: sellerOf(own(o, 'seller')[0]), shipping: [], returns: [],
    }));
    const brand = own(p, 'brand')[0];
    return {source: 'microdata', count: items.length, name: value(own(p, 'name')[0]), image: value(own(p, 'image')[0]), offers, returns: [],
      gtin: gtinProps.flatMap(k => own(p, k).slice(0, 5).map(value)).filter(Boolean).slice(0, 10),
      mpn: value(own(p, 'mpn')[0]), brand: sellerOf(brand)};
  })();

  const checkout = total ? {lines, total: total.amount, currency: total.currency, shipping, tax, merchant, delivery} : null;
  if (checkout && taxIncluded !== null) checkout.tax_included = taxIncluded;
  if (checkout && delivery) checkout.delivery_from = from;
  if (checkout && conflict) checkout.delivery_conflict = true;
  return JSON.stringify({
    url: location.href, title: clean(document.title),
    text: (document.body ? document.body.innerText : '').slice(0, MAX_TEXT),
    fields, controls, links, payment_frame: paymentFrame, checkout, product, sends,
  });
})()
