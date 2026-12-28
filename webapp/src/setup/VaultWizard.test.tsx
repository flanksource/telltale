import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { click, fakeSetup, refusal, renderSetup, setupState, step, type, VAULT_PLAN, type Fake } from "./testServer";

beforeAll(async () => {
  await import("./SetupPage");
}, 30000);
afterEach(() => vi.unstubAllGlobals());

async function toLedger(level: RegExp) {
  await step("Where the vault runs");
  click(level);
  click("Next");
  await step("Organization");
  type(/^Organization/, "acme");
  type(/^Environment/, "test");
  click("Next");
  await step("Administrators");
  type(/^Name/, "alice");
  type(/^signKey/, "MCowBQYDK2VwAyEA-alice");
  click("Next");
  await step("Ledger");
  type(/Ledger's address/, "https://ledger.example.com");
}

async function toReview(level: RegExp) {
  await toLedger(level);
  click("Review");
  await step("Review and create");
}

const plans = (fake: Fake) => fake.posted.filter(post => post.path === "/api/v1/setup/vault/plan").map(post => post.body);

describe("the vault wizard", () => {
  it("compares both levels plainly and chooses neither for the user", async () => {
    fakeSetup({ plan: VAULT_PLAN });
    renderSetup("/setup/vault");
    await step("Where the vault runs");
    const aws = within(screen.getByRole("region", { name: "AWS machine" }));
    expect(aws.getByText("The machine and the release, signed by AWS hardware, and all of its logs.")).toBeInTheDocument();
    expect(aws.getByText("Nobody without a change that observers see.")).toBeInTheDocument();
    const pod = within(screen.getByRole("region", { name: "Pod in a cluster" }));
    expect(pod.getByText("The pod's service account, signed by its cluster. Its image, as the cluster reports it.")).toBeInTheDocument();
    expect(pod.getByText("Whoever administers the cluster, its nodes or its volumes.")).toBeInTheDocument();
    for (const name of ["Use an AWS machine", "Use a pod"]) expect(screen.getByRole("button", { name })).toHaveAttribute("aria-pressed", "false");
    click("Next");
    expect(screen.getByText("Choose where the vault runs.")).toBeInTheDocument();
  });

  it("sends the level with the plan and never asks for a private key", async () => {
    const fake = fakeSetup({ plan: VAULT_PLAN });
    renderSetup("/setup/vault");
    await step("Where the vault runs");
    click("Use a pod");
    click("Next");
    await step("Organization");
    expect(screen.getByText(/can't be changed later/)).toBeInTheDocument();
    type(/^Organization/, "acme");
    type(/^Environment/, "production");
    click("Next");
    await step("Administrators");
    expect(screen.getByText("telltale vault keys")).toBeInTheDocument();
    expect(screen.getByText(/Keys stay on each person's own device/)).toBeInTheDocument();
    expect(screen.queryByLabelText(/private/i)).not.toBeInTheDocument();
    type(/^Name/, "alice");
    type(/^signKey/, "-----BEGIN PRIVATE KEY-----\nabc");
    expect(screen.getByLabelText(/^signKey/)).toHaveValue("");
    expect(screen.getByText(/That was a private key/)).toBeInTheDocument();
    type(/^signKey/, "alice-public");
    click("Add an administrator");
    const second = within(screen.getByRole("group", { name: "Administrator 2" }));
    second.getByLabelText(/^Name/);
    click("Next");
    expect(screen.getByRole("heading", { level: 2, name: "Administrators" })).toBeInTheDocument();
    click("Remove administrator 2");
    type(/have to sign/, "2");
    click("Next");
    expect(screen.getByText("Enter a number from 1 to 1, the number of administrators.")).toBeInTheDocument();
    type(/have to sign/, "1");
    click("Next");
    await step("Ledger");
    type(/Ledger's address/, "https://ledger.example.com");
    click("Review");
    expect(screen.getByText("Choose where the key is that encrypts the seed.")).toBeInTheDocument();
    type(/^Key that encrypts/, "aws-kms");
    click("Review");
    expect(screen.getByText("Name the key, or make one below.")).toBeInTheDocument();
    type(/^Key ID/, " arn:aws:kms:eu-west-1:1:key/k ");
    type(/^Region of the key/, "eu-west-1");
    click("Review");
    await step("Review and create");
    expect(plans(fake)).toEqual([{ level: "kubernetes", organization: "acme", environment: "production", need: 1, administrators: [{ name: "alice", key: "alice-public" }], ledgerUrl: "https://ledger.example.com", seedKey: { in: "aws-kms", keyId: "arn:aws:kms:eu-west-1:1:key/k", region: "eu-west-1" } }]);
    expect(screen.getByRole("button", { name: "Create ConfigMap and Secret" })).toBeInTheDocument();
  });

  it("goes to the administrator that the server refuses", async () => {
    const fake = fakeSetup({ plan: VAULT_PLAN });
    fake.answer = (_, path) => (path === "/api/v1/setup/vault/plan" ? refusal(400, "This is not a signKey.", "administrators[0].key") : undefined);
    renderSetup("/setup/vault");
    await toLedger(/Use a pod/);
    click("Review");
    await step("Administrators");
    expect(screen.getByText("This is not a signKey.")).toBeInTheDocument();
    expect(screen.getByLabelText(/^signKey/)).toHaveFocus();
    expect(screen.getByLabelText(/^Name/)).toHaveValue("alice");
  });

  it.each([
    [/Use a pod/, "kubernetes", "Set vault.pod.enabled to true, then enrol the vault", "telltale vault enrol <member.yaml>"],
    [/Use an AWS machine/, "aws-nitro", "Prepare the AWS account", "telltale vault aws init policy.yaml"],
  ])("plans %s with its level and shows the server's steps for it, and no others", async (choice, level, title, command) => {
    const fake = fakeSetup({
      plan: VAULT_PLAN,
      runs: [{ state: "done", error: "", events: [], result: { address: "", next: [{ title, command }], files: [{ name: "network.yaml", text: "ledgers: []\n" }] } }],
    });
    renderSetup("/setup/vault");
    await toReview(choice);
    expect((plans(fake)[0] as { level: string }).level).toBe(level);
    click("Create ConfigMap and Secret");
    expect(await screen.findByRole("heading", { level: 2, name: "The vault's settings are created" })).toBeInTheDocument();
    expect(screen.getByTestId("path").textContent).toBe("/setup/vault/run-1");
    expect(screen.getByText(title)).toBeInTheDocument();
    expect(screen.getByText(command)).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^Copy: / })).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Copy command" })).not.toBeInTheDocument();
    expect(document.body.textContent).toContain("network.yaml");
  });

  it("goes back to the level when the server refuses it", async () => {
    const fake = fakeSetup({ plan: VAULT_PLAN });
    fake.answer = (_, path) => (path === "/api/v1/setup/vault/plan" ? refusal(400, "A level is aws-nitro or kubernetes.", "level") : undefined);
    renderSetup("/setup/vault");
    await toLedger(/Use a pod/);
    click("Review");
    await step("Where the vault runs");
    expect(screen.getByText("A level is aws-nitro or kubernetes.")).toBeInTheDocument();
  });

  it("shows the command to use in place when the server can't apply", async () => {
    fakeSetup({ plan: VAULT_PLAN, state: setupState({ canApply: false }) });
    renderSetup("/setup/vault");
    await toReview(/Use an AWS machine/);
    expect(screen.queryByRole("button", { name: /^Create/ })).not.toBeInTheDocument();
    expect(screen.getByText(/isn't allowed to create them/)).toBeInTheDocument();
    const commands = within(screen.getByRole("list", { name: "Commands to use in place" }));
    expect(commands.getByText("telltale vault init")).toBeInTheDocument();
  });
});

describe("the key of the ledger's seed", () => {
  const role = "arn:aws:iam::1:role/ledger";
  const KEY_PLAN = { id: "plan-key", steps: ["Make a key", `Let ${role} use it, and nobody else`], warnings: ["It costs money until it is deleted."], manifests: [] };
  const toKey = async () => {
    await toLedger(/Use a pod/);
    type(/^Key that encrypts/, "aws-kms");
    type(/^Region of the key/, "eu-west-1");
    click(/Make a new key/);
    type(/^Who may use it/, `${role}, `);
    click("Show what this makes");
  };

  it("is made only after its plan was shown, and filled in without losing the rest", async () => {
    const fake = fakeSetup({
      plan: KEY_PLAN,
      runs: [{ state: "running", error: "", events: [] }, { state: "done", error: "", events: [], result: { address: "", next: [], files: [], key: { in: "aws-kms", keyId: "arn:made", region: "eu-west-1" } } }],
    });
    renderSetup("/setup/vault");
    await toKey();
    expect(await screen.findByText(`Let ${role} use it, and nobody else`)).toBeInTheDocument();
    expect(screen.getByText("It costs money until it is deleted.")).toBeInTheDocument();
    expect(fake.posted.at(-1)).toEqual({ path: "/api/v1/setup/vault/key/plan", body: { in: "aws-kms", name: "acme/ledger", for: "storage", allow: [role], region: "eu-west-1" } });
    click("Make this key");
    expect(await screen.findByText("The key is ready", {}, { timeout: 4_000 })).toBeInTheDocument();
    expect(screen.getByLabelText(/^Key ID/)).toHaveValue("arn:made");
    expect(screen.getByLabelText(/Ledger's address/)).toHaveValue("https://ledger.example.com");
    expect(screen.getByTestId("path").textContent).toBe("/setup/vault");
  });

  it("gives the command to run when the server may not make it", async () => {
    const fake = fakeSetup({ plan: KEY_PLAN });
    fake.answer = (_, path) => (path === "/api/v1/setup/vault/key/plan" ? refusal(409, "This server can't make the key: AccessDenied") : undefined);
    renderSetup("/setup/vault");
    await toKey();
    expect(await screen.findByRole("alert")).toHaveTextContent("The key was not made");
    expect(screen.getByText(`telltale vault keys --in aws-kms --name acme/ledger --for storage --allow ${role} --region eu-west-1`)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Make this key" })).not.toBeInTheDocument();
  });

  it("shows a refusal of the key on its field", async () => {
    const fake = fakeSetup({ plan: VAULT_PLAN });
    fake.answer = (_, path) => (path === "/api/v1/setup/vault/plan" ? refusal(400, "This server can't use the key: AccessDenied", "seedKey.keyId") : undefined);
    renderSetup("/setup/vault");
    await toLedger(/Use a pod/);
    type(/^Key that encrypts/, "gcp-kms");
    type(/^Key ID/, "projects/p");
    click("Review");
    expect(await screen.findByText("This server can't use the key: AccessDenied")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByLabelText(/^Key ID/)).toHaveFocus());
  });
});

describe("a ledger with no address yet", () => {
  it("is planned with an empty address, as the server allows", async () => {
    const fake = fakeSetup({ plan: VAULT_PLAN });
    renderSetup("/setup/vault");
    await toLedger(/Use a pod/);
    type(/Ledger.s address/, "");
    click("Review");
    await step("Review and create");
    expect(plans(fake).map(body => (body as { ledgerUrl: string }).ledgerUrl)).toEqual([""]);
  });
});
