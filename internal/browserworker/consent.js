  // A consent wall (tafs docs/chrome.md, "A consent wall"; the cases are vectors/consent-wall.json, which both browsers hold):
  // the same rule as the tafs extension's page.js (consentBox, consentWall, wallName, topAt), put into step.js and tree.js
  // (consent.go), so an act in the hosted browser is refused where one in the owner's Chrome is.

  /** The consent banner `el` sits in: the nearest dialog or box around it named for cookies or consent, or null. */
  function consentBox(el) {
    const SEL = "[role=dialog], [role=alertdialog], dialog, [aria-modal=true], [id], [class]";
    for (let box = el.closest(SEL); box; box = box.parentElement && box.parentElement.closest(SEL)) {
      const named = [box.getAttribute("aria-label"), box.id, typeof box.className === "string" ? box.className : ""].join(" ");
      if (/(cookie|consent|gdpr|privacy|datenschutz|confidentialit|privacidad|クッキー)/i.test(named)) return box;
    }
    return null;
  }

  /** Whether `el` is drawn: connected, shown, not transparent, with a box of some size. */
  function consentVisible(el) {
    if (!el.isConnected) return false;
    const style = getComputedStyle(el);
    if (style.visibility === "hidden" || style.display === "none" || Number(style.opacity) === 0) return false;
    const rects = el.getClientRects();
    return rects.length > 0 && Array.from(rects).some((r) => r.width > 0 && r.height > 0);
  }

  /**
   * Whether `el` is on top at its centre once scrolled there (`on`), and the page's element that is (`hit`, null when nothing
   * is: an empty box, or a centre off the window).
   */
  function topAt(el) {
    el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) return { on: false, hit: null };
    const x = r.left + r.width / 2;
    const y = r.top + r.height / 2;
    if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) return { on: false, hit: null };
    const hit = document.elementsFromPoint(x, y)[0] || null;
    const on = !!hit && (hit === el || el.contains(hit) || (!!el.labels && Array.from(el.labels).some((l) => l.contains(hit))));
    return { on, hit };
  }

  /**
   * A banner's name, cut to 80 characters (planque masks it, in the worker and again in planque): its label, or what labels it,
   * else the label of the dialog inside it (a banner's backdrop holds one), else its first heading's words; "" when it has none.
   */
  function wallName(box) {
    const cut = (t) => String(t || "").replace(/\s+/g, " ").trim().slice(0, 80);
    const labelOf = (n) => {
      let name = n.getAttribute("aria-label") || "";
      const by = n.getAttribute("aria-labelledby");
      if (!cut(name) && by) {
        name = by.split(/\s+/).map((id) => document.getElementById(id)).filter(Boolean).map((t) => t.textContent).join(" ");
      }
      return name;
    };
    let name = labelOf(box);
    if (!cut(name)) {
      const d = box.querySelector("[role=dialog], [role=alertdialog], dialog, [aria-modal=true]");
      if (d) name = labelOf(d);
    }
    if (!cut(name)) {
      const h = box.querySelector("h1, h2, h3, h4, [role=heading]");
      if (h) name = h.textContent;
    }
    return cut(name);
  }

  /**
   * The consent wall an act on `el` runs into: the banner `el` sits in, or else (`covered`: `el` is drawn) the banner on top of
   * `el` at its centre, where the act would land. `{name}` or null. A banner's buttons are the person's choice, never a taf's.
   */
  function consentWall(el, covered) {
    let box = consentBox(el);
    if (!box && covered) {
      const { on, hit } = topAt(el);
      if (!on && hit) box = consentBox(hit);
    }
    return box ? { name: wallName(box) } : null;
  }
