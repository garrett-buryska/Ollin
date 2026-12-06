import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { registerOllinAppLauncher } from "./index";

describe("<ollin-app-launcher> Web Component", () => {
  beforeEach(() => {
    registerOllinAppLauncher();
    document.body.innerHTML = "";
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    document.body.innerHTML = "";
  });

  it("registers custom element with Shadow DOM and renders 9-dot trigger button", () => {
    const el = document.createElement("ollin-app-launcher");
    document.body.appendChild(el);

    expect(customElements.get("ollin-app-launcher")).toBeDefined();
    expect(el.shadowRoot).not.toBeNull();

    const trigger = el.shadowRoot!.querySelector("button[aria-label='Open App Launcher']");
    expect(trigger).not.toBeNull();
    expect(trigger!.getAttribute("aria-expanded")).toBe("false");
  });

  it("fetches GET /api/apps with credentials on open and renders Ollin Core ('Home') plus running Apps", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          apps: [
            {
              id: "app-1",
              name: "Calendar",
              subdomain: "calendar",
              url: "https://calendar.example.com",
              status: "running",
              icon_url: "https://calendar.example.com/icon.svg",
            },
            {
              id: "app-2",
              name: "Whoami",
              subdomain: "whoami",
              url: "https://whoami.example.com",
              status: "running",
            },
          ],
        }),
        { status: 200 },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const el = document.createElement("ollin-app-launcher");
    el.setAttribute("core-url", "https://ollin.example.com");
    document.body.appendChild(el);

    const trigger = el.shadowRoot!.querySelector("button")!;
    trigger.click();

    await vi.waitFor(() => {
      const links = el.shadowRoot!.querySelectorAll("a[data-launcher-tile]");
      expect(links.length).toBe(3);
    });

    expect(fetchMock).toHaveBeenCalledWith("https://ollin.example.com/api/apps", {
      credentials: "include",
    });

    const links = Array.from(el.shadowRoot!.querySelectorAll("a[data-launcher-tile]")) as HTMLAnchorElement[];
    // First tile: Ollin Core ("Home") navigating in the same tab
    expect(links[0].textContent).toContain("Home");
    expect(links[0].getAttribute("href")).toBe("https://ollin.example.com/");
    expect(links[0].getAttribute("target")).toBeNull();

    // Second tile: Calendar with icon image
    expect(links[1].textContent).toContain("Calendar");
    expect(links[1].getAttribute("href")).toBe("https://calendar.example.com");
    expect(links[1].getAttribute("target")).toBeNull();
    const calendarImg = links[1].querySelector("img");
    expect(calendarImg).not.toBeNull();
    expect(calendarImg!.getAttribute("src")).toBe("https://calendar.example.com/icon.svg");

    // Third tile: Whoami without icon renders first-letter monogram badge "W"
    expect(links[2].textContent).toContain("Whoami");
    expect(links[2].getAttribute("href")).toBe("https://whoami.example.com");
    expect(links[2].querySelector("img")).toBeNull();
    const monogram = links[2].querySelector("[data-monogram]");
    expect(monogram).not.toBeNull();
    expect(monogram!.textContent?.trim()).toBe("W");
  });

  it("flips popover placement left/right and up/down to stay within viewport bounds", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ apps: [] }), { status: 200 })),
    );

    Object.defineProperty(window, "innerWidth", { configurable: true, value: 400 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 400 });

    const el = document.createElement("ollin-app-launcher");
    document.body.appendChild(el);

    const trigger = el.shadowRoot!.querySelector("button")!;
    const popover = el.shadowRoot!.querySelector("[data-popover]") as HTMLElement;

    // Mock trigger near bottom-right corner so popover must flip left and up
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue({
      top: 350,
      bottom: 390,
      left: 350,
      right: 390,
      width: 40,
      height: 40,
      x: 350,
      y: 350,
      toJSON: () => ({}),
    });
    vi.spyOn(popover, "getBoundingClientRect").mockReturnValue({
      top: 0,
      bottom: 260,
      left: 0,
      right: 260,
      width: 260,
      height: 260,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });

    trigger.click();

    await vi.waitFor(() => {
      expect(popover.getAttribute("data-placement-x")).toBe("right");
      expect(popover.getAttribute("data-placement-y")).toBe("up");
    });

    // Now move trigger near top-left corner so popover opens down and left-aligned
    trigger.click(); // close
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue({
      top: 10,
      bottom: 50,
      left: 10,
      right: 50,
      width: 40,
      height: 40,
      x: 10,
      y: 10,
      toJSON: () => ({}),
    });

    trigger.click(); // open

    await vi.waitFor(() => {
      expect(popover.getAttribute("data-placement-x")).toBe("left");
      expect(popover.getAttribute("data-placement-y")).toBe("down");
    });
  });

  it("supports theme attribute (auto|light|dark) and closes on Escape", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ apps: [] }), { status: 200 })),
    );

    const el = document.createElement("ollin-app-launcher");
    el.setAttribute("theme", "dark");
    document.body.appendChild(el);

    expect(el.getAttribute("theme")).toBe("dark");
    const styleText = el.shadowRoot!.querySelector("style")?.textContent ?? "";
    expect(styleText).toContain('--ollin-launcher-bg');
    expect(styleText).toContain(':host([theme="dark"])');
    expect(styleText).toContain(':host([theme="light"])');

    const trigger = el.shadowRoot!.querySelector("button")!;
    trigger.click();
    expect(trigger.getAttribute("aria-expanded")).toBe("true");

    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
  });
});
