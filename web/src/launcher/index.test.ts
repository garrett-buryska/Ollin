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

  it("fetches GET /api/apps with credentials on open and renders Ollin Core plus running Apps", async () => {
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
    // First tile: Ollin Core navigating in the same tab
    expect(links[0].textContent).toContain("Ollin Core");
    expect(links[0].getAttribute("href")).toBe("https://ollin.example.com/");
    expect(links[0].getAttribute("target")).toBeNull();
    expect(links[0].querySelector("svg")?.getAttribute("viewBox")).toBe("0 0 64 64");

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

  it("allows dragging floating launcher, clamps to viewport, and persists position per-App in localStorage", () => {
    const storage = createMemoryStorage();
    vi.stubGlobal("localStorage", storage);
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 800 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 600 });

    const el = document.createElement("ollin-app-launcher") as HTMLElement;
    el.setAttribute("floating", "");
    document.body.appendChild(el);

    const trigger = el.shadowRoot!.querySelector("button")!;
    const startLeft = Number.parseFloat(el.style.left);
    const startTop = Number.parseFloat(el.style.top);
    expect(startLeft).toBeGreaterThan(0);
    expect(startTop).toBeGreaterThan(0);

    // Drag by (-300, -250)
    trigger.dispatchEvent(pointerEvt("pointerdown", 750, 550));
    window.dispatchEvent(pointerEvt("pointermove", 450, 300));
    window.dispatchEvent(pointerEvt("pointerup", 450, 300));
    trigger.click(); // browser emits click after pointerup; drag must suppress toggle

    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(Number.parseFloat(el.style.left)).toBe(startLeft - 300);
    expect(Number.parseFloat(el.style.top)).toBe(startTop - 250);

    const storageKey = `ollin-launcher-pos:${window.location.origin}`;
    const saved = JSON.parse(storage.getItem(storageKey) || "{}");
    expect(saved).toEqual({ x: startLeft - 300, y: startTop - 250 });

    // Drag past top-left edge: must clamp to viewport margin (8px)
    trigger.dispatchEvent(pointerEvt("pointerdown", 450, 300));
    window.dispatchEvent(pointerEvt("pointermove", -500, -500));
    window.dispatchEvent(pointerEvt("pointerup", -500, -500));
    expect(Number.parseFloat(el.style.left)).toBe(8);
    expect(Number.parseFloat(el.style.top)).toBe(8);

    // Re-mounting restores persisted position
    el.remove();
    const el2 = document.createElement("ollin-app-launcher") as HTMLElement;
    el2.setAttribute("floating", "");
    document.body.appendChild(el2);
    expect(Number.parseFloat(el2.style.left)).toBe(8);
    expect(Number.parseFloat(el2.style.top)).toBe(8);
  });

  it("opens popover when pointer movement is below drag threshold in floating mode", () => {
    vi.stubGlobal("localStorage", createMemoryStorage());
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ apps: [] }), { status: 200 })),
    );
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 800 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 600 });

    const el = document.createElement("ollin-app-launcher") as HTMLElement;
    el.setAttribute("floating", "");
    document.body.appendChild(el);

    const trigger = el.shadowRoot!.querySelector("button")!;
    trigger.dispatchEvent(pointerEvt("pointerdown", 750, 550));
    window.dispatchEvent(pointerEvt("pointermove", 752, 551));
    window.dispatchEvent(pointerEvt("pointerup", 752, 551));
    trigger.click();

    expect(trigger.getAttribute("aria-expanded")).toBe("true");
  });

  it("does not swallow the next click after pointercancel", () => {
    vi.stubGlobal("localStorage", createMemoryStorage());
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ apps: [] }), { status: 200 })),
    );
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 800 });
    Object.defineProperty(window, "innerHeight", { configurable: true, value: 600 });

    const el = document.createElement("ollin-app-launcher") as HTMLElement;
    el.setAttribute("floating", "");
    document.body.appendChild(el);

    const trigger = el.shadowRoot!.querySelector("button")!;
    trigger.dispatchEvent(pointerEvt("pointerdown", 750, 550));
    window.dispatchEvent(pointerEvt("pointermove", 700, 500));
    window.dispatchEvent(pointerEvt("pointercancel", 700, 500));

    trigger.click();
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
  });
});

function createMemoryStorage(): Storage {
  const store = new Map<string, string>();
  return {
    get length() {
      return store.size;
    },
    clear() {
      store.clear();
    },
    getItem(key: string) {
      return store.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null;
    },
    removeItem(key: string) {
      store.delete(key);
    },
    setItem(key: string, value: string) {
      store.set(key, value);
    },
  };
}

function pointerEvt(type: string, clientX: number, clientY: number): Event {
  return Object.assign(new Event(type, { bubbles: true, cancelable: true }), {
    clientX,
    clientY,
    pointerId: 1,
  });
}
