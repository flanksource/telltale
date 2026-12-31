import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AccountPage } from "./AccountPage";
import type { App, Code, Vault } from "./api";
import type { Door, Person } from "./door";
import { AppPage } from "./AppPage";
import { StartPage } from "./StartPage";

const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1";
const ANDROID = "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/130.0 Mobile Safari/537.36";
const LINK = "https://hub.example.com/start#";

const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
const refusal = (status: number, error: string) => json({ error }, status);

const vault = (changes: Partial<Vault> = {}): Vault => ({ organization: "acme", environment: "test", state: "reserved", at: "2026-12-30T10:00:00Z", ...changes });
const begun = (changes: Partial<Vault> = {}) => vault({ state: "begun", genesis: "g1", mark: "river canal 42", ...changes });

/** A stand-in for the hub, which keeps what was asked for. */
function fakeHub() {
  const hub = {
    vaults: [] as Vault[],
    codes: 0,
    seconds: 600,
    production: false,
    app: undefined as App | undefined,
    /** Answers before the hub does, such as with a refusal. */
    answer: (_path: string): Response | undefined => undefined,
    asked: [] as { path: string; body: unknown; authorization: string | null; credentials: RequestInit["credentials"] }[],
  };
  vi.stubGlobal("fetch", vi.fn(async (path: string, init?: RequestInit) => {
    const body = init?.body === undefined ? undefined : (JSON.parse(String(init.body)) as { organization?: string; genesis?: string });
    hub.asked.push({ path, body, authorization: new Headers(init?.headers).get("Authorization"), credentials: init?.credentials });
    const own = hub.answer(path);
    if (own) return own;
    switch (path) {
      case "/v1/account": return json({ publishableKey: "pk_test_x", production: hub.production, app: hub.app });
      case "/v1/account/vaults": return json(hub.vaults);
      case "/v1/account/codes": {
        hub.vaults = [...hub.vaults.filter(one => one.organization !== body!.organization), vault({ organization: body!.organization! })];
        return json({ link: `${LINK}T${++hub.codes}`, seconds: hub.seconds } satisfies Code);
      }
      case "/v1/account/confirm": hub.vaults = hub.vaults.map(one => (one.genesis === body!.genesis ? { ...one, state: "confirmed" } : one)); return json({});
      case "/v1/account/discard": hub.vaults = hub.vaults.filter(one => one.genesis !== body!.genesis); return json({});
    }
    throw new Error(`nothing answers ${path}`);
  }));
  return hub;
}

const ALICE: Person = { id: "user_1", name: "alice@example.com", token: async () => "alice-token" };

/** A stand-in for Clerk: a button signs alice in. */
function fakeDoor(first: Person | null = ALICE): Door {
  let person = first;
  const watching = new Set<() => void>();
  const become = (next: Person | null) => { person = next; for (const changed of watching) changed(); };
  return {
    person: () => person,
    watch: changed => { watching.add(changed); return () => watching.delete(changed); },
    show: (form, at) => {
      const button = document.createElement("button");
      button.textContent = form;
      button.onclick = () => become(ALICE);
      at.append(button);
      return () => button.remove();
    },
    signOut: async () => become(null),
  };
}

const open = (door = fakeDoor(), path = "/") => render(<AccountPage openDoor={async () => door} path={path} />);
const type = (name: string) => fireEvent.change(screen.getByLabelText(/Your organization/), { target: { value: name } });
const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const code = () => screen.queryByRole("img", { name: "Code to start your vault" });
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

async function openCode(name = "acme") {
  await screen.findByRole("heading", { name: "Name your vault" });
  type(name);
  press("Get a code for my phone");
  await screen.findByRole("heading", { name: `Start ${name} with your iPhone` });
}

let hub: ReturnType<typeof fakeHub>;
beforeEach(() => { hub = fakeHub(); });
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });
const be = (agent: string) => vi.spyOn(navigator, "userAgent", "get").mockReturnValue(agent);

describe("signing up", () => {
  it("goes from an account to a vault that is ready", async () => {
    open(fakeDoor(null));
    expect(await screen.findByText("This account lists your vaults. It can't open them.")).toBeVisible();
    press("sign-up");
    await openCode();
    expect(code()).toBeVisible();

    hub.vaults = [begun()];
    expect(await screen.findByRole("heading", { name: "Does your iPhone show the same?" })).toHaveFocus();
    expect(screen.getByText("river canal 42")).toBeVisible();
    press("Yes, that's mine");
    expect(await screen.findByRole("heading", { name: "acme is ready" })).toHaveFocus();
    expect(screen.getByText("Only one administrator")).toBeVisible();
    expect(screen.getAllByRole("listitem").map(item => within(item).getByText(/./, { selector: "p.font-medium" }).textContent)).toEqual([
      "Add a second administrator", "Add a second person's device", "Run a vault service", "Store the first secret",
    ]);
    press("My vaults");
    expect(await screen.findByRole("button", { name: "Open acme" })).toBeVisible();
    expect(hub.asked.filter(one => one.path !== "/v1/account").every(one => one.authorization === "Bearer alice-token" && one.credentials === "omit")).toBe(true);
  });

  it("says what Telltale can and can't do before anything is made", async () => {
    const promises = ["Telltale can't open or use your secrets, or approve anything for you. Your keys stay in your phone.", "Telltale can read your vault's record: names, rules, requests and their reasons."];
    const said = () => screen.getAllByText((_, element) => element?.tagName === "P" && promises.includes(element.textContent)).map(element => element.textContent);
    open(fakeDoor(null));
    await screen.findByText("This account lists your vaults. It can't open them.");
    expect(said()).toEqual(promises);
    press("sign-up");
    await screen.findByRole("heading", { name: "Name your vault" });
    expect(said()).toEqual(promises);
    expect(document.body.textContent).not.toMatch(/zero.knowledge/i);
  });

  it("shows the form to sign in where Clerk sends people who have an account", async () => {
    open(fakeDoor(null), "/sign-in");
    expect(await screen.findByRole("button", { name: "sign-in" })).toBeVisible();
  });
});

describe("a name", () => {
  beforeEach(async () => { open(); await screen.findByRole("heading", { name: "Name your vault" }); });
  const field = () => screen.getByLabelText(/Your organization/);

  it("is checked before the hub is asked", () => {
    type("a");
    press("Get a code for my phone");
    expect(field()).toHaveAccessibleDescription(/3 to 40 lower-case letters/);
    expect(field()).toHaveFocus();
    expect(hub.asked.some(one => one.path === "/v1/account/codes")).toBe(false);
    type("Acme");
    expect(field()).toHaveValue("acme");
  });

  it("says that it is taken, and goes on with another", async () => {
    hub.answer = path => (path === "/v1/account/codes" ? refusal(409, "acme is taken") : undefined);
    type("acme");
    press("Get a code for my phone");
    await waitFor(() => expect(field()).toHaveAccessibleDescription("acme is taken. Choose another name."));
    hub.answer = () => undefined;
    type("acme-two");
    expect(field()).not.toHaveAccessibleDescription(/taken/);
    press("Get a code for my phone");
    expect(await screen.findByRole("heading", { name: "Start acme-two with your iPhone" })).toBeVisible();
  });

  it("is for tests until production is open", () => {
    expect(screen.getByRole("radio", { name: /Test/ })).toBeChecked();
    expect(screen.getByRole("radio", { name: /Production.*Not open yet/ })).toBeDisabled();
  });

  it.each([
    [403, "an account can have 3 vaults", "An account can have 3 vaults."],
    [429, "that were 20 codes: wait an hour", "That were 20 codes: wait an hour."],
    [503, "this hub has no room for more vaults now", "This hub has no room for more vaults now."],
  ])("shows a limit of the hub (%i)", async (status, error, shown) => {
    hub.answer = path => (path === "/v1/account/codes" ? refusal(status, error) : undefined);
    type("acme");
    press("Get a code for my phone");
    expect(await screen.findByRole("alert")).toHaveTextContent(shown);
    expect(field()).toHaveValue("acme");
  });
});

it("can be for production once the hub allows it", async () => {
  hub.production = true;
  open();
  fireEvent.click(await screen.findByRole("radio", { name: /Production/ }));
  type("acme");
  press("Get a code for my phone");
  await screen.findByText(/^Works for/);
  expect(hub.asked.find(one => one.path === "/v1/account/codes")?.body).toEqual({ organization: "acme", environment: "production" });
});

describe("a code", () => {
  const codes = () => hub.asked.filter(one => one.path === "/v1/account/codes").length;

  it("replaces itself when its ten minutes are over", async () => {
    open();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await openCode();
    const first = code()!.innerHTML;
    await pass(590_000);
    expect(codes()).toBe(1);
    await pass(12_000);
    await waitFor(() => expect(codes()).toBe(2));
    await waitFor(() => expect(code()?.innerHTML).toBeTruthy());
    expect(code()!.innerHTML).not.toBe(first);
    expect(screen.getByText(/^Works for/)).toHaveTextContent(/Works for (10:00|9:5\d)/);
  });

  it("isn't replaced while nobody looks, which would hold the name for ever", async () => {
    open();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await openCode();
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await pass(3_600_000);
    expect(codes()).toBe(1);
    visibility.mockReturnValue("visible");
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    await waitFor(() => expect(codes()).toBe(2));
  });

  it("isn't replaced if a phone used it at the last moment", async () => {
    open();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    hub.seconds = 1;
    let polls = 0;
    hub.answer = path => {
      // The poll in between still has it without the phone.
      if (path === "/v1/account/vaults" && codes() === 1 && ++polls > 0) hub.vaults = [begun()];
      return undefined;
    };
    await openCode();
    await pass(1500);
    expect(await screen.findByText("river canal 42")).toBeVisible();
    expect(codes()).toBe(1);
  });

  it("stops and says why if no more can be had", async () => {
    open();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await openCode();
    hub.answer = path => (path === "/v1/account/codes" ? refusal(429, "that were 20 codes: wait an hour") : undefined);
    await pass(610_000);
    expect(await screen.findByRole("alert")).toHaveTextContent("That were 20 codes: wait an hour.");
    const before = codes();
    await pass(60_000);
    expect(codes()).toBe(before);
    hub.answer = () => undefined;
    press("Try again");
    await waitFor(() => expect(code()).toBeVisible());
  });

  it("says that a phone has it, and can be taken back", async () => {
    open();
    await openCode();
    hub.vaults = [vault({ state: "claimed" })];
    expect(await screen.findByRole("heading", { name: "Finish on your iPhone" })).toBeVisible();
    expect(code()).toBeNull();
    press("Get a new code");
    hub.answer = path => (path === "/v1/account/vaults" && codes() === 2 ? refusal(503, "slow") : undefined);
    await waitFor(() => expect(code()).toBeVisible());
    expect(codes()).toBe(2);
  });

  it("goes on by itself after the hub couldn't be reached", async () => {
    open();
    await openCode();
    hub.answer = () => { throw new TypeError("Failed to fetch"); };
    expect(await screen.findByText(/The hub can't be reached.*tries again by itself/)).toBeVisible();
    expect(code()).toBeVisible();
    hub.answer = () => undefined;
    hub.vaults = [begun()];
    expect(await screen.findByText("river canal 42")).toBeVisible();
    expect(screen.queryByText(/can't be reached/)).toBeNull();
  });
});

describe("words that differ", () => {
  it("throws the vault away, and starts again with the same name", async () => {
    hub.vaults = [begun()];
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Compare acme" }));
    press("No, throw it away");
    expect(await screen.findByRole("heading", { name: "That vault is gone" })).toHaveFocus();
    expect(hub.asked.find(one => one.path === "/v1/account/discard")?.body).toEqual({ genesis: "g1" });
    press("Start again");
    expect(await screen.findByLabelText(/Your organization/)).toHaveValue("acme");
  });

  it("says why it can't be thrown away any more", async () => {
    hub.vaults = [begun()];
    hub.answer = path => (path === "/v1/account/discard" ? refusal(403, "only an administrator can end this vault now") : undefined);
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Compare acme" }));
    press("No, throw it away");
    expect(await screen.findByRole("alert")).toHaveTextContent("Only an administrator can end this vault now.");
    expect(screen.getByRole("button", { name: "Yes, that's mine" })).toBeEnabled();
  });
});

describe("the vaults of somebody who comes back", () => {
  it("lists them, and gets a new code for one that no phone began", async () => {
    hub.vaults = [vault({ organization: "old", state: "confirmed", genesis: "g0", mark: "x y 01" }), vault()];
    open();
    expect(await screen.findByRole("heading", { name: "Your vaults" })).toBeVisible();
    expect(screen.getAllByRole("listitem").map(item => item.textContent)).toEqual([expect.stringContaining("oldTestReady"), expect.stringContaining("acmeTestWaits for your iPhone")]);
    press("Get a code for acme");
    expect(await screen.findByRole("heading", { name: "Start acme with your iPhone" })).toBeVisible();
  });

  it("says that a vault without its iPhone can't be recovered, and starts another", async () => {
    hub.vaults = [vault({ state: "confirmed", genesis: "g0", mark: "x y 01" })];
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Open acme" }));
    press(/I lost my iPhone/);
    expect(await screen.findByText(/this vault can't be recovered/)).toBeVisible();
    press("Start a new vault");
    expect(await screen.findByRole("heading", { name: "Name your vault" })).toBeVisible();
  });
});

describe("another device", () => {
  it("copies the link on an iPhone, since no link opens the app yet", async () => {
    be(IPHONE);
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator) as Navigator, { clipboard: { writeText } }));
    open();
    await openCode();
    press("Copy the link for the app");
    expect(await screen.findByText("Copied. Now go to the app.")).toBeVisible();
    expect(writeText).toHaveBeenCalledWith(`${LINK}T1`);
    expect(screen.queryByRole("link", { name: /Open in the app/ })).toBeNull();
    expect(screen.getByText(/isn't in the App Store yet/)).toBeVisible();
  });

  it("says that there is no app for Android, and shows the code for an iPhone", async () => {
    be(ANDROID);
    open();
    await openCode();
    expect(code()).toBeVisible();
    press(/I have no iPhone/);
    expect(await screen.findByText(/There is no app for Android/)).toBeVisible();
  });
});

describe("what can't be reached", () => {
  it("says that it is the hub", async () => {
    hub.answer = () => { throw new TypeError("Failed to fetch"); };
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("The hub can't be reached. Check your connection.");
    hub.answer = () => undefined;
    press("Try again");
    expect(await screen.findByRole("heading", { name: "Name your vault" })).toBeVisible();
  });

  it("says that it is Clerk", async () => {
    let isDown = true;
    render(<AccountPage openDoor={async () => { if (isDown) throw new Error("no"); return fakeDoor(); }} />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Clerk, which signs you in, can't be reached.");
    isDown = false;
    press("Try again");
    expect(await screen.findByRole("heading", { name: "Name your vault" })).toBeVisible();
  });

  it("asks somebody to sign in again whom the hub doesn't know any more", async () => {
    hub.answer = path => (path === "/v1/account/vaults" ? refusal(401, "nobody is signed in: sign in again") : undefined);
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("You're not signed in any more.");
    press("Sign in again");
    expect(await screen.findByRole("button", { name: "sign-up" })).toBeVisible();
  });

  it("says why somebody hasn't finished to sign in", async () => {
    hub.answer = path => (path === "/v1/account/vaults" ? refusal(403, "your sign-in isn't finished") : undefined);
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("Your sign-in isn't finished.");
  });
});

describe("getting the app", () => {
  const FILE = { url: "https://example.com/vault.ipa", version: "0.1.1" };
  const TESTFLIGHT = { testFlight: "https://testflight.apple.com/join/abc" };
  const install = () => screen.queryByRole("img", { name: "Code to install the app" });

  it("has a code to scan before somebody signs up", async () => {
    hub.app = FILE;
    open(fakeDoor(null));
    expect(await screen.findByRole("img", { name: "Code to install the app" })).toBeVisible();
    expect(screen.getByText(/only on iPhones that we registered/)).toBeVisible();
  });

  it("keeps that code closed where there is one to start a vault, so that a camera sees one", async () => {
    hub.app = FILE;
    open();
    await openCode();
    expect(code()).toBeVisible();
    expect(screen.getByRole("button", { name: "I don't have the app yet" })).toHaveAttribute("aria-expanded", "false");
    expect(install()).toBeNull();
    press("I don't have the app yet");
    expect(install()).toBeVisible();
  });

  it("has none if the hub has no app", async () => {
    open(fakeDoor(null));
    expect(await screen.findByText(/isn't in the App Store yet/)).toBeVisible();
    expect(install()).toBeNull();
  });

  it("installs it on an iPhone", async () => {
    hub.app = FILE;
    be(IPHONE);
    render(<AppPage origin="https://hub.example.com" />);
    expect(await screen.findByRole("link", { name: "Install version 0.1.1" })).toHaveAttribute("href", "itms-services://?action=download-manifest&url=https%3A%2F%2Fhub.example.com%2Fapp%2Fmanifest.plist");
    expect(screen.getByText(/Developer Mode/)).toBeVisible();
  });

  it("shows the code on anything else", async () => {
    hub.app = FILE;
    render(<AppPage origin="https://hub.example.com" />);
    expect(await screen.findByRole("img", { name: "Code to install the app" })).toBeVisible();
    expect(screen.queryByRole("link", { name: /Install version/ })).toBeNull();
  });

  it("offers the file to a computer, which can install it over a cable", async () => {
    hub.app = FILE;
    render(<AppPage origin="https://hub.example.com" />);
    expect(await screen.findByRole("link", { name: /Download the \.ipa file/ })).toHaveAttribute("href", FILE.url);
    expect(screen.queryByRole("link", { name: /TestFlight/ })).toBeNull();
  });

  it("offers TestFlight first, which takes any iPhone", async () => {
    hub.app = { ...FILE, ...TESTFLIGHT };
    be(IPHONE);
    render(<AppPage origin="https://hub.example.com" />);
    const testFlight = await screen.findByRole("link", { name: /Install with TestFlight/ });
    expect(testFlight).toHaveAttribute("href", TESTFLIGHT.testFlight);
    expect(testFlight.compareDocumentPosition(screen.getByRole("link", { name: "Install version 0.1.1" }))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("speaks of no registered iPhones where TestFlight is all there is", async () => {
    hub.app = TESTFLIGHT;
    open(fakeDoor(null));
    expect(await screen.findByRole("img", { name: "Code to install the app" })).toBeVisible();
    expect(screen.queryByText(/that we registered/)).toBeNull();
  });

  it("has the way for each computer, and says that Windows has none", async () => {
    render(<AppPage origin="https://hub.example.com" />);
    expect((await screen.findAllByRole("heading", { level: 2 })).map(heading => heading.textContent)).toEqual(["iPhone", "Mac", "Linux", "Windows"]);
    expect(screen.getByRole("link", { name: /Download the Mac app/ })).toHaveAttribute("href", "https://github.com/flanksource/telltale/releases?q=apple-v");
    expect(screen.getAllByText("brew install flanksource/tap/telltale")).toHaveLength(2);
    expect(screen.getByRole("link", { name: /Download an archive/ })).toHaveAttribute("href", expect.stringContaining("/install.md#install-a-release"));
    expect(screen.getByText(/no version for Windows/)).toBeVisible();
  });

  it("is a link away on every page, as are the docs", async () => {
    const links = () => {
      const footer = within(screen.getByRole("contentinfo"));
      expect(footer.getByRole("link", { name: "Install on iPhone, Mac or Linux" })).toHaveAttribute("href", "/app");
      expect(footer.getByRole("link", { name: /Docs/ })).toHaveAttribute("href", expect.stringMatching(/\/docs\/vault\.md$/));
    };
    const { unmount } = open();
    await screen.findByRole("heading", { name: "Name your vault" });
    links();
    unmount();
    render(<StartPage address={`${LINK}TICKET`} />);
    links();
  });

  it("says how to build it if the hub has none", async () => {
    render(<AppPage origin="https://hub.example.com" />);
    expect(await screen.findByRole("link", { name: /build it from its source/ })).toBeVisible();
  });
});

describe("the page that a code opens without the app", () => {
  it("shows what to do, and asks nobody for anything", () => {
    render(<StartPage address={`${LINK}TICKET`} />);
    expect(screen.getByRole("heading", { name: "This code is for the Telltale vault app" })).toBeVisible();
    expect(code()).toBeVisible();
    expect(screen.getByRole("link", { name: /Get the app/ })).toHaveAttribute("href", "/app");
    for (const link of screen.queryAllByRole("link")) expect(link.getAttribute("href")).not.toContain("TICKET");
    expect(hub.asked).toEqual([]);
  });

  it("offers the link to copy on an iPhone", () => {
    be(IPHONE);
    render(<StartPage address={`${LINK}TICKET`} />);
    expect(screen.getByRole("button", { name: "Copy the link for the app" })).toBeVisible();
    expect(code()).toBeNull();
  });

  it("says so if the code is missing", () => {
    render(<StartPage address="https://hub.example.com/start" />);
    expect(screen.getByRole("link", { name: "Go to that page" })).toHaveAttribute("href", "/");
  });
});
