import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { actionBlock, ProcessActionDialogs, ProcessActionMenu, ProcessActionOutcomes, useProcessActions, type ActionTarget } from "./ProcessActions";

afterEach(() => vi.unstubAllGlobals());

// A key as the sampler writes it: the pid, and the second the process started.
const target: ActionTarget = { key: "123@1761386400", pid: 123, name: "worker", command: "worker --task acme" };

function Harness({ process, showRow, onRowClick }: { process: ActionTarget; showRow: boolean; onRowClick: () => void }) {
  const actions = useProcessActions();
  return (
    <>
      <div onClick={onRowClick}>{showRow && <ProcessActionMenu process={process} onChoose={actions.choose} />}</div>
      <ProcessActionDialogs actions={actions} />
      <ProcessActionOutcomes actions={actions} />
    </>
  );
}

function renderActions(process = target, showRow = true) {
  const rowClick = vi.fn();
  const client = new QueryClient();
  const page = (visible: boolean) => (
    <QueryClientProvider client={client}>
      <Harness process={process} showRow={visible} onRowClick={rowClick} />
    </QueryClientProvider>
  );
  const view = render(page(showRow));
  return { rowClick, hideRow: () => view.rerender(page(false)) };
}

const stubAction = (response: Response) => {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
};
const dialog = () => screen.getByRole("dialog");
const choose = (item: string) => {
  fireEvent.click(screen.getByRole("button", { name: "More actions for PID 123" }));
  fireEvent.click(screen.getByRole("menuitem", { name: item }));
};
/** What the page posted: the url, the method, and the body decoded. */
const posted = (fetchMock: ReturnType<typeof stubAction>) => fetchMock.mock.calls.map(([url, init]) => [url, init.method, init.headers, JSON.parse(init.body)]);
const JSON_HEADERS = { "Content-Type": "application/json" };

describe("process actions", () => {
  it("does not terminate until the dialog is confirmed, naming the process it acts on", async () => {
    const fetchMock = stubAction(new Response(null, { status: 204 }));
    renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    expect(dialog()).toHaveTextContent("worker (PID 123)");
    expect(dialog()).toHaveTextContent("worker --task acme");
    expect(fetchMock).not.toHaveBeenCalled();
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(fetchMock).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await screen.findByRole("status");
    expect(screen.getByRole("status")).toHaveTextContent("SIGTERM sent to PID 123.");
    expect(posted(fetchMock)).toEqual([["/api/top/action", "POST", JSON_HEADERS, { key: "123@1761386400", action: "terminate" }]]);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("force kills with SIGKILL from the split button's menu, after a confirmation that says it cannot be caught", async () => {
    const fetchMock = stubAction(new Response(null, { status: 204 }));
    renderActions();
    choose("Force kill");
    expect(dialog()).toHaveTextContent("SIGKILL");
    expect(dialog()).toHaveTextContent("cannot be caught");
    expect(fetchMock).not.toHaveBeenCalled();
    fireEvent.click(within(dialog()).getByRole("button", { name: "Force kill" }));
    expect(await screen.findByRole("status")).toHaveTextContent("SIGKILL sent to PID 123.");
    expect(posted(fetchMock)).toEqual([["/api/top/action", "POST", JSON_HEADERS, { key: "123@1761386400", action: "signal", signal: "SIGKILL" }]]);
  });

  it("sends a confirmed action once, however often the button is pressed", async () => {
    const fetchMock = stubAction(new Response(null, { status: 204 }));
    renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    const confirm = within(dialog()).getByRole("button", { name: "Terminate" });
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await screen.findByRole("status");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  /** An action endpoint that answers only when the test says so. */
  const stubSlowAction = () => {
    let answer!: (response: Response) => void;
    const fetchMock = vi.fn(() => new Promise<Response>(resolve => { answer = resolve; }));
    vi.stubGlobal("fetch", fetchMock);
    return { fetchMock, answer: (response: Response) => act(async () => { answer(response); await Promise.resolve(); }) };
  };

  it.each([["Terminate", "Terminate", "terminate"], ["Force kill", "Force kill", "signal"]])("marks the %s button busy and disabled while the request is out, and a second press does not fire", async (item, button, action) => {
    const { fetchMock, answer } = stubSlowAction();
    renderActions();
    if (item === "Terminate") fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    else choose(item);
    const confirm = within(dialog()).getByRole("button", { name: button });
    expect(confirm).not.toHaveAttribute("aria-busy");
    fireEvent.click(confirm);
    await waitFor(() => expect(confirm).toHaveAttribute("aria-busy", "true"));
    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(posted(fetchMock)[0]![3]).toMatchObject({ action });
    await answer(new Response(null, { status: 204 }));
    await screen.findByRole("status");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("leaves Cancel working while the request is out, and the page still reports what the server then answers", async () => {
    const { fetchMock, answer } = stubSlowAction();
    renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await waitFor(() => expect(within(dialog()).getByRole("button", { name: "Terminate" })).toHaveAttribute("aria-busy", "true"));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByRole("status")).toHaveTextContent("Terminate of worker (PID 123) was sent and has not been answered yet.");
    await answer(new Response(null, { status: 204 }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("SIGTERM sent to PID 123."));
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("reports a refusal that arrives after Cancel as an alert on the page", async () => {
    const { answer } = stubSlowAction();
    renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await waitFor(() => expect(within(dialog()).getByRole("button", { name: "Terminate" })).toHaveAttribute("aria-busy", "true"));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await answer(new Response("process exited or identity changed", { status: 409 }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Terminate failed for worker (PID 123)");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("does not send a second request for a process whose first is still out, even from a reopened dialog", async () => {
    const { fetchMock, answer } = stubSlowAction();
    renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await waitFor(() => expect(within(dialog()).getByRole("button", { name: "Terminate" })).toHaveAttribute("aria-busy", "true"));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    const reopened = within(dialog()).getByRole("button", { name: "Terminate" });
    expect(reopened).toBeDisabled();
    fireEvent.click(reopened);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    await answer(new Response(null, { status: 204 }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("marks the Renice button busy while the request is out and lets Cancel close the modal, the answer still reported on the page", async () => {
    const { fetchMock, answer } = stubSlowAction();
    renderActions();
    choose("Renice…");
    const apply = within(dialog()).getByRole("button", { name: "Renice" });
    fireEvent.click(apply);
    await waitFor(() => expect(apply).toHaveAttribute("aria-busy", "true"));
    expect(apply).toBeDisabled();
    fireEvent.click(apply);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await answer(new Response(null, { status: 204 }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("PID 123 nice set to 10."));
  });

  it("shows the server's refusal as an alert that names the action and process, not as a success", async () => {
    stubAction(new Response("process exited or identity changed", { status: 409 }));
    renderActions();
    choose("Force kill");
    fireEvent.click(within(dialog()).getByRole("button", { name: "Force kill" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Force kill failed for worker (PID 123)");
    expect(alert).toHaveTextContent("SIGKILL 123@1761386400 failed (409): process exited or identity changed");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("keeps an outcome on the page after the process's row is gone", async () => {
    stubAction(new Response(null, { status: 204 }));
    const { hideRow } = renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await screen.findByRole("status");
    hideRow();
    expect(screen.queryByRole("button", { name: "Terminate" })).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("SIGTERM sent to PID 123.");
  });

  it("keeps a refusal on the page after the process's row is gone, until it is dismissed", async () => {
    stubAction(new Response("process exited or identity changed", { status: 409 }));
    const { hideRow } = renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Terminate" }));
    await screen.findByRole("alert");
    hideRow();
    expect(screen.getByRole("alert")).toHaveTextContent("process exited or identity changed");
    fireEvent.click(screen.getByRole("button", { name: "Dismiss Terminate of worker (PID 123)" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("renices within -20 to 19 from the menu and sends the chosen value", async () => {
    const fetchMock = stubAction(new Response(null, { status: 204 }));
    renderActions();
    choose("Renice…");
    const nice = within(dialog()).getByRole("slider", { name: "Nice value" });
    expect([nice.getAttribute("min"), nice.getAttribute("max"), (nice as HTMLInputElement).value]).toEqual(["-20", "19", "10"]);
    fireEvent.change(nice, { target: { value: "15" } });
    expect(fetchMock).not.toHaveBeenCalled();
    fireEvent.click(within(dialog()).getByRole("button", { name: "Renice" }));
    expect(await screen.findByRole("status")).toHaveTextContent("PID 123 nice set to 15.");
    expect(posted(fetchMock)).toEqual([["/api/top/action", "POST", JSON_HEADERS, { key: "123@1761386400", action: "renice", nice: 15 }]]);
  });

  it("shows a renice the server refused as an alert and claims no success", async () => {
    stubAction(new Response("permission denied", { status: 403 }));
    renderActions();
    choose("Renice…");
    fireEvent.click(within(dialog()).getByRole("button", { name: "Renice" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("permission denied");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it.each([
    ["init", { ...target, pid: 1, key: "1@1" }, "Not offered for init"],
    ["a process whose key carries no start time", { ...target, key: "123" }, "start time is unknown"],
  ])("offers nothing to act on %s, and says why in the control's title", (_name, process, reason) => {
    const fetchMock = stubAction(new Response(null, { status: 204 }));
    renderActions(process);
    expect(screen.getByRole("button", { name: "Terminate" })).toBeDisabled();
    expect(screen.getByRole("button", { name: `More actions for PID ${process.pid}` })).toBeDisabled();
    expect(screen.getByTitle(new RegExp(reason))).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("names the reason a bare-pid key cannot be targeted, and nothing for a start-qualified one", () => {
    expect(actionBlock({ ...target, key: "123" })).toContain("refuses to act on it");
    expect(actionBlock(target)).toBeUndefined();
  });

  it("does not pass its clicks on to the table row", () => {
    stubAction(new Response(null, { status: 204 }));
    const { rowClick } = renderActions();
    fireEvent.click(screen.getByRole("button", { name: "Terminate" }));
    fireEvent.click(within(dialog()).getByRole("button", { name: "Cancel" }));
    expect(rowClick).not.toHaveBeenCalled();
  });
});
