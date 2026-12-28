import { describe, expect, it } from "vitest";
import { matchRoute } from "../routes";
import { PAGE_SECTIONS, pageSections } from "./pages";

const pages = PAGE_SECTIONS.flatMap(section => section.items);

describe("the page catalog", () => {
  it("groups the destinations as the sidebar shows them", () => {
    expect(PAGE_SECTIONS.map(section => [section.label, section.items.map(page => page.to)])).toEqual([
      ["Observe", ["/", "/top", "/otel"]],
      ["Capture", ["/arm", "/definitions"]],
      ["Targets", ["/agents", "/connections"]],
      ["Explore", ["/query", "/storage"]],
    ]);
  });

  it("gives every destination a unique key and path", () => {
    expect(new Set(pages.map(page => page.key)).size).toBe(pages.length);
    expect(new Set(pages.map(page => page.to)).size).toBe(pages.length);
  });

  it.each(["/jvm/92453", "/jvm/92453/threads", "/jvm/java%2Forders/heap"])("marks only Agents as the current page at %s, whose breadcrumb starts there", path => {
    const page = matchRoute(path).page;
    expect(pages.filter(entry => entry.activeOn.includes(page)).map(entry => entry.label)).toEqual(["Agents"]);
  });

  it.each(pages.map(page => [page.label, page.to, page.activeOn] as const))("makes %s the current page at %s", (_, to, activeOn) => {
    expect(activeOn).toContain(matchRoute(to).page);
  });
});

describe("the setup destination", () => {
  it("is listed only when the server says that setup is enabled", () => {
    expect(pageSections(false)).toEqual(PAGE_SECTIONS);
    expect(pageSections(true).map(section => section.label)).toEqual(["Observe", "Capture", "Targets", "Explore", "Set up"]);
    expect(pageSections(true).at(-1)!.items.map(page => [page.to, page.activeOn])).toEqual([["/setup", ["setup"]]]);
  });
});
