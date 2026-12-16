import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RulesPanel } from "./RulesPanel";
import { EventsPanel } from "./EventsPanel";
import { events, incident, serveRules, status } from "./testData";
import { errorCardOf } from "../test/errorCard";
import TopPage from "../top/TopPage";

beforeEach(() => { window.history.replaceState(null, "", "/top?topTab=rules"); localStorage.clear(); });
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); });
function mount(children: React.ReactNode) { return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{children}</QueryClientProvider>); }
const eventRequests = () => vi.mocked(fetch).mock.calls.map(([url]) => String(url)).filter(url => url.startsWith("/api/rules/events?"));
function pick(name: string, option: string) {
  fireEvent.click(screen.getByRole("combobox", { name }));
  fireEvent.mouseDown(screen.getByRole("option", { name: option }));
}
function typeValue(name: string, value: string) {
  const input = screen.getByRole("combobox", { name });
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value } });
  fireEvent.keyDown(input, { key: "Enter" });
}
const optionNames = (name: string) => {
  fireEvent.click(screen.getByRole("combobox", { name }));
  return screen.getAllByRole("option").map(option => option.textContent);
};
function openRange(from: string) {
  fireEvent.click(screen.getByRole("button", { name: "Time range filter" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Time range from" }), { target: { value: from } });
}
const applyRange = () => fireEvent.click(screen.getByRole("button", { name: "Apply" }));

describe("resource rule views", () => {
  it("visualizes a configured rule's trigger, escalation steps and live incident state", async () => {
    serveRules();
    mount(<RulesPanel />);
    expect(await screen.findByRole("button", { name: "browser-limit" })).toBeInTheDocument();
    expect(screen.getByText("Observation only")).toBeInTheDocument();
    expect(screen.getAllByText("group.members.size() > 4").length).toBeGreaterThan(0);
    expect(screen.getByText("Escalation steps")).toBeInTheDocument();
    expect(screen.getByText("SIGTERM")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "View events for browser-limit" })).toBeInTheDocument();
    expect(screen.getAllByText("breached").length).toBeGreaterThan(0);
  });
  it("explains disabled monitoring without requesting unavailable config or preview", async () => {
    const fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify({ enabled: false, enforcing: false, incidents: [] }), { status: 200 })));
    vi.stubGlobal("fetch", fetchMock);
    mount(<RulesPanel />);
    expect(await screen.findByText(/Start Telltale with/)).toBeInTheDocument();
    expect(fetchMock.mock.calls).toHaveLength(1);
  });
  it("shows a failed status read with a Retry that reads it again", async () => {
    const fetchMock = vi.fn(() => Promise.resolve(new Response("status unavailable", { status: 503 })));
    vi.stubGlobal("fetch", fetchMock);
    mount(<RulesPanel />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not read the rule status");
    expect(alert).toHaveTextContent(/status unavailable/);
    const reads = fetchMock.mock.calls.length;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(fetchMock.mock.calls.length).toBeGreaterThan(reads));
  });
  it("shows a failed rule configuration read as an alert with its own Retry", async () => {
    serveRules();
    const original = fetch;
    vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => url === "/api/rules" ? Promise.resolve(new Response("config unavailable", { status: 500 })) : original(url, init)));
    mount(<RulesPanel />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not read the rule configuration");
    expect(alert).toHaveTextContent(/config unavailable/);
    const reads = vi.mocked(fetch).mock.calls.filter(([url]) => url === "/api/rules").length;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(vi.mocked(fetch).mock.calls.filter(([url]) => url === "/api/rules").length).toBeGreaterThan(reads));
  });
  it("reports a rule evaluation failure from the status text without a fabricated stack trace", async () => {
    serveRules({ status: { ...status, error: "evaluation exploded" } });
    mount(<RulesPanel />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Rule evaluation failed");
    expect(alert).toHaveTextContent("evaluation exploded");
    expect(within(errorCardOf(alert)).queryByText("Stack trace")).not.toBeInTheDocument();
  });
  it("shows persisted event filters, outcomes and inspectable hook output", async () => {
    serveRules();
    window.history.replaceState(null, "", "/top?topTab=events&rulesRule=browser-limit");
    mount(<EventsPanel />);
    expect(await screen.findByText("observed")).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "incident-1" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Rule" })).toHaveValue("browser-limit");
    fireEvent.click(screen.getByText("observed"));
    expect(await screen.findByText("hook output")).toBeInTheDocument();
    expect(screen.getByText("Standard output")).toBeInTheDocument();
    expect(window.location.search).toContain("rulesEvent=");
    pick("Group", "host");
    expect(window.location.search).toContain("rulesGroup=host");
  });
  it("opens the selected event from the URL and closes it back out of the URL", async () => {
    serveRules();
    const id = "observe:result:incident-1:1:2026-10-27T12:00:15Z";
    window.history.replaceState(null, "", `/top?topTab=events&rulesEvent=${encodeURIComponent(id)}`);
    mount(<EventsPanel />);
    expect(await screen.findByText("hook output")).toBeInTheDocument();
    fireEvent.click(screen.getByText("observed"));
    await waitFor(() => expect(screen.queryByText("hook output")).not.toBeInTheDocument());
    expect(window.location.search).not.toContain("rulesEvent");
  });
  it("opens a rule's events and restores tab selection on browser navigation", async () => {
    serveRules();
    mount(<TopPage />);
    fireEvent.click(await screen.findByRole("button", { name: "View events for browser-limit" }));
    expect(await screen.findByRole("tab", { name: "Events" })).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByText("observed")).toBeInTheDocument();
    expect(window.location.search).toContain("rulesRule=browser-limit");
    act(() => {
      window.history.replaceState(null, "", "/top?topTab=rules");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.getByRole("tab", { name: "Rules" })).toHaveAttribute("aria-selected", "true");
  });
  it("debounces event filters and requests only the final value", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    pick("Group", "host");
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    pick("Incident", "incident-1");
    await act(async () => { await vi.advanceTimersByTimeAsync(249); });
    expect(eventRequests()).toHaveLength(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(10); });
    expect(eventRequests()).toHaveLength(2);
    expect(eventRequests()[1]).toContain("group=host");
    expect(eventRequests()[1]).toContain("incident=incident-1");
  });
  it("sends a relative time range as an absolute RFC 3339 since and keeps that instant in the URL", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    vi.setSystemTime(new Date("2026-10-27T13:00:00Z"));
    fireEvent.click(screen.getByRole("button", { name: "Time range filter" }));
    fireEvent.click(screen.getByRole("button", { name: "now-1h" }));
    expect(window.location.search).toContain("rulesSince=2026-10-27T12%3A00%3A00.000Z");
    await waitFor(() => expect(eventRequests().some(url => url.includes("since=2026-10-27T12%3A00%3A00.000Z"))).toBe(true));
  });
  it.each([
    ["an offset with spaces", "now - 1h", "2026-10-27T12:00:00.000Z"],
    ["a capitalised Now", "Now", "2026-10-27T13:00:00.000Z"],
    ["a quarter offset", "now-1q", "2026-07-27T13:00:00.000Z"],
    ["a rounded week", "now/w", "2026-10-26T00:00:00.000Z"],
  ])("accepts %s as the start and requests its absolute instant", async (_name, start, instant) => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    vi.setSystemTime(new Date("2026-10-27T13:00:00Z"));
    openRange(start);
    applyRange();
    expect(screen.queryByText("Time range not applied")).not.toBeInTheDocument();
    expect(window.location.search).toContain(`rulesSince=${encodeURIComponent(instant)}`);
    await waitFor(() => expect(eventRequests().some(url => url.includes(`since=${encodeURIComponent(instant)}`))).toBe(true));
  });
  it("requests the instant in the URL verbatim after a reload instead of resolving it again", async () => {
    serveRules();
    window.history.replaceState(null, "", "/top?topTab=events&rulesSince=2026-10-27T11%3A00%3A00.000Z");
    vi.setSystemTime(new Date("2026-11-30T09:00:00Z"));
    mount(<EventsPanel />);
    await waitFor(() => expect(eventRequests().some(url => url.includes("since=2026-10-27T11%3A00%3A00.000Z"))).toBe(true));
    expect(window.location.search).toContain("rulesSince=2026-10-27T11%3A00%3A00.000Z");
  });
  it("offers only a start because the events API has no upper bound", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    fireEvent.click(screen.getByRole("button", { name: "Time range filter" }));
    expect(screen.getByRole("textbox", { name: "Time range from" })).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Time range to" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Time range to time")).not.toBeInTheDocument();
  });
  it("explains a start it cannot read and keeps the filters unchanged", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    openRange("yesterday");
    applyRange();
    expect(await screen.findByText(/Could not read the start time "yesterday"/)).toBeInTheDocument();
    expect(window.location.search).not.toContain("rulesSince");
  });
  it.each([
    ["another filter is edited", async () => { typeValue("Group", "host"); }],
    ["the browser navigates back", async () => { act(() => { window.history.replaceState(null, "", "/top?topTab=events&rulesRule=browser-limit"); window.dispatchEvent(new PopStateEvent("popstate")); }); }],
    ["the filters are cleared", async () => { fireEvent.click(screen.getByRole("button", { name: "Clear filters" })); }],
  ])("drops the range warning once %s", async (_name, change) => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    openRange("yesterday");
    applyRange();
    expect(await screen.findByText("Time range not applied")).toBeInTheDocument();
    await change();
    await waitFor(() => expect(screen.queryByText("Time range not applied")).not.toBeInTheDocument());
  });
  it("keeps the range warning while the same filters stay in force", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    openRange("yesterday");
    applyRange();
    expect(await screen.findByText("Time range not applied")).toBeInTheDocument();
    fireEvent.click(screen.getByText("observed"));
    await screen.findByText("hook output");
    expect(screen.getByText("Time range not applied")).toBeInTheDocument();
  });
  it("applies a Rule typed freely when it is no longer in the configuration", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    typeValue("Rule", "removed-rule");
    expect(window.location.search).toContain("rulesRule=removed-rule");
    await waitFor(() => expect(eventRequests().some(url => url.includes("rule=removed-rule"))).toBe(true));
  });
  it("applies a Group typed freely when it is not among the suggestions", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    typeValue("Group", "build-agent");
    expect(window.location.search).toContain("rulesGroup=build-agent");
    await waitFor(() => expect(eventRequests().some(url => url.includes("group=build-agent"))).toBe(true));
  });
  it("applies an Incident typed freely when it is not among the suggestions", async () => {
    serveRules();
    mount(<EventsPanel />);
    await screen.findByText("observed");
    typeValue("Incident", "incident-from-last-week");
    expect(window.location.search).toContain("rulesIncident=incident-from-last-week");
    await waitFor(() => expect(eventRequests().some(url => url.includes("incident=incident-from-last-week"))).toBe(true));
  });
  it("shows and requests a Group and Incident from the URL that are not among the suggestions", async () => {
    serveRules();
    window.history.replaceState(null, "", "/top?topTab=events&rulesGroup=build-agent&rulesIncident=incident-from-last-week");
    mount(<EventsPanel />);
    expect(await screen.findByRole("combobox", { name: "Group" })).toHaveValue("build-agent");
    expect(screen.getByRole("combobox", { name: "Incident" })).toHaveValue("incident-from-last-week");
    await waitFor(() => expect(eventRequests().some(url => url.includes("group=build-agent") && url.includes("incident=incident-from-last-week"))).toBe(true));
  });
  it("suggests each group once from the open incidents and the loaded events", async () => {
    const other = { ...incident, id: "incident-2", group: "ci-runner" };
    serveRules({ events: [...events, { ...events[0]!, at: "2026-10-27T12:00:20Z", incident: other }] });
    mount(<EventsPanel />);
    await screen.findAllByText("observed");
    expect(optionNames("Group")).toEqual(["ci-runner", "host"]);
  });
  it("clears every event filter, including the time range, from the URL", async () => {
    serveRules();
    window.history.replaceState(null, "", "/top?topTab=events&rulesRule=browser-limit&rulesSince=2026-10-27T12%3A00%3A00.000Z&rulesLimit=500");
    mount(<EventsPanel />);
    await screen.findByText("observed");
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(window.location.search).toBe("?topTab=events");
  });
  it("keeps the filter bar and an empty message when no events match", async () => {
    serveRules({ events: [] });
    mount(<EventsPanel />);
    expect(await screen.findByText("No events match these filters.")).toBeInTheDocument();
    for (const name of ["Rule", "Group", "Incident", "Limit"]) expect(screen.getByRole("combobox", { name })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Time range filter" })).toBeInTheDocument();
  });
  it("explains a selected event that is outside the loaded history", async () => {
    serveRules();
    window.history.replaceState(null, "", "/top?topTab=events&rulesEvent=missing");
    mount(<EventsPanel />);
    expect(await screen.findByText(/outside the loaded history/)).toBeInTheDocument();
  });
  it("keeps event filters available and shows a failed request with a Retry", async () => {
    serveRules();
    const original = fetch;
    vi.stubGlobal("fetch", vi.fn((url: string, init?: RequestInit) => url.startsWith("/api/rules/events?") ? Promise.resolve(new Response("history unavailable", { status: 500 })) : original(url, init)));
    mount(<EventsPanel />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not read the rule events");
    expect(alert).toHaveTextContent(/history unavailable/);
    expect(screen.getByRole("combobox", { name: "Group" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Clear filters" })).toBeInTheDocument();
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(eventRequests().length).toBeGreaterThan(1));
  });
  it("reports a failed hook from its text without a fabricated stack trace", async () => {
    serveRules({ events: [{ ...events[0]!, result: { status: "failed", error: "hook exploded" } }] });
    mount(<EventsPanel />);
    fireEvent.click(await screen.findByText("failed"));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Hook failed");
    expect(alert).toHaveTextContent("hook exploded");
    expect(within(errorCardOf(alert)).queryByText("Stack trace")).not.toBeInTheDocument();
  });
  it("adds a streamed event to the table without reading the history again", async () => {
    serveRules();
    const streams: Array<{ url: string; source: EventTarget }> = [];
    vi.stubGlobal("EventSource", class extends EventTarget {
      constructor(url: string) { super(); streams.push({ url, source: this }); }
      close() {}
    });
    mount(<EventsPanel />);
    await screen.findByText("observed");
    await waitFor(() => expect(streams.some(stream => stream.url.startsWith("/api/rules/events?"))).toBe(true));
    const { source } = streams.find(stream => stream.url.startsWith("/api/rules/events?"))!;
    const send = (update: unknown) => act(() => { source.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(update) })); });
    send({ events, reset: true });
    send({ events: [{ ...events[0]!, at: "2026-10-27T12:00:30Z", result: { status: "streamed", stdout: "late output" } }] });
    expect(await screen.findByText("streamed")).toBeInTheDocument();
    expect(within(screen.getAllByRole("row")[1]!).getByText("streamed")).toBeInTheDocument();
    expect(screen.getByText("observed")).toBeInTheDocument();
    expect(eventRequests()).toHaveLength(1);
  });
});
