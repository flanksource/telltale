import { fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { fakeSetup, renderSetup, step } from "./testServer";

beforeAll(async () => {
  await import("./SetupPage");
}, 30000);
afterEach(() => vi.unstubAllGlobals());

// jsdom moves no focus and activates nothing on a key, so these do what a browser does.

const tabOrder = () => [...document.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, [tabindex]")]
  .filter(element => element.tabIndex >= 0 && !element.matches(":disabled") && !element.closest("[hidden]"));

/** Presses Tab until the control has focus, and fails if Tab never reaches it. */
function tabTo(control: HTMLElement) {
  const order = tabOrder();
  expect(order).toContain(control);
  for (let presses = 0; presses <= order.length && document.activeElement !== control; presses++) {
    const at = order.indexOf(document.activeElement as HTMLElement);
    const after = at >= 0 ? order[at + 1] : order.find(element => (document.activeElement?.compareDocumentPosition(element) ?? 0) & Node.DOCUMENT_POSITION_FOLLOWING);
    (after ?? order[0])!.focus();
  }
  expect(control).toHaveFocus();
}

function press(key: "Enter" | " " | "ArrowRight" | "ArrowLeft") {
  const element = document.activeElement as HTMLElement;
  if (!fireEvent.keyDown(element, { key })) return;
  const checkbox = element.matches('input[type="checkbox"]');
  if (element.matches("button, a[href]") && (key === "Enter" || key === " ")) fireEvent.click(element);
  else if (checkbox && key === " ") fireEvent.click(element);
  else if (element.matches("input") && !checkbox && key === "Enter") (element as HTMLInputElement).form!.requestSubmit();
}

const write = (text: string) => fireEvent.change(document.activeElement!, { target: { value: text } });
const field = (label: RegExp) => screen.getByLabelText(label);
const button = (name: string) => screen.getByRole("button", { name });

describe("the access broker wizard by keyboard", () => {
  it("goes from the address to a run without a pointer, with focus on each new step", async () => {
    const fake = fakeSetup({ runs: [{ state: "done", error: "", events: [], result: { ready: true, address: "", next: [], files: [] } }] });
    renderSetup("/setup/access");
    await step("Address of the broker");
    tabTo(field(/^Address/));
    write("https://access.example.com");
    press("Enter");

    expect(await step("How people sign in")).toHaveFocus();
    tabTo(screen.getByRole("radio", { name: "Google" }));
    press("ArrowRight");
    expect(screen.getByRole("radio", { name: "Other OpenID Connect" })).toHaveFocus();
    press("ArrowLeft");
    tabTo(field(/^Client ID/));
    write("1234.apps.googleusercontent.com");
    tabTo(field(/^Client secret/));
    write("s3cret");
    tabTo(field(/Workspace domain/));
    write("example.com");
    press("Enter");

    expect(await step("Administrators")).toHaveFocus();
    tabTo(field(/^Administrators/));
    write("ada@example.com");
    tabTo(button("Next"));
    press("Enter");

    expect(await step("Route")).toHaveFocus();
    tabTo(screen.getByRole("checkbox", { name: /Gateway API/ }));
    press(" ");
    tabTo(field(/Gateway class/));
    write("envoy");
    press("Enter");

    expect(await step("Review and create")).toHaveFocus();
    tabTo(button("Secret telltale-access"));
    press("Enter");
    tabTo(button("Create Secret and AccessBroker"));
    press("Enter");

    expect(await screen.findByRole("heading", { level: 2, name: "The access broker is ready" })).toHaveFocus();
    expect(fake.posted.map(post => post.path)).toEqual(["/api/v1/setup/access/plan", "/api/v1/setup/plans/plan-1/apply"]);
  });
});
