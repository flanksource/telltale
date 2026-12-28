/** What is wrong with one input, by the field name that the server uses for it. */
export interface FieldError {
  field: string;
  message: string;
}

/** The server's field names, with list indexes as segments: administrators[0].key is administrators.0.key. */
export function normalizeField(field: string): string {
  return field.replace(/\[(\d+)\]/g, ".$1");
}

export const fieldID = (field: string) => `setup-${field.replaceAll(".", "-")}`;

/** An https URL, or what to say of one that isn't. */
export function httpsURL(value: string): URL | undefined {
  try {
    const url = new URL(value);
    return url.protocol === "https:" && url.host !== "" ? url : undefined;
  } catch {
    return undefined;
  }
}
