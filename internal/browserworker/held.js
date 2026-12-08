// A held send's check of its page (hold.go), run in an isolated world the
// page's own script can't reach: each field the page marks as a password
// (its name, id and current value), and the names of its card and code
// fields. The name rules are page.js's, kept the same by a test.
(() => {
  const PASSWORD_NAMES = /passw(or)?d|passwd|pwd|passphrase/i;
  const CARD_NAMES = /card.?number|cardnum|cc.?num|cvc|cvv|csc|card.?code|security.?code|expir|exp.?date|cc-?exp|pan\b/i;
  const CODE_NAMES = /otp|one.?time|verification.?code|2fa|mfa|sms.?code|auth.?code|passcode|pin\b/i;
  const typable = (type) => !["checkbox", "radio", "hidden", "submit", "button", "image", "reset", "file", "range", "color"].includes(type);
  const p = [], s = [];
  const walk = (root) => {
    for (const el of root.querySelectorAll("input, textarea")) {
      const ac = (el.getAttribute("autocomplete") || "").toLowerCase();
      const t = (el.getAttribute("type") || "text").toLowerCase();
      const named = ["name", "id", "aria-label", "placeholder", "data-elements"].map((a) => el.getAttribute(a) || "").join(" ");
      const name = el.getAttribute("name") || "", id = el.getAttribute("id") || "";
      if (t === "password" || /current-password|new-password/.test(ac) ||
        (typable(t) && (el.hasAttribute("data-planque-was-password") || PASSWORD_NAMES.test(named)))) {
        p.push({n: name, i: id, v: el.value || ""});
      } else if (/cc-number|cc-csc|cc-exp|one-time-code/.test(ac) || CARD_NAMES.test(named) || CODE_NAMES.test(named)) {
        if (name) s.push(name);
        if (id) s.push(id);
      }
    }
    for (const el of root.querySelectorAll("*")) if (el.shadowRoot) walk(el.shadowRoot);
  };
  walk(document);
  return JSON.stringify({p, s});
})()
