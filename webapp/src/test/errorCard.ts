/**
 * The error card an alert region belongs to. `InlineError` announces only its title and message
 * (`role="alert"`). Its actions (Retry, Run now, Copy) are siblings of that region inside the card.
 */
export function errorCardOf(alert: HTMLElement): HTMLElement {
  const card = alert.closest<HTMLElement>("[data-error-details]");
  if (!card) {
    throw new Error(`The alert "${alert.textContent}" has no enclosing InlineError card.`);
  }
  return card;
}
