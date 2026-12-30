/** Whoever is signed in. The token says so to the hub, and is asked for each time since it lasts a minute. */
export interface Person {
  id: string;
  name: string;
  token: () => Promise<string>;
}

export type Form = "sign-up" | "sign-in";

/** All that the page knows of who signs people in, so that a test can stand in for Clerk. */
export interface Door {
  /** The same object until somebody else signs in or out. */
  person: () => Person | null;
  /** Calls back when that changes, until the function that it gives is called. */
  watch: (changed: () => void) => () => void;
  /** Puts a form there, until the function that it gives is called. */
  show: (form: Form, at: HTMLDivElement) => () => void;
  signOut: () => Promise<void>;
}

export type OpenDoor = (publishableKey: string) => Promise<Door>;
