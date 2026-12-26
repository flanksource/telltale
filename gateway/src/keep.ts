// Keeps what somebody slow or limited was asked for, in memory alone.

const MINUTE = 60_000;

/** How long a value is used without asking again, and how long an old one still is while asking fails. */
const FRESH = 5 * MINUTE;
const STALE = 60 * MINUTE;
/** How long to wait for an answer, and after a failure, before asking anything again. */
const PATIENCE = 10_000;
const PAUSE = 15_000;

/** Why there is no value. `missing` is about that name alone, and means that an old one is over too. */
export type Failure = Error & { missing?: boolean };

export interface Entry {
  reference: string;
  reason: string;
  /** What is used all the same. */
  using?: string;
}

interface Known {
  at: number;
  value: string;
  asking?: Promise<string>;
}

export class Keeper {
  readonly #ask: (name: string) => Promise<string>;
  readonly #log: (entry: Entry) => void;
  readonly #values = new Map<string, Known>();
  #failed?: { at: number; reason: string };

  constructor(ask: (name: string) => Promise<string>, log: (entry: Entry) => void) {
    this.#ask = ask;
    this.#log = log;
  }

  async read(name: string): Promise<string> {
    const known = this.#values.get(name) ?? { at: -Infinity, value: "" };
    this.#values.set(name, known);
    if (Date.now() - known.at < FRESH) return known.value;
    try {
      // Requests that come together ask once.
      known.asking ??= this.#fetch(name).finally(() => delete known.asking);
      const value = await known.asking;
      Object.assign(known, { value, at: Date.now() });
      return value;
    } catch (thrown) {
      const error = thrown as Failure;
      // Forgotten for good, or a later failure would bring it back.
      if (error.missing) Object.assign(known, { value: "", at: -Infinity });
      const age = Date.now() - known.at;
      const old = age < STALE;
      this.#log({ reference: name, reason: error.message, ...(old && { using: `the value from ${Math.round(age / MINUTE)} minutes ago` }) });
      if (old) return known.value;
      throw error;
    }
  }

  async #fetch(name: string): Promise<string> {
    // The limits of whoever is asked are for everybody, so an outage must not use them up.
    if (this.#failed && Date.now() - this.#failed.at < PAUSE) throw new Error(`not asked again so soon after: ${this.#failed.reason}`);
    try {
      const value = await within(PATIENCE, this.#ask(name));
      this.#failed = undefined;
      return value;
    } catch (thrown) {
      const error = thrown as Failure;
      if (!error.missing) this.#failed = { at: Date.now(), reason: error.message };
      throw error;
    }
  }
}

function within<T>(patience: number, work: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout>;
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error(`no answer within ${patience / 1000} seconds`)), patience);
  });
  return Promise.race([work, late]).finally(() => clearTimeout(timer));
}
