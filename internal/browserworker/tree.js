// The structured read (0.2.27) in the hosted browser: the page as a tree of
// {ref, role, name, url?, children?, act?}, find, and view acts, the same
// as the tafs extension's (tafs chrome/src/page.js and mask.js, "The
// structured read" in its docs/chrome.md), so one shared vector holds for
// both (internal/browser/testdata/browser-read.json). planque decodes and
// masks what this answers again (internal/browser, DecodeTree).
//
// Evaluated in the page's main world once per document, before a read:
// it defines globalThis.__planqueTree, which holds no element a page can
// reach (its refs are in a closure).
(function (root) {
  const CARD_RUN = /\b(?:\d[ -]?){12,18}\d\b/g;

  function luhn(digits) {
    let sum = 0;
    let double = false;
    for (let i = digits.length - 1; i >= 0; i--) {
      let d = digits.charCodeAt(i) - 48;
      if (double) {
        d *= 2;
        if (d > 9) d -= 9;
      }
      sum += d;
      double = !double;
    }
    return sum % 10 === 0;
  }

  const MASK = "[masked]";

  // Secrets by their shape: keys and tokens services write in a known form.
  const SHAPES = [
    /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----/g,
    /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g, // JWT
    /\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{16,}\b/g, // Stripe
    /\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b/g, // model providers
    /\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{30,}\b/g,
    /\bgithub_pat_[A-Za-z0-9_]{40,}\b/g,
    /\bxox[abprs]-[A-Za-z0-9-]{10,}\b/g, // Slack
    /\bAKIA[0-9A-Z]{16}\b/g, // AWS access key id
    /\bAIza[0-9A-Za-z_-]{35}\b/g, // Google API key
    /\bglpat-[A-Za-z0-9_-]{20,}\b/g,
  ];

  // A labelled value: "password: hunter2", "api_key=…", "Bearer …". The label stays; the value goes.
  // A label needs ":" or "=" after it, so prose ("password incorrect") stays as it is.
  const LABELLED = /\b(password|passwd|pwd|passcode|pin|secret|client[_ -]?secret|api[_ -]?key|access[_ -]?key|access[_ -]?token|refresh[_ -]?token|auth[_ -]?token|token|cookie|session[_ -]?id)(\s*[:=]\s*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"',;<>]{4,})/gi;
  const BEARER = /\b(Bearer\s+)[A-Za-z0-9._~+/-]{10,}=*/g;

  // A one-time code written in the page's text ("Your verification code is 482913", "123456 is your login code", "votre
  // code est 4821", "tu código es 4821", "Ihr Code lautet 4821"): the digits go, the words stay. A code is 4 to 8 digits, or
  // two groups of 3 or 4 joined by a space (a non-breaking or thin one too) or a dash. A postal, order or promo code stays. tafs cloud masks the same in a
  // page Coach reads (runtime/src/cloud/page-codes.ts): the cases in runtime/test/fixtures/one-time-codes.json hold both.
  const CODE_DIGITS = "(?<!\\d)(\\d{3,4}[ \\u00a0\\u2009\\u202f-]\\d{3,4}|\\d{4,8})(?!\\d)";
  const CODE_NAMED = "(?:verification|security|confirmation|authentication|login|log-in|sign-in|signin|one-time|one time|access|2fa|mfa|otp)\\s+code" +
    "|one-time\\s+password|otp|passcode|code\\s+(?:de\\s+(?:vérification|verification|confirmation|sécurité|securite|connexion|validation)|à\\s+usage\\s+unique)" +
    "|código\\s+de\\s+(?:verificación|verificacion|confirmación|confirmacion|seguridad|acceso|validación|validacion|un\\s+solo\\s+uso)" +
    "|(?:bestätigungs|verifizierungs|sicherheits|anmelde|einmal|authentifizierungs)code";
  const CODE_OTHER = "(?<!\\b(?:postal|zip|post|area|country|promo|discount|coupon|gift|tracking|product|error|status|order|source|tax|reference|ref)\\s)";
  const CODE_WORD = "(?:code|código|codigo)";
  const CODES = [
    // A code named for what it is, then the digits within a few words, on its line or the next: "verification code for Acme: 482913".
    new RegExp(`(\\b(?:${CODE_NAMED})\\b[^\\d]{0,40}?)${CODE_DIGITS}`, "giu"),
    // A bare "code" only with "is" or ":" right after it: "your code is 4821", "code: 4821".
    new RegExp(`(\\b(?:(?:your|votre|ton|tu|su|ihr|dein)\\s+)?${CODE_OTHER}${CODE_WORD}\\s*(?:(?:is|est|es|ist|lautet)\\s*:?|[:=])\\s*)${CODE_DIGITS}`, "giu"),
  ];
  // The digits first: "482913 is your Acme verification code", "G-482913 est votre code".
  const CODE_FIRST = new RegExp(`${CODE_DIGITS}(?=\\s+(?:is|est|es|ist)\\s+(?:your|votre|ton|tu|su|ihr|dein)\\b[^\\n]{0,40}?(?:code|código|codigo|otp|passcode|password)\\b)`, "giu");

  /** Text with each one-time code's digits replaced, its words kept. */
  function maskCodes(text) {
    let out = String(text);
    for (const re of CODES) out = out.replace(re, (all, lead) => lead + MASK);
    return out.replace(CODE_FIRST, MASK);
  }

  /** Text with card numbers cut to their last four digits and secrets by shape or label replaced. */
  function maskText(text) {
    if (!text) return text || "";
    let out = String(text).replace(CARD_RUN, (run) => {
      const digits = run.replace(/[^0-9]/g, "");
      if (digits.length < 13 || digits.length > 19 || !luhn(digits)) return run;
      return "•••• " + digits.slice(-4);
    });
    for (const shape of SHAPES) out = out.replace(shape, MASK);
    out = out.replace(LABELLED, (all, label, sep, value) => (value === MASK ? all : label + sep + MASK));
    out = out.replace(BEARER, (all, lead) => lead + MASK);
    return maskCodes(out);
  }

  // A long run that is probably a key: 32 or more hex digits, or base64 characters with at least one digit in them.
  const LONG_HEX = /\b[A-Fa-f0-9]{32,}\b/g;
  const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i; // an id, not a key
  const LONG_BASE64 = /[A-Za-z0-9+/_-]{32,}={0,2}/g;

  /**
   * Where in `text` something that must not show in a picture is: `[start, end]` pairs, in order, merged. It is what `maskText`
   * would replace (card numbers that pass the Luhn check, secrets by shape, labelled values, bearer tokens, one-time codes) and, for a picture
   * only, long hex or base64 runs of 32 characters or more.
   */
  function secretSpans(text) {
    const s = String(text || "");
    const found = [];
    const add = (re, from) => {
      for (const m of s.matchAll(re)) {
        const [start, end] = from ? from(m) : [m.index, m.index + m[0].length];
        if (end > start) found.push([start, end]);
      }
    };
    add(CARD_RUN, null);
    // A card run counts only when it is a card: 13 to 19 digits passing the Luhn check.
    for (let i = found.length - 1; i >= 0; i--) {
      const digits = s.slice(found[i][0], found[i][1]).replace(/[^0-9]/g, "");
      if (digits.length < 13 || digits.length > 19 || !luhn(digits)) found.splice(i, 1);
    }
    for (const shape of SHAPES) add(shape, null);
    add(LABELLED, (m) => [m.index + m[1].length + m[2].length, m.index + m[0].length]);
    add(BEARER, (m) => [m.index + m[1].length, m.index + m[0].length]);
    for (const re of CODES) add(re, (m) => [m.index + m[1].length, m.index + m[0].length]);
    add(CODE_FIRST, null);
    add(LONG_HEX, null);
    add(LONG_BASE64, (m) => (/[0-9]/.test(m[0]) && !UUID.test(m[0]) ? [m.index, m.index + m[0].length] : [0, 0]));
    found.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
    const merged = [];
    for (const span of found) {
      const last = merged[merged.length - 1];
      if (last && span[0] <= last[1]) last[1] = Math.max(last[1], span[1]);
      else merged.push([span[0], span[1]]);
    }
    return merged;
  }

  // Query parameters that carry a credential, by name, compared after percent-decoding.
  const CREDENTIAL_PARAMS = /^(token|access_token|id_token|refresh_token|auth|authorization|code|state|signature|sig|key|api_key|apikey|password|pass|pwd|secret|session|sessionid|sid|otp|x-amz-signature|x-amz-credential|x-goog-signature)$/i;

  /** A link's URL with the values of credential parameters and any user info removed. "" when it isn't https. */
  function maskURL(raw) {
    let u;
    try {
      u = new URL(raw);
    } catch {
      return "";
    }
    if (u.protocol !== "https:") return "";
    u.username = "";
    u.password = "";
    const params = [...u.searchParams.keys()];
    for (const name of params) {
      if (CREDENTIAL_PARAMS.test(name)) u.searchParams.set(name, MASK);
    }
    if (u.hash && /(access_token|id_token|token|code)=/i.test(u.hash)) u.hash = "";
    return u.href;
  }

  root.__planqueMask = { maskText, maskCodes, maskURL, secretSpans, luhn, MASK };
})(globalThis);

(function (root) {
  if (root.__planqueTree) return;
  const M = root.__planqueMask;
  const MAX_OPTIONS = 50;
  // The card and code names are the vector's (vectors/page-look.json,
  // kinds.card_names and kinds.code_names), over the name, id, aria-label
  // and data-elements.
  const SECRET_NAMES = /otp|one.?time|verification.?code|2fa|mfa|sms.?code|auth.?code|passcode|pin\b/i;
  const CARD_NAMES = /card.?number|cardnum|cc.?num|cvc|cvv|csc|card.?code|security.?code|expir|exp.?date|cc-?exp|pan\b/i;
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
  function newId() {
    const b = crypto.getRandomValues(new Uint8Array(12));
    return "rd_" + Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
  }
  function clean(text, max = 200) {
    return String(text || "").replace(/\s+/g, " ").trim().slice(0, max);
  }
  /** A short fingerprint of a text (FNV-1a, 32 bits): a change detector, never a secret. */
  function digest(text) {
    let h = 0x811c9dc5;
    for (let i = 0; i < text.length; i++) {
      h ^= text.charCodeAt(i);
      h = Math.imul(h, 0x01000193) >>> 0;
    }
    return h.toString(16);
  }
  function labelOf(el) {
    const aria = el.getAttribute("aria-label");
    if (aria) return clean(aria);
    const by = el.getAttribute("aria-labelledby");
    if (by) {
      const text = by.split(/\s+/).map((id) => document.getElementById(id)).filter(Boolean).map((n) => n.innerText).join(" ");
      if (clean(text)) return clean(text);
    }
    if (el.labels && el.labels.length) return clean(Array.from(el.labels).map((l) => l.innerText).join(" "));
    if (el.placeholder) return clean(el.placeholder);
    if (el.title) return clean(el.title);
    return clean(el.name || el.id || "");
  }
  /** What identifies an element in a read: its tag, type, name, label, words and link target. A fill or a tick changes a
   * field's value, never these, so they hold from the read to the act. */
  function printOf(el) {
    const words = el.matches("input, textarea, select") ? "" : clean(el.innerText || el.getAttribute("aria-label") || el.title || "", 120);
    // The row it sits in (a list item, a table row, a card): a re-sorted list of identical "Add" buttons must not send an act
    // meant for one row to another. The row's words, short and hashed, so the print stays small.
    const row = el.closest("li, tr, article, [role=row], [role=listitem]");
    return [el.tagName, el.getAttribute("type") || "", el.getAttribute("name") || el.id || "", labelOf(el), words, el.getAttribute("href") || "", row ? digest(clean(row.innerText, 400)) : ""].join("\u0001");
  }
  /** A field's kind, as the extension tells fields apart: planque's set (`wireKind`), plus `username` and `radio`. */
  function kindOf(el) {
    const tag = el.tagName.toLowerCase();
    const type = (el.getAttribute("type") || "text").toLowerCase();
    const auto = (el.getAttribute("autocomplete") || "").toLowerCase();
    const named = ["name", "id", "aria-label", "data-elements"].map((a) => el.getAttribute(a) || "").join(" ");
    if (tag === "select") return "select";
    if (tag === "textarea") return "textarea";
    const names = namesOf(el);
    const words = nameWords(names);
    if (type === "password" || /current-password|new-password/.test(auto) ||
      (typable(type) && (el.hasAttribute("data-planque-was-password") || passwordNamed(el)))) return "password";
    if (/cc-number|cc-csc|cc-exp/.test(auto) || CARD_NAMES.test(named) || hasWords(words, CARD_WORDS)) return "card";
    if (auto.includes("one-time-code") || SECRET_NAMES.test(named) || hasWords(words, CODE_WORDS)) return "code";
    if (auto.includes("username")) return "username";
    if (["email", "tel", "number", "search", "checkbox", "radio", "url", "date"].includes(type)) return type;
    if (type === "text") return "text";
    return "other";
  }
  function paymentFrame() {
    return Array.from(document.querySelectorAll("iframe[src]")).some((f) =>
      /(js\.stripe\.com|checkout\.stripe\.com|paypal\.com|adyen\.com|braintreegateway\.com|checkout\.com|klarna\.com|pay\.google\.com|apple\.com\/apple-pay)/i.test(f.src),
    );
  }
  function bare(href) {
    try {
      const u = new URL(href);
      return u.origin + u.pathname;
    } catch {
      return "";
    }
  }
  /** Whether [host] is one of [sites] or under it, as the run's own check reads a host (sites.js `within`). */
  function within(host, sites) {
    return (sites || []).some((s) => typeof s === "string" && (host === s || host.endsWith("." + s)));
  }
  // ---- The structured read (docs/chrome.md, "The structured read"): the page as a tree of {ref, role, name}, by elements,
  // and the view acts a read allows. Its refs are paths, so they live in their own map, apart from the text read's.

  const TREE_DEFAULT = 200;
  const TREE_MAX = 400;
  const TREE_SUBTREE_MAX = 1000;
  const TREE_MAX_BYTES = 64000;
  const NAME_MAX = 300;
  const FIND_MAX = 20;

  let treeRefs = new Map(); // the latest tree read's targets: ref → element
  let treePrints = new Map();
  let treeCurrent = null; // {read_id, href}

  /** Roles a field has: these give their label as their name, never their value. */
  const FIELD_ROLES = new Set(["textbox", "searchbox", "combobox", "listbox", "spinbutton", "slider"]);
  /** Roles named by their content (a link's words, a heading's text): their text isn't given again as children. */
  const NAME_FROM_CONTENT = new Set(["link", "button", "heading", "option", "menuitem", "menuitemradio", "menuitemcheckbox",
    "tab", "cell", "columnheader", "rowheader", "checkbox", "radio", "switch"]);
  /** Roles given as nodes; any other element (a div, a span) is see-through, and its children take its place. */
  const KEPT = new Set([...FIELD_ROLES, ...NAME_FROM_CONTENT, "img", "list", "listitem", "article", "navigation", "main",
    "region", "form", "search", "dialog", "alertdialog", "table", "row", "menu", "menubar", "group", "radiogroup", "tablist",
    "banner", "contentinfo", "complementary"]);
  const SKIPPED = "script, style, noscript, template, head, link, meta";

  /** The element's ARIA role: its own `role`'s first word, else the one its tag implies; "" for none. */
  function roleOf(el) {
    const own = (el.getAttribute("role") || "").trim().split(/\s+/)[0].toLowerCase();
    if (own && own !== "presentation" && own !== "none" && own !== "generic") return own;
    const tag = el.localName;
    if (tag === "a") return el.hasAttribute("href") ? "link" : "";
    if (/^h[1-6]$/.test(tag)) return "heading";
    if (tag === "input") {
      const type = (el.getAttribute("type") || "text").toLowerCase();
      const roles = { checkbox: "checkbox", radio: "radio", search: "searchbox", range: "slider", number: "spinbutton",
        button: "button", submit: "button", reset: "button", image: "button", hidden: "", file: "button" };
      return type in roles ? roles[type] : "textbox";
    }
    if (el.isContentEditable && el.hasAttribute("contenteditable")) return "textbox";
    const named = el.hasAttribute("aria-label") || el.hasAttribute("aria-labelledby");
    const roles = { button: "button", select: el.multiple || el.size > 1 ? "listbox" : "combobox", option: "option",
      textarea: "textbox", img: el.getAttribute("alt") === "" ? "" : "img", ul: "list", ol: "list", li: "listitem",
      nav: "navigation", main: "main", article: "article", form: named ? "form" : "", dialog: "dialog", table: "table",
      tr: "row", td: "cell", th: "columnheader", section: named ? "region" : "", search: "search", menu: "list",
      header: "", footer: "", aside: "complementary" };
    return roles[tag] || "";
  }

  /** A field, in the sense that its value is never read. */
  function isField(el, role) {
    return FIELD_ROLES.has(role) || el.isContentEditable || /^(input|textarea|select)$/.test(el.localName);
  }

  /** A field that isn't given at all: a password, a card or a one-time code. */
  function secretField(el) {
    return /^(input|textarea)$/.test(el.localName) && ["password", "card", "code"].includes(kindOf(el));
  }

  function hiddenEl(el) {
    if (el.hidden || el.getAttribute("aria-hidden") === "true") return true;
    const style = getComputedStyle(el);
    return style.display === "none" || style.visibility === "hidden";
  }

  /** An element's children as the page shows them: its open shadow root's, a slot's assigned nodes, else its own. */
  function composedChildren(el) {
    if (el.shadowRoot) return Array.from(el.shadowRoot.childNodes);
    if (el.localName === "slot") {
      const given = el.assignedNodes({ flatten: true });
      return given.length ? given : Array.from(el.childNodes);
    }
    return Array.from(el.childNodes);
  }

  function elementChildren(el) {
    return composedChildren(el).filter((n) => n.nodeType === Node.ELEMENT_NODE);
  }

  /** Text of `node` as a name, skipping every field (AccName's embedded-control step is never taken), hidden elements and
   * scripts. */
  function textForName(node, depth = 0) {
    if (depth > 40) return "";
    if (node.nodeType === Node.TEXT_NODE) return node.textContent;
    if (node.nodeType !== Node.ELEMENT_NODE) return "";
    const el = node;
    if (el.matches(SKIPPED + ", input, textarea, select") || el.isContentEditable || hiddenEl(el)) return " ";
    if (el.localName === "img") return " " + (el.getAttribute("alt") || "") + " ";
    let out = "";
    for (const k of composedChildren(el)) out += textForName(k, depth + 1);
    return el.localName === "br" || getComputedStyle(el).display !== "inline" ? " " + out + " " : out;
  }

  function labelsText(el) {
    return el.labels && el.labels.length ? Array.from(el.labels).map((l) => textForName(l)).join(" ") : "";
  }

  /** The accessible name, never holding a field's value, masked and at most 300 characters. */
  function nameOf(el, role) {
    let name = "";
    const by = el.getAttribute("aria-labelledby");
    if (by) {
      const at = el.getRootNode();
      name = by.split(/\s+/).map((id) => (at.getElementById && at.getElementById(id)) || document.getElementById(id))
        .filter(Boolean).map((n) => textForName(n)).join(" ");
    }
    if (!clean(name)) name = el.getAttribute("aria-label") || "";
    if (!clean(name) && (isField(el, role) || role === "checkbox" || role === "radio")) name = labelsText(el);
    if (!clean(name) && isField(el, role)) name = el.getAttribute("placeholder") || "";
    if (!clean(name) && role === "img") name = el.getAttribute("alt") || "";
    if (!clean(name) && el.localName === "input" && /^(submit|button|reset)$/.test(el.type)) name = el.value || "";
    if (!clean(name) && NAME_FROM_CONTENT.has(role)) name = textForName(el);
    if (!clean(name)) name = el.getAttribute("title") || "";
    return M.maskText(clean(name, NAME_MAX));
  }

  /** A ref from the node's place: "e" and its path of element indices from the body, through open shadow roots. */
  function pathRef(path) {
    return "e" + path.join(".");
  }

  /** The element a path ref names on the page as it is now, or null. */
  function elementAt(ref) {
    if (typeof ref !== "string" || !/^e(\d+(\.\d+)*)?$/.test(ref) || !document.body) return null; // a text run's ref isn't one
    let el = document.body;
    for (const i of ref === "e" ? [] : ref.slice(1).split(".").map(Number)) {
      el = elementChildren(el)[i];
      if (!el) return null;
    }
    return el;
  }

  /** The path of `el` from the body, through the composed tree, or null when it isn't under the body. */
  function pathOf(el) {
    const path = [];
    let node = el;
    while (node && node !== document.body) {
      let parent = node.assignedSlot || node.parentNode;
      if (parent instanceof ShadowRoot) parent = parent.host;
      if (!parent) return null;
      const i = elementChildren(parent).indexOf(node);
      if (i < 0) return null;
      path.unshift(i);
      node = parent;
    }
    return node === document.body ? path : null;
  }

  // The words that refuse a view act, and those that make a menu a sort or filter one (vectors/browser-read.json, the
  // same lists planque runs), lower case.
  const REFUSED_WORDS = {
    en: ["buy", "add to cart", "add to basket", "checkout", "pay", "order", "subscribe", "sign up", "sign in", "log in", "log out", "delete", "remove", "confirm", "accept"],
    de: ["kaufen", "in den warenkorb", "zur kasse", "bezahlen", "bestellen", "abonnieren", "registrieren", "anmelden", "abmelden", "löschen", "entfernen", "bestätigen", "akzeptieren"],
    fr: ["acheter", "ajouter au panier", "commander", "payer", "s'abonner", "s'inscrire", "se connecter", "se déconnecter", "supprimer", "confirmer", "accepter"],
    es: ["comprar", "añadir al carrito", "pagar", "pedido", "suscribirse", "registrarse", "iniciar sesión", "cerrar sesión", "eliminar", "confirmar", "aceptar"],
    ja: ["カートに入れる", "購入", "購入する", "注文", "レジに進む", "支払", "ログイン", "ログアウト", "登録", "削除", "同意"],
  };
  const SORT_FILTER_WORDS = {
    en: ["sort", "sort by", "filter", "filters", "price", "order by"],
    de: ["sortieren", "sortierung", "filter", "preis"],
    fr: ["trier", "tri", "filtrer", "filtres", "prix"],
    es: ["ordenar", "filtrar", "filtros", "precio"],
    ja: ["並び替え", "絞り込み", "価格"],
  };
  const escapeRe = (w) => w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  /** A word list as one test: a whole word in scripts written with spaces, anywhere in those written without. */
  function wordTest(lists) {
    const words = Object.values(lists).flat();
    const spaced = words.filter((w) => /^[\p{L}\s'’-]+$/u.test(w) && /\p{Script=Latin}/u.test(w));
    const unspaced = words.filter((w) => !spaced.includes(w));
    const re = new RegExp("(^|[^\\p{L}])(" + spaced.map(escapeRe).join("|") + ")(?=$|[^\\p{L}])", "u");
    return (text) => {
      const t = String(text || "").toLowerCase().replace(/’/g, "'");
      return re.test(t) || unspaced.some((w) => t.includes(w));
    };
  }
  const hasSortWord = wordTest(SORT_FILTER_WORDS);
  const hasRefusedRaw = wordTest(REFUSED_WORDS);
  const SORT_PHRASES = new RegExp("(" + Object.values(SORT_FILTER_WORDS).flat().filter((w) => w.includes(" ")).map(escapeRe).join("|") + ")", "giu");
  /** A refused word in `text`; a sort phrase ("order by") isn't one. */
  function refusedIn(text) {
    return hasRefusedRaw(String(text || "").toLowerCase().replace(SORT_PHRASES, " "));
  }

  /** The text a target sits in: its own list item, tile or article. */
  function nearbyText(el) {
    const tile = el.closest("li, article, [role=listitem], [role=article]");
    return tile ? clean(textForName(tile), 2000) : "";
  }

  /** A form, or a role=form or search landmark, the element is in. */
  function formOf(el) {
    return el.form || el.closest("form, [role=form], [role=search]");
  }

  /** A typed field in the form: text, email, tel, password, search, url, number, a textarea or anything editable. */
  function typedForm(form) {
    for (const f of form.querySelectorAll("input, textarea, [contenteditable]")) {
      if (f.localName === "textarea" || f.isContentEditable) return true;
      if (f.localName === "input" && !["hidden", "checkbox", "radio", "submit", "button", "reset", "image", "range", "color", "file"].includes((f.getAttribute("type") || "text").toLowerCase())) return true;
    }
    return false;
  }

  /** A form of a refused kind: sign-in, sign-up, address, cart or checkout, by its or its landmark's name and its fields. */
  function refusedForm(form) {
    const land = form.closest("[aria-label], [aria-labelledby]");
    const named = [form, land].filter(Boolean).map((f) => nameOf(f, "form")).join(" ");
    if (refusedIn(named) || /(address|adresse|dirección|direccion|住所|shipping|lieferung|livraison|envío|cart|warenkorb|panier|carrito|カート)/i.test(named)) return true;
    for (const f of form.querySelectorAll("input, select, textarea")) {
      const auto = (f.getAttribute("autocomplete") || "").toLowerCase();
      if ((f.getAttribute("type") || "").toLowerCase() === "password" || /(^|\s)(username|email|street-address|postal-code|cc-[a-z-]+)(\s|$)/.test(auto)) return true;
    }
    return false;
  }

  /** Words in an address's path that mean a cart or checkout (vectors/browser-read.json `cart_paths`, as the runner's). */
  const CART_PATHS = ["cart", "basket", "checkout", "warenkorb", "kasse", "panier", "carrito", "cesta", "カート"];
  function cartPath(url) {
    let path = "";
    try {
      path = decodeURIComponent(new URL(url, location.href).pathname).toLowerCase();
    } catch {
      return false;
    }
    return CART_PATHS.some((w) => (/^[a-z]+$/.test(w) ? new RegExp("(^|[^a-z])" + w + "($|[^a-z])").test(path) : path.includes(w)));
  }

  /** Whether a choice's options may be the person's own (saved addresses, cards), so a read gives none: in a form of a refused
   * kind, or anywhere on a page that pays or whose address is a cart or checkout. */
  function privateChoices(el) {
    const form = formOf(el);
    if (form && refusedForm(form)) return true;
    // The page counts too, form or not: a plain form on a checkout's address is still a checkout.
    return paymentFrame() || cartPath(location.href);
  }

  /** A consent banner: a dialog, or a box named for cookies or consent. */
  function inConsent(el) {
    for (let box = el.closest("[role=dialog], [role=alertdialog], dialog, [aria-modal=true], [id], [class]"); box; box = box.parentElement && box.parentElement.closest("[role=dialog], [role=alertdialog], dialog, [aria-modal=true], [id], [class]")) {
      const named = [box.getAttribute("aria-label"), box.id, typeof box.className === "string" ? box.className : ""].join(" ");
      if (/(cookie|consent|gdpr|privacy|datenschutz|confidentialit|privacidad|クッキー)/i.test(named)) return true;
    }
    return false;
  }

  /** A sort or filter menu: the menu's, or the button that opens it, named with a sort or filter word. */
  function sortMenu(el) {
    const menu = el.closest("[role=menu], [role=listbox], [role=menubar]");
    if (!menu) return false;
    const names = [nameOf(menu, roleOf(menu))];
    if (menu.id) for (const b of document.querySelectorAll(`[aria-controls="${CSS.escape(menu.id)}"], [aria-owns="${CSS.escape(menu.id)}"]`)) names.push(nameOf(b, "button"));
    return hasSortWord(names.join(" "));
  }

  /** The address a link goes to, when it's a real https one, else null. */
  function linkURL(el) {
    const href = (el.getAttribute("href") || "").trim();
    if (!href || href.startsWith("#")) return null;
    try {
      const url = new URL(href, location.href);
      return url.protocol === "https:" ? url : null;
    } catch {
      return null;
    }
  }

  /** ISO 4217's codes as this browser's ICU has them, for a price written with its code ("1 299 PLN"). */
  const CURRENCY_CODES = new Set(typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("currency") : []);
  /** The currency symbols CLDR writes with letters in them, in every language ICU has ("zł", "Kč", "kr", "ر.س.", "руб.",
   * "元"), and each without its abbreviation dot: vectors/browser-read.json `currency_symbols`, generated by kiff/tafs
   * scripts/currency_symbols.mjs, never typed. A lone cased letter ("R", "Q") isn't in it: the page's own language brings those (`symbolsIn`). */
  const CURRENCY_SYMBOLS = ["$ HK","$ SU","$ T","$ ZN","$A","$AR","$AU","$BM","$BN","$BZ","$C","$CA","$CL","$CO","$EC","$FJ","$HK","$LR","$MN","$MX","$NA","$NZ","$SB","$SG","$SR","$T","$TT","$U","$US","$UY","$WS","A$","AAS","ANG","AR$","AU$","AUD$","Af","Afl","Afl.","Ar","B$","BB$","BBG","BD$","BM$","BN$","BR$","BS$","BZ$","Bds$","Br","Br.","Bs","Bs.S","C$","CA$","CF","CFPF","CI$","CL$","CN¥","CO$","CU$","CUC$","Cf","Cg","Cg.","Cub$","DA","DBB","DBM","DBZ","DIP","DO$","DT","Db","Dkr","EC$","EGPP","EG£","E£","F CFA","F$","F.G","F.G.","F.Rw","FBu","FC","FCFA","FCFP","FG","FJ$","FK£","FR","Fdj","Fl£","Ft","F CFA","G$","GHC","GHS","GHS.","GH₵","GIIP","GT Q","GY$","Gs","Gs.","HK$","HKS","HRKS","ICg","ICg.","IZWG","Ikr","Irak dinaa","J$","JM$","JP¥","KM","KR₩","KY$","Kg","Kg.","Kn","Kr","Ksh","Kw","Kz","Kč","L$","LE","LS","Le","Lekë","L£","MK","MOP$","MTn","MX$","N$","NAf","NAf.","NGN","NGN.","NIS","NKr","NT$","NZ$","NZD$","Nfk","Nkr","Nu","Nu.","R$","RD$","RF","RM","Rf","Rp","Rs","Rs.","S$","SB$","SI$","SR","SR$","STD","Skr","S£","T$","TH฿","TK","TSh","TT$","UK£","UM","US$","USh","UY$","VT","Vote $","Vote Ft","Vote MDL","Vote lei","WS$","ZK","ZiG","Zł","den","din","din.","kn","kr","kr.","lei","lej","leu","ley","rb","soʻm","zl","zł","£ E","£ RU","£E","£FK","£GB","£GI","£L","£LB","¥CN","Íkr","КМ","ЛСЛ","ТМТ","ден","ден.","кр","лв","лв.","лей","руб","руб.","сом","сом.","щ.д","щ.д.","أ.م","أ.م.","ج.س","ج.س.","ج.م","ج.م.","د.أ","د.أ.","د.إ","د.إ.","د.ب","د.ب.","د.ت","د.ت.","د.ج","د.ج.","د.ع","د.ع.","د.ك","د.ك.","د.ل","د.ل.","د.م","د.م.","ر","ر.إ","ر.إ.","ر.س","ر.س.","ر.ع","ر.ع.","ر.ق","ر.ق.","ر.ي","ر.ي.","ریال","فرانک CFA","ل.س","ل.س.","ل.ل","ل.ل.","नेरू","रू","लेई","રૂ","રૂ.","ಲೀ","රු","රු.","සිෆ්එ","ብር","ឡូទី","レイ","元"];
  const SIGN_PRICE = /\p{Sc}\s?\p{Nd}|\p{Nd}\s?\p{Sc}/u;
  const CODE_PRICE = /(?:^|[^\p{L}])(\p{Lu}{3})\s?\p{Nd}|\p{Nd}\s?(\p{Lu}{3})(?=$|[^\p{L}])/gu;
  const BIDI_MARKS = /[\u200e\u200f\u061c\u2066-\u2069]/g;
  const localSymbols = new Map();
  /** The currency symbols and names ICU writes in a language with letters in them ("zł", "kr.", "ر.س.", "円"): the
   * currency parts of `formatToParts` for every ISO 4217 code, as symbol, narrow symbol and name. Built once a language. */
  function symbolsIn(lang) {
    let tag;
    try {
      tag = Intl.getCanonicalLocales(lang)[0];
    } catch {
      return [];
    }
    if (!tag) return [];
    if (!localSymbols.has(tag)) {
      const found = new Set();
      for (const currency of CURRENCY_CODES) {
        for (const currencyDisplay of ["symbol", "narrowSymbol", "name"]) {
          try {
            for (const part of new Intl.NumberFormat(tag, { style: "currency", currency, currencyDisplay }).formatToParts(2)) {
              const v = part.value.replace(BIDI_MARKS, "").trim();
              if (part.type === "currency" && /\p{L}/u.test(v)) found.add(v);
            }
          } catch {
            // A code this ICU can't format in that language: nothing to add.
          }
        }
      }
      localSymbols.set(tag, [...found]);
    }
    return localSymbols.get(tag);
  }

  /** Whether `sym` sits next to a number in `t` (one space between at most), and isn't part of a longer word. */
  function nextToNumber(t, sym) {
    for (let i = t.indexOf(sym); i >= 0; i = t.indexOf(sym, i + 1)) {
      const before = t.slice(0, i).replace(/ $/, "");
      const after = t.slice(i + sym.length).replace(/^ /, "");
      const numberBefore = /\p{Nd}$/u.test(before) && !/^\p{L}/u.test(t.slice(i + sym.length));
      const numberAfter = /^\p{Nd}/u.test(after) && !/\p{L}$/u.test(t.slice(0, i));
      if (numberBefore || numberAfter) return true;
    }
    return false;
  }

  /** A price in text, in any language: a currency sign or code next to a number, a symbol CLDR writes in any language
   * ("1299,00 zł" on an English page), or a currency as ICU writes it in the element's language, the page's or the
   * browser's, its long name included ("١٬٢٠٠٫٠٠ ر.س.", "1,200円"). */
  function hasPrice(text, el) {
    const t = String(text || "").replace(BIDI_MARKS, "").replace(/[\u00a0\u202f]/g, " ");
    if (!/\p{Nd}/u.test(t)) return false;
    if (SIGN_PRICE.test(t)) return true;
    for (const m of t.matchAll(CODE_PRICE)) if (CURRENCY_CODES.has(m[1] || m[2])) return true;
    if (CURRENCY_SYMBOLS.some((sym) => nextToNumber(t, sym))) return true;
    const own = el && el.closest("[lang]");
    const langs = new Set([own && own.getAttribute("lang"), document.documentElement.lang, ...(navigator.languages || [])].filter(Boolean));
    for (const lang of langs) if (symbolsIn(lang).some((sym) => nextToNumber(t, sym))) return true;
    return false;
  }

  /** Markup that says a click writes, in any language: a verb for Rails' `data-method` (or Turbo's), or for htmx. */
  function writeMarked(el) {
    const verb = (el.getAttribute("data-method") || el.getAttribute("data-turbo-method") || "get").toLowerCase();
    if (verb !== "get") return true;
    return ["post", "put", "patch", "delete"].some((v) => el.hasAttribute("hx-" + v) || el.hasAttribute("data-hx-" + v));
  }

  /** A link whose markup or address says its GET writes, or whose click sends: a download, a ping, a write's markup, a
   * token in its query (a CSRF token on a GET is a write's), Rails' `_method`, WooCommerce's `add-to-cart` or an `action`,
   * or `rel=nofollow` on a link a script reads `data-*` from. */
  function writingLink(el, url) {
    // A ping is a POST on the click, to any address, off the sites included.
    if (el.hasAttribute("download") || el.hasAttribute("ping") || writeMarked(el)) return true;
    for (const key of url.searchParams.keys()) {
      const k = key.toLowerCase();
      if (k.includes("nonce") || k.includes("csrf") || k.includes("token") || k === "sig" || k === "_method" || k === "add-to-cart" || k === "action") return true;
    }
    const rel = (el.getAttribute("rel") || "").toLowerCase().split(/\s+/);
    return rel.includes("nofollow") && [...el.attributes].some((a) => a.name.startsWith("data-"));
  }

  /** The elements `aria-controls` names, or null when it names none or one isn't on the page. */
  function controlled(el) {
    const ids = (el.getAttribute("aria-controls") || "").trim().split(/\s+/).filter(Boolean);
    if (!ids.length) return null;
    const els = ids.map((id) => document.getElementById(id));
    return els.every(Boolean) ? els : null;
  }

  /** Hidden now: what a disclosure shows is already on the page, not fetched by the click. */
  function hiddenNow(el) {
    if (el.hidden || el.closest("[hidden]") || el.closest("[aria-hidden=true]")) return true;
    const style = getComputedStyle(el);
    return style.display === "none" || style.visibility === "hidden";
  }

  /** What a write would show or take: a form, a submit, a dialog. */
  const WRITE_PARTS = "form, [role=form], button[type=submit], input[type=submit], input[type=image], dialog, [role=dialog], [role=alertdialog], [aria-modal=true]";
  const holdsWrite = (el) => el.matches(WRITE_PARTS) || !!el.querySelector(WRITE_PARTS);

  /**
   * Whether a button or tab shows, sorts or switches what's already on the page, by its markup alone, in any language
   * (docs/chrome.md, "View acts"): a tab of a tablist with its tabpanel, or a disclosure
   * (`aria-expanded="false"`) whose controlled elements are on the page, hidden, and hold no form, submit or dialog. Never
   * with a write's markup, or a price in its name or the item around it. `aria-pressed` and a switch are no evidence:
   * Like, Follow and a setting are writes.
   */
  function viewEvidence(el, role) {
    if (writeMarked(el) || hasPrice(nameOf(el, role), el) || hasPrice(nearbyText(el), el)) return false;
    if (role === "tab") {
      const panels = controlled(el);
      return !!el.closest("[role=tablist]") && !!panels && panels.every((p) => roleOf(p) === "tabpanel" && !holdsWrite(p));
    }
    if ((el.getAttribute("aria-expanded") || "").toLowerCase() === "false") {
      const shown = controlled(el);
      return !!shown && shown.every((c) => hiddenNow(c) && !holdsWrite(c));
    }
    return false;
  }

  /** Whether a button that opens a list or menu only opens it: no write's markup, no price, and what it controls (if
   * named) holds no form, submit or dialog. */
  function popupOnly(el, role) {
    if (writeMarked(el) || hasPrice(nameOf(el, role), el) || hasPrice(nearbyText(el), el)) return false;
    const opens = (el.getAttribute("aria-controls") || "").trim() ? controlled(el) : [];
    return !!opens && opens.every((c) => !holdsWrite(c));
  }

  /** Whether a checkbox or radio is a filter's: in a form that GETs, or controlling a part of the page that holds no
   * write. One in a form that posts (the terms), or alone, isn't. */
  function filterCheck(el, form) {
    if (writeMarked(el)) return false;
    if (form) return form.localName === "form" && (form.getAttribute("method") || "get").toLowerCase() === "get";
    const shows = controlled(el);
    return !!shows && shows.every((c) => !holdsWrite(c));
  }

  /**
   * The view act this element allows, or why none (docs/chrome.md, "View acts"): `{act}` with link, select, check or
   * page, or `{why}`. `sites` are the grant's.
   */
  function viewOf(el, role, sites) {
    if (inConsent(el)) return { why: "consent" };
    if (paymentFrame()) return { why: "payment_page" };
    if (el.localName === "a" && !linkURL(el)) return { why: "not_a_link" };
    if (el.matches("button[type=submit], input[type=submit], input[type=image]") || (el.localName === "button" && !el.getAttribute("type") && formOf(el))) {
      return { why: "submit" };
    }
    if (refusedIn(nameOf(el, role)) || refusedIn(nearbyText(el))) return { why: "refused_word" };
    if (el.localName === "a") {
      const url = linkURL(el);
      if (!within(url.hostname, sites)) return { why: "off_site" };
      // A link into a cart or checkout (`/cart/add?sku=…`, a GET with a side effect) is refused before it goes.
      if (cartPath(url.href)) return { why: "refused_word" };
      return writingLink(el, url) ? { why: "not_a_view" } : { act: "link" };
    }
    const form = formOf(el);
    if (form && typedForm(form)) return { why: "typed_form" };
    if (form && refusedForm(form)) return { why: "form_kind" };
    const popup = (el.getAttribute("aria-haspopup") || "").toLowerCase();
    if (el.localName === "select") return { act: "select" };
    if (role === "button" && /^(listbox|menu|true)$/.test(popup)) return popupOnly(el, role) ? { act: "select" } : { why: "not_a_view" };
    if ((role === "option" || role === "menuitemradio") && el.closest("[role=listbox], [role=menu]")) return { act: "select" };
    if (role === "menuitem" || role === "menuitemcheckbox") return sortMenu(el) ? { act: "select" } : { why: "not_a_view" };
    if (role === "checkbox" || role === "radio") return filterCheck(el, form) ? { act: "check" } : { why: "not_a_view" };
    if ((role === "button" || role === "tab") && !form) return viewEvidence(el, role) ? { act: "page" } : { why: "not_a_view" };
    return { why: "not_a_view" };
  }

  /** Whether the element can be a view act's target at all, so a read only weighs those. */
  function targetLike(el, role) {
    return role === "link" || role === "button" || role === "tab" || role === "checkbox" || role === "radio" || role === "switch" ||
      role === "option" || role === "menuitem" || role === "menuitemradio" || role === "menuitemcheckbox" || el.localName === "select";
  }

  /** A node's print, for `from` (docs/chrome.md): FNV-1a, 32 bits, over the UTF-8 of, for it and each node under it in
   * document order, its role, a line feed, its name and a line feed. */
  function nodePrint(n) {
    const text = flatten([n]).map((x) => x.role + "\n" + x.name + "\n").join("");
    let h = 0x811c9dc5;
    for (const b of new TextEncoder().encode(text)) {
      h ^= b;
      h = Math.imul(h, 0x01000193) >>> 0;
    }
    return h.toString(16).padStart(8, "0");
  }

  /** Containers a read may give in part, cut between their items; any other node comes whole or not at all. */
  const CUTTABLE = new Set(["list", "table", "main", "region", "navigation", "form", "search", "group", "radiogroup", "menu",
    "menubar", "listbox", "tablist", "complementary", "banner", "contentinfo", "dialog", "alertdialog"]);

  /**
   * The page as a tree (docs/chrome.md, "The structured read"): `{read_id, url, title, tree, more?, next_ref?}`. From the
   * main content, or the subtree at `ref`; `from` (a read's `next_ref`) goes on where that read stopped. At most `max`
   * elements and 64 KB, cut between whole items. `sites` mark the view acts; `withoutEditable` leaves editables out after a
   * hand-over.
   */
  function readPage(opts = {}) {
    const sites = Array.isArray(opts.sites) ? opts.sites : [];
    const withoutEditable = !!opts.withoutEditable;
    if (!document.body) return { error: "page_changed" };
    const asked = Number.isSafeInteger(opts.max) && opts.max > 0 ? opts.max : 0;
    let start = document.querySelector("main, [role=main]") || document.body;
    let budget = Math.min(asked || TREE_DEFAULT, TREE_MAX);
    if (opts.ref !== undefined) {
      start = elementAt(opts.ref);
      if (!start) return { error: "page_changed" };
      budget = Math.min(asked || TREE_SUBTREE_MAX, TREE_SUBTREE_MAX);
    }
    const from = opts.from === undefined ? null : String(opts.from); // with opts.fromPrint, the read's next_print
    const elements = new Map();

    const build = (el, path, depth) => {
      const out = [];
      if (depth > 80) return out;
      let text = "", runs = 0;
      const base = pathRef(path);
      const flush = () => {
        const t = M.maskText(clean(text, NAME_MAX));
        if (t) out.push({ ref: base + "t" + runs++, role: "text", name: t });
        text = "";
      };
      let ei = -1;
      for (const k of composedChildren(el)) {
        if (k.nodeType === Node.TEXT_NODE) {
          text += k.textContent;
          continue;
        }
        if (k.nodeType !== Node.ELEMENT_NODE) continue;
        ei++;
        // A slot's assigned nodes keep their own place in the light tree: their path is read from there.
        const childPath = el.localName === "slot" ? pathOf(k) || path.concat(ei) : path.concat(ei);
        flush();
        if (k.matches(SKIPPED) || hiddenEl(k)) continue;
        if (secretField(k)) continue;
        const role = roleOf(k);
        if (withoutEditable && (k.isContentEditable || role === "textbox" || role === "searchbox")) continue;
        // A radio where the choices can be the person's own: its label is the choice (a saved address), so it isn't given.
        if (role === "radio" && privateChoices(k)) continue;
        // A label is its field's name: one apart from its field isn't given again, and a secret field's label never.
        // So is the label of a radio left out above, with all its text.
        if (k.localName === "label" && k.control && (secretField(k.control) || !k.contains(k.control) ||
          (roleOf(k.control) === "radio" && privateChoices(k.control)))) continue;
        if (!KEPT.has(role)) {
          out.push(...build(k, childPath, depth + 1));
          continue;
        }
        const node = { ref: pathRef(childPath), role, name: nameOf(k, role) };
        if (role === "link") {
          const u = M.maskURL(k.href || "");
          if (u) node.url = u;
        }
        if (targetLike(k, role)) {
          const view = viewOf(k, role, sites);
          if (view.act) node.act = view.act;
        }
        const choices = k.localName === "select" || role === "listbox" || role === "menu" || role === "radiogroup";
        if (choices && privateChoices(k)) {
          // In a sign-in, address, cart or checkout form, or a paying or cart page with no form: no options, of a <select>,
          // a listbox, a menu or a radio group: they can be the person's own (saved addresses).
        } else if (k.localName === "select") {
          // Its options by name, never which one is chosen.
          const all = Array.from(k.children);
          const kids = all.filter((o) => o.localName === "option").slice(0, MAX_OPTIONS)
            .map((o) => ({ ref: pathRef(childPath.concat(all.indexOf(o))), role: "option", name: M.maskText(clean(o.label || o.textContent, NAME_MAX)) }))
            .filter((o) => o.name);
          if (kids.length) node.children = kids;
        } else if ((!isField(k, role) || role === "listbox") && (!NAME_FROM_CONTENT.has(role) || role === "option")) {
          const kids = build(k, childPath, depth + 1);
          if (kids.length && !(kids.length === 1 && kids[0].role === "text" && kids[0].name === node.name)) node.children = kids;
        }
        if (!node.name && !node.children && !node.act) continue;
        elements.set(node.ref, k);
        out.push(node);
      }
      flush();
      return out;
    };

    const all = build(start, pathOf(start) || [], 0);
    // Document order, for `from`: everything before it is left out, but its containers stay, holding what's after it.
    const order = new Map();
    const number = (nodes) => nodes.forEach((n) => (order.set(n.ref, order.size), n.children && number(n.children)));
    number(all);
    if (from !== null && !order.has(from)) return { error: "page_changed" };
    if (from !== null) {
      // The node now at `from` must be the one the read named: the same path can name another node once the page changed.
      const at = flatten(all).find((n) => n.ref === from);
      if (typeof opts.fromPrint !== "string" || nodePrint(at) !== opts.fromPrint) return { error: "page_changed" };
    }
    const fromAt = from === null ? -1 : order.get(from);
    const last = (n) => (n.children && n.children.length ? last(n.children[n.children.length - 1]) : order.get(n.ref));
    const count = (n) => 1 + (n.children ? n.children.reduce((sum, c) => sum + count(c), 0) : 0);
    const enc = new TextEncoder();
    const sizeOf = (n) => enc.encode(JSON.stringify(n)).length + 1;
    const state = { used: 0, bytes: 0, next: null, given: 0 }; // given: nodes given whole
    const take = (nodes) => {
      const out = [];
      for (const n of nodes) {
        if (state.next !== null) break;
        const at = order.get(n.ref);
        if (last(n) < fromAt) continue;
        if (at < fromAt) {
          // A container of `from`: given with its children from `from` on.
          const kids = take(n.children || []);
          if (kids.length) out.push({ ...n, children: kids });
          continue;
        }
        const c = count(n), b = sizeOf(n);
        if (state.used + c <= budget && state.bytes + b <= TREE_MAX_BYTES) {
          out.push(n);
          state.used += c;
          state.bytes += b;
          state.given += 1;
          continue;
        }
        if (CUTTABLE.has(n.role) && n.children && n.children.length && (!state.given || state.used + 1 < budget)) {
          const head = { ...n, children: [] };
          state.used += 1;
          state.bytes += sizeOf(head);
          head.children = take(n.children);
          if (head.children.length) out.push(head);
          else if (state.next === null) state.next = n.ref;
          continue;
        }
        if (!state.given) {
          // One item bigger than a whole read still comes whole: the read is never empty, and the next one moves on.
          out.push(n);
          state.used += c;
          state.bytes += b;
          state.given += 1;
          continue;
        }
        state.next = n.ref;
      }
      return out;
    };
    const tree = take(all);

    const read_id = newId();
    treeCurrent = { read_id, href: location.href };
    treeRefs = new Map();
    // Every target the read gave, with an act or not, so a refused one is refused for its own reason.
    for (const n of flatten(tree)) if (elements.has(n.ref) && targetLike(elements.get(n.ref), n.role)) treeRefs.set(n.ref, elements.get(n.ref));
    treePrints = new Map(Array.from(treeRefs, ([ref, el]) => [ref, printOf(el)]));
    const page = { read_id, url: bare(location.href), title: M.maskText(clean(document.title, 300)), tree };
    if (state.next !== null) {
      page.more = true;
      page.next_ref = state.next;
      page.next_print = nodePrint(flatten(all).find((n) => n.ref === state.next));
    }
    return page;
  }

  function flatten(nodes, out = []) {
    for (const n of nodes) {
      out.push(n);
      if (n.children) flatten(n.children, out);
    }
    return out;
  }

  /** The role words a find understands, and the roles each matches. */
  const FIND_ROLES = {
    link: ["link"], button: ["button"], heading: ["heading"], option: ["option", "menuitemradio", "menuitem"],
    select: ["combobox", "listbox"], sort: ["combobox", "listbox", "button", "menuitem", "option"],
    filter: ["combobox", "listbox", "checkbox", "radio", "button"], tile: ["listitem", "article"], listitem: ["listitem"],
    article: ["article"], checkbox: ["checkbox"], searchbox: ["searchbox"], textbox: ["textbox"],
  };

  /** Nodes matching a short description in the page's own words: a role word and the name's words; at most 20, best first. */
  function find(query, opts = {}) {
    const page = readPage({ sites: opts.sites, withoutEditable: opts.withoutEditable, ref: "e", max: TREE_SUBTREE_MAX });
    if (page.error) return page;
    const words = String(query || "").toLowerCase().split(/\s+/).filter(Boolean);
    const roles = new Set(words.flatMap((w) => FIND_ROLES[w] || []));
    const terms = words.filter((w) => !FIND_ROLES[w]);
    const scored = [];
    for (const n of flatten(page.tree)) {
      if (n.role === "text" || (roles.size && !roles.has(n.role))) continue;
      const name = (n.name || "").toLowerCase();
      const hits = terms.filter((t) => name.includes(t)).length;
      if ((terms.length && hits < terms.length) || (!terms.length && !roles.size)) continue;
      scored.push({ n, score: -name.length });
    }
    scored.sort((a, b) => b.score - a.score);
    return { read_id: page.read_id, matches: scored.slice(0, FIND_MAX).map(({ n }) => ({ ref: n.ref, role: n.role, name: n.name })) };
  }

  /**
   * One view act on a target of the latest tree read (docs/chrome.md, "View acts"): `{ok, navigates?}` or `{error}` with
   * the refusal's reason, nothing done. `choose` names a select's option. The page's own check; the runner fences the tab.
   */
  function viewAct(ref, readId, opts = {}) {
    if (!treeCurrent || readId !== treeCurrent.read_id || treeCurrent.href !== location.href) return { error: "page_changed" };
    let el = treeRefs.get(ref);
    if (!el) {
      // A target the read left out (a field with nothing to give): refused for its own reason, never run.
      const at = elementAt(ref);
      if (!at || !targetLike(at, roleOf(at))) return { error: "page_changed" };
      const why = viewOf(at, roleOf(at), Array.isArray(opts.sites) ? opts.sites : []);
      return { error: why.why || "not_a_view" };
    }
    if (!el.isConnected || elementAt(ref) !== el || treePrints.get(ref) !== printOf(el)) return { error: "page_changed" };
    const role = roleOf(el);
    const view = viewOf(el, role, Array.isArray(opts.sites) ? opts.sites : []);
    if (view.why) return { error: view.why };
    if (opts.kind && opts.kind !== view.act) return { error: "not_a_view" };
    if (view.act === "link") {
      // A plain navigation to its address, never a click a script could turn into something else.
      location.assign(linkURL(el).href);
      return { ok: true, navigates: true };
    }
    if (el.localName === "select") {
      const want = clean(String(opts.choose || ""), NAME_MAX);
      const i = Array.from(el.options).findIndex((o) => M.maskText(clean(o.label || o.textContent, NAME_MAX)) === want);
      if (i < 0) return { error: "no_option" };
      if (el.selectedIndex !== i) {
        el.selectedIndex = i;
        el.dispatchEvent(new Event("input", { bubbles: true }));
        el.dispatchEvent(new Event("change", { bubbles: true }));
      }
      return { ok: true };
    }
    el.click();
    return { ok: true };
  }

  // refOf names an element as a read does: the worker's tests find a target by it.
  const refOf = (el) => { const p = pathOf(el); return p ? pathRef(p) : null; };
  root.__planqueTree = { readPage, find, viewAct, refOf };
})(globalThis);
