// The values that stand in a page's own markup, kept in the isolated world of
// its frame before a step acts (ownsend.go): the page's script can't reach
// that world, and what it writes into the page at the step isn't among them.
// Every attribute counts but the value of a field somebody types in, and so
// does what a hidden field, a button, a box or an option would send. The
// function it leaves says which of some values stood there.
(() => {
  const fixed = ["checkbox", "radio", "hidden", "submit", "button", "image", "reset"];
  const own = new Set();
  const walk = (root) => {
    for (const el of root.querySelectorAll("*")) {
      const tag = el.localName;
      const typed = tag === "textarea" || tag === "input" && !fixed.includes((el.getAttribute("type") || "text").toLowerCase());
      for (const a of el.attributes) if (!(typed && a.name === "value")) own.add(a.value.trim());
      if (tag === "option" || tag === "button" || tag === "input" && !typed) own.add(String(el.value).trim());
      if (el.shadowRoot) walk(el.shadowRoot);
    }
  };
  walk(document);
  globalThis.planqueOwn = (values) => JSON.stringify(values.map((v) => own.has(v.trim())));
})()
