/**
 * The error card an alert region belongs to. `InlineError` announces only its title and message
 * (`role="alert"`); its actions (Retry, Run now, Copy) are siblings of that region inside the same
 * `[data-error-details]` card, so a test scoping to one error looks there, not inside the alert. The
 * card is a `<details>` only when it has more to expand, such as a stack trace, and a `<div>` otherwise.
 */
export function errorCardOf(alert: HTMLElement): HTMLElement {
  const card = alert.closest<HTMLElement>("[data-error-details]");
  if (!card) {
    throw new Error(`The alert "${alert.textContent}" is not inside an InlineError card (no enclosing [data-error-details]).`);
  }
  return card;
}
