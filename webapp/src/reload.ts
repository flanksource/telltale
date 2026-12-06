/** Loads the current location afresh from the server: the way out of a page chunk that cannot load, which React keeps rejected. */
export function reloadPage(): void {
  window.location.reload();
}
