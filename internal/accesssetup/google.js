(step, argument) => {
  // The console has no stable IDs, so everything goes by what a person reads.
  const every = (root, found = []) => {
    for (const element of root.querySelectorAll("*")) {
      found.push(element);
      if (element.shadowRoot) every(element.shadowRoot, found);
    }
    return found;
  };
  const elements = every(document);
  const visible = (element) => element.getClientRects().length > 0;
  const words = (text) => (text || "").replace(/\s+/g, " ").trim();
  const label = (element) => {
    const ids = (element.getAttribute("aria-labelledby") || "").split(/\s+/).filter(Boolean);
    const named = ids.map((id) => words(element.getRootNode().getElementById?.(id)?.textContent)).join(" ");
    return words(element.getAttribute("aria-label")) || words(named) || words(element.labels?.[0]?.textContent) || words(element.closest("mat-form-field, cfc-select, label")?.textContent) || words(element.textContent);
  };
  const all = (selector, pattern) => elements.filter((element) => element.matches(selector) && visible(element) && pattern.test(label(element)));
  const type = () => all('[role="combobox"], select', /application type/i)[0];
  const click = (element) => {
    if (!element || element.disabled || element.getAttribute("aria-disabled") === "true") return false;
    element.click();
    return true;
  };
  const focus = (element) => {
    if (!element) return false;
    element.focus();
    element.select?.();
    return true;
  };
  switch (step) {
    case "form":
      return Boolean(type());
    case "openType":
      return click(type());
    case "chooseWeb":
      return click(all('[role="option"], option', /^web application$/i)[0]);
    case "focusName":
      return focus(all('input[type="text"], input:not([type])', /^name\b/i)[0]);
    case "addRedirect":
      // The first is for JavaScript origins.
      return click(all('button, [role="button"]', /add uri/i).at(-1));
    case "focusRedirect":
      return focus(all('input[type="text"], input[type="url"], input:not([type])', /uris?\b/i).at(-1));
    case "focused": {
      let active = document.activeElement;
      while (active?.shadowRoot?.activeElement) active = active.shadowRoot.activeElement;
      return active?.value === argument;
    }
    case "create":
      return click(all('button, [role="button"]', /^create$/i)[0]);
    case "result": {
      const text = elements.filter(visible).map((element) => element.value ?? [...element.childNodes].filter((node) => node.nodeType === 3).map((node) => node.data).join(" ")).join("\n");
      const id = text.match(/\b\d+-[a-z0-9]+\.apps\.googleusercontent\.com\b/)?.[0];
      const secret = text.match(/\bGOCSPX-[A-Za-z0-9_-]{20,}/)?.[0];
      return id && secret ? { id, secret } : null;
    }
  }
  throw new Error(`there is no step ${step}`);
}
