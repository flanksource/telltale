import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Keeper, type Entry } from "../src/keep";

// How long the Worker that reads 1Password keeps values, and what it does while 1Password cannot be reached.

const minute = 60_000;
let asked: string[];
let said: Entry[];
let answer: (name: string) => Promise<string>;
let keeper: Keeper;

beforeEach(() => {
  vi.useFakeTimers();
  asked = [];
  said = [];
  answer = async (name) => `${name} ${asked.length}`;
  keeper = new Keeper((name) => (asked.push(name), answer(name)), (entry) => said.push(entry));
});
afterEach(() => vi.useRealTimers());

const down = async () => Promise.reject(new Error("unreachable"));
const missing = async () => Promise.reject(Object.assign(new Error("no such item"), { missing: true }));

it("asks once for five minutes, also for requests that come together", async () => {
  expect(await Promise.all([keeper.read("a"), keeper.read("a"), keeper.read("b")])).toEqual(["a 1", "a 1", "b 2"]);
  vi.advanceTimersByTime(5 * minute - 1);
  expect(await keeper.read("a")).toBe("a 1");
  vi.advanceTimersByTime(1);
  expect(await keeper.read("a")).toBe("a 3");
  expect(asked).toEqual(["a", "b", "a"]);
});

it("uses an old value for up to an hour while asking fails, and says so", async () => {
  await keeper.read("a");
  answer = down;
  vi.advanceTimersByTime(30 * minute);
  expect(await keeper.read("a")).toBe("a 1");
  expect(said).toEqual([{ reference: "a", reason: "unreachable", using: "the value from 30 minutes ago" }]);
  vi.advanceTimersByTime(30 * minute);
  await expect(keeper.read("a")).rejects.toThrow("unreachable");
});

it("does not ask again within 15 seconds of a failure, for any name", async () => {
  answer = down;
  await expect(keeper.read("a")).rejects.toThrow("unreachable");
  answer = async () => "back";
  await expect(keeper.read("b")).rejects.toThrow("not asked again so soon after: unreachable");
  vi.advanceTimersByTime(15_000);
  expect(await keeper.read("b")).toBe("back");
  expect(asked).toEqual(["a", "b"]);
});

it("waits 10 seconds for an answer", async () => {
  answer = () => new Promise(() => {});
  const slow = expect(keeper.read("a")).rejects.toThrow("no answer within 10 seconds");
  await vi.advanceTimersByTimeAsync(10_000);
  await slow;
});

it("does not hold a missing item against the others, or go on using it", async () => {
  await keeper.read("a");
  answer = missing;
  vi.advanceTimersByTime(5 * minute);
  await expect(keeper.read("a")).rejects.toThrow("no such item");
  answer = async () => "there";
  expect(await keeper.read("b")).toBe("there");
});

it("forgets a value once its name is missing, also when asking fails after that", async () => {
  await keeper.read("a");
  answer = missing;
  vi.advanceTimersByTime(5 * minute);
  await expect(keeper.read("a")).rejects.toThrow("no such item");
  answer = down;
  await expect(keeper.read("a")).rejects.toThrow("unreachable");
  expect(said.map(({ using }) => using)).toEqual([undefined, undefined]);
});
