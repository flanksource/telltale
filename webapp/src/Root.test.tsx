import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import Root from "./Root";

vi.mock("./App", () => ({ default: () => { throw new Error("the shell broke"); } }));

beforeEach(() => { vi.spyOn(console, "error").mockImplementation(() => {}); });
afterEach(() => vi.restoreAllMocks());

it("shows the shared full-page failure, never a blank document, when the shell itself throws", () => {
  render(<Root />);
  expect(screen.getByRole("heading", { level: 1, name: "Something went wrong" })).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("the shell broke");
});
