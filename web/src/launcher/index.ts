export interface LauncherApp {
  id: string;
  name: string;
  subdomain?: string;
  url: string;
  status?: string;
  icon_url?: string;
  icon?: string;
}

const SCRIPT_ORIGIN = (() => {
  if (typeof document !== "undefined" && document.currentScript instanceof HTMLScriptElement) {
    try {
      return new URL(document.currentScript.src).origin;
    } catch {
      return "";
    }
  }
  return "";
})();

const STYLES = `
:host {
  display: inline-block;
  position: relative;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --ollin-launcher-bg: #ffffff;
  --ollin-launcher-fg: #1c1917;
  --ollin-launcher-muted: #57534e;
  --ollin-launcher-border: #e7e5e4;
  --ollin-launcher-hover-bg: #f5f5f4;
  --ollin-launcher-trigger-bg: transparent;
  --ollin-launcher-trigger-fg: #44403c;
  --ollin-launcher-badge-bg: #f5f5f4;
  --ollin-launcher-badge-fg: #1c1917;
  --ollin-launcher-shadow: 0 12px 32px -4px rgba(0, 0, 0, 0.14), 0 4px 12px -2px rgba(0, 0, 0, 0.08);
  --ollin-launcher-z-index: 1000;
}

:host([theme="light"]) {
  --ollin-launcher-bg: #ffffff;
  --ollin-launcher-fg: #1c1917;
  --ollin-launcher-muted: #57534e;
  --ollin-launcher-border: #e7e5e4;
  --ollin-launcher-hover-bg: #f5f5f4;
  --ollin-launcher-trigger-bg: transparent;
  --ollin-launcher-trigger-fg: #44403c;
  --ollin-launcher-badge-bg: #f5f5f4;
  --ollin-launcher-badge-fg: #1c1917;
}

:host([theme="dark"]) {
  --ollin-launcher-bg: #1c1917;
  --ollin-launcher-fg: #f5f5f4;
  --ollin-launcher-muted: #a8a29e;
  --ollin-launcher-border: #292524;
  --ollin-launcher-hover-bg: #292524;
  --ollin-launcher-trigger-bg: transparent;
  --ollin-launcher-trigger-fg: #d6d3d1;
  --ollin-launcher-badge-bg: #292524;
  --ollin-launcher-badge-fg: #f5f5f4;
  --ollin-launcher-shadow: 0 16px 36px -4px rgba(0, 0, 0, 0.45), 0 4px 12px -2px rgba(0, 0, 0, 0.35);
}

@media (prefers-color-scheme: dark) {
  :host(:not([theme="light"]):not([theme="dark"])),
  :host([theme="auto"]) {
    --ollin-launcher-bg: #1c1917;
    --ollin-launcher-fg: #f5f5f4;
    --ollin-launcher-muted: #a8a29e;
    --ollin-launcher-border: #292524;
    --ollin-launcher-hover-bg: #292524;
    --ollin-launcher-trigger-bg: transparent;
    --ollin-launcher-trigger-fg: #d6d3d1;
    --ollin-launcher-badge-bg: #292524;
    --ollin-launcher-badge-fg: #f5f5f4;
    --ollin-launcher-shadow: 0 16px 36px -4px rgba(0, 0, 0, 0.45), 0 4px 12px -2px rgba(0, 0, 0, 0.35);
  }
}

.wrapper {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.trigger {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: 10px;
  background: var(--ollin-launcher-trigger-bg);
  color: var(--ollin-launcher-trigger-fg);
  cursor: pointer;
  transition: background-color 150ms ease, border-color 150ms ease;
}

.trigger:hover,
.trigger[aria-expanded="true"] {
  background: var(--ollin-launcher-hover-bg);
  border-color: var(--ollin-launcher-border);
}

.trigger:focus-visible {
  outline: 2px solid var(--ollin-launcher-fg);
  outline-offset: 2px;
}

.popover {
  position: absolute;
  z-index: var(--ollin-launcher-z-index);
  width: 280px;
  max-height: min(380px, calc(100vh - 24px));
  overflow-y: auto;
  padding: 12px;
  border-radius: 16px;
  border: 1px solid var(--ollin-launcher-border);
  background: var(--ollin-launcher-bg);
  color: var(--ollin-launcher-fg);
  box-shadow: var(--ollin-launcher-shadow);
  box-sizing: border-box;
}

.popover[hidden] {
  display: none;
}

.popover[data-placement-x="left"] {
  left: 0;
  right: auto;
}

.popover[data-placement-x="right"] {
  right: 0;
  left: auto;
}

.popover[data-placement-y="down"] {
  top: calc(100% + 8px);
  bottom: auto;
}

.popover[data-placement-y="up"] {
  bottom: calc(100% + 8px);
  top: auto;
}

.grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.tile {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 10px 6px;
  border-radius: 12px;
  color: var(--ollin-launcher-fg);
  text-decoration: none;
  text-align: center;
  transition: background-color 150ms ease;
}

.tile:hover {
  background: var(--ollin-launcher-hover-bg);
}

.tile:focus-visible {
  outline: 2px solid var(--ollin-launcher-fg);
  outline-offset: -2px;
}

.icon-box {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  border-radius: 12px;
  background: var(--ollin-launcher-badge-bg);
  color: var(--ollin-launcher-badge-fg);
  overflow: hidden;
  flex-shrink: 0;
}

.icon-box img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.monogram {
  font-size: 16px;
  font-weight: 600;
  line-height: 1;
  text-transform: uppercase;
}

.label {
  width: 100%;
  font-size: 12px;
  font-weight: 500;
  line-height: 1.25;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.status-msg {
  padding: 16px 8px;
  text-align: center;
  font-size: 12px;
  color: var(--ollin-launcher-muted);
}
`;

export class OllinAppLauncherElement extends HTMLElement {
  static get observedAttributes(): string[] {
    return ["theme", "core-url"];
  }

  private root: ShadowRoot;
  private triggerEl: HTMLButtonElement;
  private popoverEl: HTMLDivElement;
  private gridEl: HTMLDivElement;
  private statusEl: HTMLDivElement;
  private isOpen = false;
  private apps: LauncherApp[] = [];
  private loading = false;
  private errorMsg: string | null = null;
  private fetchSeq = 0;

  private readonly handleDocumentPointerDown = (event: Event) => {
    if (!this.isOpen) return;
    if (!event.composedPath().includes(this)) {
      this.close();
    }
  };

  private readonly handleDocumentKeyDown = (event: KeyboardEvent) => {
    if (this.isOpen && event.key === "Escape") {
      this.close();
      this.triggerEl.focus();
    }
  };

  private readonly handleViewportChange = () => {
    if (this.isOpen) {
      this.updatePopoverPlacement();
    }
  };

  constructor() {
    super();
    this.root = this.attachShadow({ mode: "open" });

    const style = document.createElement("style");
    style.textContent = STYLES;

    const wrapper = document.createElement("div");
    wrapper.className = "wrapper";

    this.triggerEl = document.createElement("button");
    this.triggerEl.type = "button";
    this.triggerEl.className = "trigger";
    this.triggerEl.setAttribute("aria-label", "Open App Launcher");
    this.triggerEl.setAttribute("aria-haspopup", "true");
    this.triggerEl.setAttribute("aria-expanded", "false");
    this.triggerEl.appendChild(createNineDotIcon());
    this.triggerEl.addEventListener("click", () => this.toggle());

    this.popoverEl = document.createElement("div");
    this.popoverEl.className = "popover";
    this.popoverEl.setAttribute("data-popover", "");
    this.popoverEl.setAttribute("role", "dialog");
    this.popoverEl.setAttribute("aria-label", "App Launcher");
    this.popoverEl.setAttribute("data-placement-x", "left");
    this.popoverEl.setAttribute("data-placement-y", "down");
    this.popoverEl.hidden = true;

    this.gridEl = document.createElement("div");
    this.gridEl.className = "grid";

    this.statusEl = document.createElement("div");
    this.statusEl.className = "status-msg";
    this.statusEl.hidden = true;

    this.popoverEl.append(this.gridEl, this.statusEl);
    wrapper.append(this.triggerEl, this.popoverEl);
    this.root.append(style, wrapper);
  }

  connectedCallback(): void {
    document.addEventListener("pointerdown", this.handleDocumentPointerDown);
    document.addEventListener("keydown", this.handleDocumentKeyDown);
    window.addEventListener("resize", this.handleViewportChange);
    window.addEventListener("scroll", this.handleViewportChange, true);
    this.renderGrid();
  }

  disconnectedCallback(): void {
    document.removeEventListener("pointerdown", this.handleDocumentPointerDown);
    document.removeEventListener("keydown", this.handleDocumentKeyDown);
    window.removeEventListener("resize", this.handleViewportChange);
    window.removeEventListener("scroll", this.handleViewportChange, true);
  }

  attributeChangedCallback(name: string): void {
    if (name === "core-url" && this.isOpen) {
      void this.fetchApps();
    }
  }

  private getCoreOrigin(): string {
    const attr = this.getAttribute("core-url")?.trim();
    if (attr) {
      return attr.replace(/\/+$/, "");
    }
    if (SCRIPT_ORIGIN) {
      return SCRIPT_ORIGIN;
    }
    return window.location.origin;
  }

  private toggle(): void {
    if (this.isOpen) {
      this.close();
    } else {
      this.open();
    }
  }

  private open(): void {
    this.isOpen = true;
    this.triggerEl.setAttribute("aria-expanded", "true");
    this.popoverEl.hidden = false;
    this.renderGrid();
    this.updatePopoverPlacement();
    void this.fetchApps();
  }

  private close(): void {
    this.isOpen = false;
    this.triggerEl.setAttribute("aria-expanded", "false");
    this.popoverEl.hidden = true;
  }

  private async fetchApps(): Promise<void> {
    const seq = ++this.fetchSeq;
    this.loading = true;
    this.errorMsg = null;
    this.renderGrid();

    try {
      const res = await fetch(`${this.getCoreOrigin()}/api/apps`, {
        credentials: "include",
      });
      if (seq !== this.fetchSeq) return;
      if (!res.ok) {
        this.errorMsg = "Unable to load Apps";
        return;
      }
      const data = (await res.json()) as { apps?: LauncherApp[] };
      if (seq !== this.fetchSeq) return;
      this.apps = Array.isArray(data.apps)
        ? data.apps.filter((app) => !app.status || app.status === "running")
        : [];
    } catch {
      if (seq !== this.fetchSeq) return;
      this.errorMsg = "Unable to load Apps";
    } finally {
      if (seq === this.fetchSeq) {
        this.loading = false;
        this.renderGrid();
        if (this.isOpen) {
          this.updatePopoverPlacement();
        }
      }
    }
  }

  private updatePopoverPlacement(): void {
    const margin = 8;
    const gap = 8;
    const triggerRect = this.triggerEl.getBoundingClientRect();
    const popoverRect = this.popoverEl.getBoundingClientRect();
    const popWidth = popoverRect.width > 0 ? popoverRect.width : 280;
    const popHeight = popoverRect.height > 0 ? popoverRect.height : 260;

    const spaceRight = window.innerWidth - triggerRect.left - margin;
    const spaceLeft = triggerRect.right - margin;
    const alignRight = popWidth > spaceRight && spaceLeft >= spaceRight;

    const spaceBelow = window.innerHeight - triggerRect.bottom - gap - margin;
    const spaceAbove = triggerRect.top - gap - margin;
    const openUp = popHeight > spaceBelow && spaceAbove >= spaceBelow;

    this.popoverEl.setAttribute("data-placement-x", alignRight ? "right" : "left");
    this.popoverEl.setAttribute("data-placement-y", openUp ? "up" : "down");
  }

  private renderGrid(): void {
    this.gridEl.replaceChildren();
    const coreOrigin = this.getCoreOrigin();

    this.gridEl.appendChild(this.createHomeTile(`${coreOrigin}/`));

    for (const app of this.apps) {
      this.gridEl.appendChild(this.createAppTile(app));
    }

    if (this.errorMsg) {
      this.statusEl.textContent = this.errorMsg;
      this.statusEl.hidden = false;
    } else if (this.loading && this.apps.length === 0) {
      this.statusEl.textContent = "Loading Apps...";
      this.statusEl.hidden = false;
    } else {
      this.statusEl.hidden = true;
      this.statusEl.textContent = "";
    }
  }

  private createHomeTile(href: string): HTMLAnchorElement {
    const tile = document.createElement("a");
    tile.className = "tile";
    tile.href = href;
    tile.setAttribute("data-launcher-tile", "home");

    const iconBox = document.createElement("span");
    iconBox.className = "icon-box";
    iconBox.appendChild(createHomeIcon());

    const label = document.createElement("span");
    label.className = "label";
    label.textContent = "Home";

    tile.append(iconBox, label);
    return tile;
  }

  private createAppTile(app: LauncherApp): HTMLAnchorElement {
    const tile = document.createElement("a");
    tile.className = "tile";
    tile.href = app.url;
    tile.setAttribute("data-launcher-tile", app.subdomain || app.id);

    const iconBox = document.createElement("span");
    iconBox.className = "icon-box";

    const iconSrc = (app.icon_url ?? app.icon ?? "").trim();
    if (iconSrc) {
      const img = document.createElement("img");
      img.src = iconSrc;
      img.alt = "";
      img.addEventListener("error", () => {
        iconBox.replaceChildren(createMonogram(app.name));
      });
      iconBox.appendChild(img);
    } else {
      iconBox.appendChild(createMonogram(app.name));
    }

    const label = document.createElement("span");
    label.className = "label";
    label.textContent = app.name;

    tile.append(iconBox, label);
    return tile;
  }
}

function createMonogram(name: string): HTMLSpanElement {
  const badge = document.createElement("span");
  badge.className = "monogram";
  badge.setAttribute("data-monogram", "");
  const trimmed = name.trim();
  badge.textContent = trimmed ? trimmed.charAt(0).toUpperCase() : "?";
  return badge;
}

function createNineDotIcon(): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", "18");
  svg.setAttribute("height", "18");
  svg.setAttribute("viewBox", "0 0 18 18");
  svg.setAttribute("fill", "currentColor");
  svg.setAttribute("aria-hidden", "true");

  const coords = [3, 9, 15];
  for (const y of coords) {
    for (const x of coords) {
      const circle = document.createElementNS(ns, "circle");
      circle.setAttribute("cx", String(x));
      circle.setAttribute("cy", String(y));
      circle.setAttribute("r", "1.5");
      svg.appendChild(circle);
    }
  }
  return svg;
}

function createHomeIcon(): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("width", "20");
  svg.setAttribute("height", "20");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.setAttribute("aria-hidden", "true");

  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z");
  svg.appendChild(path);
  return svg;
}

export function registerOllinAppLauncher(): void {
  if (typeof customElements !== "undefined" && !customElements.get("ollin-app-launcher")) {
    customElements.define("ollin-app-launcher", OllinAppLauncherElement);
  }
}

registerOllinAppLauncher();
