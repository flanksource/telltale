import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { agentStub, mutations, renderJvmAt } from "./testAgent";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const AGENT = "java/test";
const EXTENSIONS = `/jvm/${encodeURIComponent(AGENT)}/extensions`;
const stubAgent = agentStub(AGENT);
const status = (allowMutation: boolean) => ({ "jvm.status": { allowMutation, instrumentation: true, patches: [] } });
const greeter = { id: "greeter", version: "1.2.0", digest: "ab".repeat(32), active: 0, status: "active", operations: ["extension.greeter.greet"] };
const busy = { id: "busy", version: "0.1.0", digest: "cd".repeat(32), active: 2, status: "failed", operations: [] };
const listCalls = (calls: { operation: string }[]) => calls.filter(call => call.operation === "jvm.extensions.list");

/** A JAR whose bytes read "JAR", which is "SkFS" in base64. jsdom's File has no arrayBuffer. */
function jar(name = "greeter.jar", size?: number) {
  const file = new File(["JAR"], name, { type: "application/java-archive" });
  Object.defineProperty(file, "arrayBuffer", { value: async () => new TextEncoder().encode("JAR").buffer });
  if (size !== undefined) Object.defineProperty(file, "size", { value: size });
  return file;
}
const choose = (file: File) => fireEvent.change(screen.getByLabelText("Extension JAR"), { target: { files: [file] } });

it("lists the loaded extensions with their status and operations, as a read", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [greeter, busy] });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByText("greeter")).toBeInTheDocument();
  expect(screen.getByText("1.2.0")).toBeInTheDocument();
  expect(screen.getByText("extension.greeter.greet")).toBeInTheDocument();
  expect(screen.getByText("failed")).toBeInTheDocument();
  expect(listCalls(calls)).toEqual([{ operation: "jvm.extensions.list", params: {}, allowMutation: false }]);
  expect(mutations(calls)).toEqual([]);
});

it("says so when no extension is loaded", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [] });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByText("No extensions are loaded.")).toBeInTheDocument();
});

it("names a failed list with its message and retries it", async () => {
  let failing = true;
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": () => failing ? new Response("extension store unreadable", { status: 500 }) : [greeter] });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByText("Extensions unavailable")).toBeInTheDocument();
  expect((await screen.findAllByText(/extension store unreadable/)).length).toBeGreaterThan(0);
  failing = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("greeter")).toBeInTheDocument();
  expect(listCalls(calls)).toHaveLength(2);
});

it("refuses a list that is not an array of extensions instead of guessing", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": { extensions: [] } });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByText("Extensions unavailable")).toBeInTheDocument();
  expect((await screen.findAllByText(/expected an array of extensions/)).length).toBeGreaterThan(0);
});

it("installs a JAR through the dialog only after consent, as base64 with the mutation flag, and refreshes the list", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [], "jvm.extensions.install": { installed: "greeter" } });
  renderJvmAt(EXTENSIONS);
  const open = await screen.findByRole("button", { name: /Install extension/ });
  expect(open).toBeDisabled();
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(open);
  const dialog = await screen.findByRole("dialog", { name: "Install extension" });
  const submit = within(dialog).getByRole("button", { name: "Install extension" });
  expect(submit).toBeDisabled();
  choose(jar());
  expect(within(dialog).getByText("greeter.jar")).toBeInTheDocument();
  fireEvent.click(submit);
  await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.extensions.install", params: { jar: "SkFS" }, allowMutation: true }]));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(listCalls(calls).length).toBeGreaterThan(1));
});

it("shows the agent's refusal inside the dialog and keeps it open", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [], "jvm.extensions.install": () => new Response("extension already installed; use replace: greeter", { status: 500 }) });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(screen.getByRole("button", { name: /Install extension/ }));
  const dialog = await screen.findByRole("dialog", { name: "Install extension" });
  choose(jar());
  fireEvent.click(within(dialog).getByRole("button", { name: "Install extension" }));
  expect(await within(dialog).findByText(/use replace: greeter/)).toBeInTheDocument();
  expect(within(dialog).getAllByRole("alert")).toHaveLength(1);
  expect(screen.getByRole("dialog", { name: "Install extension" })).toBeInTheDocument();
});

it("refreshes the list after a replace the agent refused, since the old extension may already be closed", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [greeter], "jvm.extensions.replace": () => new Response("extension has active calls or scripts: greeter", { status: 500 }) });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Replace greeter" }));
  const dialog = await screen.findByRole("dialog", { name: "Replace greeter" });
  choose(jar());
  const before = listCalls(calls).length;
  fireEvent.click(within(dialog).getByRole("button", { name: "Replace extension" }));
  expect(await within(dialog).findByText(/active calls or scripts/)).toBeInTheDocument();
  await waitFor(() => expect(listCalls(calls).length).toBeGreaterThan(before));
});

it("says what the response shows changed when the JAR declared another loaded extension", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [greeter, busy], "jvm.extensions.replace": { installed: "busy" } });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Replace greeter" }));
  choose(jar());
  fireEvent.click(within(await screen.findByRole("dialog", { name: "Replace greeter" })).getByRole("button", { name: "Replace extension" }));
  const callout = await screen.findByText(/The JAR declared busy, not greeter/);
  expect(callout).toHaveTextContent("it replaced the loaded busy. greeter was not changed.");
});

it("says the JAR was installed as a new extension when the declared id was not loaded", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [greeter], "jvm.extensions.replace": { installed: "fresh" } });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Replace greeter" }));
  choose(jar());
  fireEvent.click(within(await screen.findByRole("dialog", { name: "Replace greeter" })).getByRole("button", { name: "Replace extension" }));
  expect(await screen.findByText(/The JAR declared fresh, not greeter/)).toHaveTextContent("it was installed as a new extension. greeter was not changed.");
});

it("keeps the unload confirmation open with the agent's refusal, and refreshes the list", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [greeter], "jvm.extensions.unload": () => new Response("cleanup failed: greeter", { status: 500 }) });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Unload greeter" }));
  const dialog = await screen.findByRole("dialog", { name: "Unload greeter?" });
  const before = listCalls(calls).length;
  fireEvent.click(within(dialog).getByRole("button", { name: "Unload" }));
  expect(await within(dialog).findByText(/cleanup failed: greeter/)).toBeInTheDocument();
  expect(within(dialog).getAllByRole("alert")).toHaveLength(1);
  await waitFor(() => expect(listCalls(calls).length).toBeGreaterThan(before));
  expect(screen.getByRole("dialog", { name: "Unload greeter?" })).toBeInTheDocument();
});

it("marks the sorted column of the table", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [busy, greeter] });
  renderJvmAt(EXTENSIONS);
  const header = await screen.findByRole("columnheader", { name: /Extension/ });
  expect(header).toHaveAttribute("aria-sort", "ascending");
  expect(screen.getByRole("columnheader", { name: /Version/ })).toHaveAttribute("aria-sort", "none");
});

it("refuses a JAR over 16 MiB before sending it", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [] });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(screen.getByRole("button", { name: /Install extension/ }));
  const dialog = await screen.findByRole("dialog", { name: "Install extension" });
  choose(jar("huge.jar", 16 * 1024 * 1024 + 1));
  expect(within(dialog).getByText("Extension exceeds 16 MiB")).toBeInTheDocument();
  expect(within(dialog).getByRole("button", { name: "Install extension" })).toBeDisabled();
  expect(mutations(calls)).toEqual([]);
});

it("replaces a row's extension with the replace operation, and warns when the JAR declared another id", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [greeter], "jvm.extensions.replace": { installed: "other" } });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Replace greeter" }));
  const dialog = await screen.findByRole("dialog", { name: "Replace greeter" });
  choose(jar());
  fireEvent.click(within(dialog).getByRole("button", { name: "Replace extension" }));
  await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.extensions.replace", params: { jar: "SkFS" }, allowMutation: true }]));
  expect(await screen.findByText("A different extension was installed")).toBeInTheDocument();
});

it("unloads only after the confirmation, and a cancelled confirmation sends nothing", async () => {
  const calls = stubAgent({ ...status(true), "jvm.extensions.list": [greeter], "jvm.extensions.unload": { unloaded: "greeter" } });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Unload greeter" }));
  fireEvent.click(within(await screen.findByRole("dialog", { name: "Unload greeter?" })).getByRole("button", { name: "Cancel" }));
  expect(mutations(calls)).toEqual([]);
  fireEvent.click(screen.getByRole("button", { name: "Unload greeter" }));
  fireEvent.click(within(await screen.findByRole("dialog", { name: "Unload greeter?" })).getByRole("button", { name: "Unload" }));
  await waitFor(() => expect(mutations(calls)).toEqual([{ operation: "jvm.extensions.unload", params: { id: "greeter" }, allowMutation: true }]));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("cannot replace or unload an extension with active calls", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [busy] });
  renderJvmAt(EXTENSIONS);
  fireEvent.click(await screen.findByRole("checkbox", { name: "Allow extension changes" }));
  expect(await screen.findByRole("button", { name: "Replace busy" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Unload busy" })).toBeDisabled();
});

it("offers no consent box and changes nothing when the agent forbids runtime changes", async () => {
  const calls = stubAgent({ ...status(false), "jvm.extensions.list": [greeter] });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByText(/Runtime changes are disabled for this JVM/)).toBeInTheDocument();
  expect(screen.queryByRole("checkbox", { name: "Allow extension changes" })).toBeNull();
  expect(screen.getByRole("button", { name: /Install extension/ })).toBeDisabled();
  expect(await screen.findByRole("button", { name: "Replace greeter" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Unload greeter" })).toBeDisabled();
  expect(mutations(calls)).toEqual([]);
});

it("keeps every change disabled until the operator ticks the consent box", async () => {
  stubAgent({ ...status(true), "jvm.extensions.list": [greeter] });
  renderJvmAt(EXTENSIONS);
  expect(await screen.findByRole("button", { name: "Unload greeter" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Replace greeter" })).toBeDisabled();
  expect(screen.getByRole("button", { name: /Install extension/ })).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "Allow extension changes" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "Unload greeter" })).toBeEnabled());
});
