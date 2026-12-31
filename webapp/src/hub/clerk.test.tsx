import { beforeEach, describe, expect, it, vi } from "vitest";
import { openDoor } from "./clerk";

const clerk = vi.hoisted(() => ({
  user: null as unknown,
  session: null as unknown,
  changed: () => {},
  load: vi.fn(async () => {}),
  addListener: vi.fn(),
  mountSignUp: vi.fn(),
  unmountSignUp: vi.fn(),
  mountSignIn: vi.fn(),
  unmountSignIn: vi.fn(),
  mountTaskChooseOrganization: vi.fn(),
  unmountTaskChooseOrganization: vi.fn(),
}));
vi.mock("@clerk/clerk-js", () => ({ Clerk: function Clerk() { return clerk; } }));
vi.mock("@clerk/ui", () => ({ ui: {} }));
vi.mock("@clerk/ui/themes", () => ({ shadcn: {} }));

const ALICE = { id: "user_1", primaryEmailAddress: { emailAddress: "alice@example.com" }, fullName: null };
const pending = { status: "pending", currentTask: { key: "choose-organization" }, getToken: async () => "token" };
const active = { status: "active", getToken: async () => "token" };

beforeEach(() => {
  vi.clearAllMocks();
  Object.assign(clerk, { user: null, session: null });
  clerk.addListener.mockImplementation((changed: () => void) => { clerk.changed = changed; return () => {}; });
});

describe("somebody whom Clerk still asks for an organization", () => {
  it("is signed in only once they have one, so that Clerk's form stays until then", async () => {
    const door = await openDoor("pk_test_x");
    const changed = vi.fn();
    door.watch(changed);
    const at = document.createElement("div");
    door.show("sign-up", at);
    expect(clerk.mountSignUp).toHaveBeenCalledOnce();

    Object.assign(clerk, { user: ALICE, session: pending });
    clerk.changed();
    expect(door.person()).toBeNull();

    clerk.session = active;
    clerk.changed();
    expect(door.person()).toMatchObject({ id: "user_1", name: "alice@example.com" });
    expect(changed).toHaveBeenCalledTimes(2);
  });

  it("gets that step again when they come back", async () => {
    Object.assign(clerk, { user: ALICE, session: pending });
    const door = await openDoor("pk_test_x");
    expect(door.person()).toBeNull();
    const at = document.createElement("div");
    const hide = door.show("sign-up", at);
    expect(clerk.mountTaskChooseOrganization).toHaveBeenCalledWith(at, { redirectUrlComplete: "/" });
    expect(clerk.mountSignUp).not.toHaveBeenCalled();
    hide();
    expect(clerk.unmountTaskChooseOrganization).toHaveBeenCalledWith(at);
  });
});
