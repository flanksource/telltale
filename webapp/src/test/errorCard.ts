/**
 * The error card an alert region belongs to. `InlineError` announces only its title and message
 * (`role="alert"`); its actions (Retry, Run now, Copy) are siblings of that region inside the same
 * `<details>` card, so a test scoping to one error looks there, not inside the alert.
 */
export function errorCardOf(alert: HTMLElement): HTMLElement {
  const card = alert.closest<HTMLElement>("details");
  if (!card) {
    throw new Error(`The alert "${alert.textContent}" is not inside an InlineError card (no enclosing <details>).`);
  }
  return card;
}
