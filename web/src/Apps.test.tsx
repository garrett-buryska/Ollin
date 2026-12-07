import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App";

describe("Apps Admin & Member Launcher", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("does not render a raw OCI App attach form and only exposes Catalog and Manifest installs", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps" || url === "/api/admin/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/catalog") {
        return new Response(JSON.stringify({ entries: [] }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    await screen.findByRole("heading", { name: /official catalog/i });
    expect(screen.getByRole("heading", { name: /install from app manifest/i })).toBeInTheDocument();
    expect(screen.queryByText(/attach raw oci app/i)).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/oci image/i)).not.toBeInTheDocument();
  });

  it("shows running Apps in the Member Launcher and hides Admin Apps tab for non-admin Members", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-2", username: "alice", role: "member" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps") {
        return new Response(
          JSON.stringify({
            apps: [
              {
                id: "app-1",
                slug: "notes",
                subdomain: "notes",
                name: "Household Notes",
                status: "running",
                url: "https://notes.example.com",
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);

    const link = await screen.findByRole("link", { name: /household notes/i });
    expect(link).toHaveAttribute("href", "https://notes.example.com");
    expect(screen.queryByRole("button", { name: /^apps$/i })).not.toBeInTheDocument();
  });

  it("allows an Admin to detach an installed App with deleting app data", async () => {
    const notesApp = {
      id: "app-notes",
      slug: "notes",
      subdomain: "notes",
      name: "Notes",
      image: "ollin/notes:latest",
      source_type: "manifest",
      host_port: 8081,
      container_port: 3000,
      database_name: "ollin_app_notes",
      auth_mode: "proxy_only",
      status: "running",
      url: "https://notes.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [notesApp] }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-notes" && init?.method === "DELETE") {
        return new Response(JSON.stringify({ detached: true }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    await waitFor(() => {
      expect(screen.getByText("Notes")).toBeInTheDocument();
    });
    expect(screen.getByText(/ollin_app_notes/i)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^detach$/i }));
    const deleteDataCheckbox = screen.getByLabelText(/also delete all app data/i);
    expect(deleteDataCheckbox).not.toBeChecked();
    await user.click(deleteDataCheckbox);
    await user.click(screen.getByRole("button", { name: /confirm detach/i }));

    await waitFor(() => {
      expect(screen.queryByText("Notes")).not.toBeInTheDocument();
    });

    const deleteCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps/app-notes" && init?.method === "DELETE",
    );
    expect(deleteCall).toBeDefined();
    expect(JSON.parse(String(deleteCall?.[1]?.body))).toEqual({ delete_data: true });
  });

  it("allows an Admin to start, stop, restart, update, edit env, inspect logs/status, and reconcile routes", async () => {
    const runningApp = {
      id: "app-1",
      slug: "whoami",
      subdomain: "whoami",
      name: "Whoami",
      image: "traefik/whoami:latest",
      source_type: "oci",
      host_port: 8081,
      container_port: 80,
      auth_mode: "proxy_only",
      env_config: { FOO: "bar" },
      status: "running",
      url: "https://whoami.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({ member: { id: "m-1", username: "admin", role: "admin" }, status: "authenticated" }),
          { status: 200 },
        );
      }
      if (url === "/api/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [runningApp] }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-1/stop" && init?.method === "POST") {
        return new Response(JSON.stringify({ app: { ...runningApp, status: "stopped" } }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-1/start" && init?.method === "POST") {
        return new Response(JSON.stringify({ app: { ...runningApp, status: "running" } }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-1/restart" && init?.method === "POST") {
        return new Response(JSON.stringify({ app: { ...runningApp, status: "running" } }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-1/update" && init?.method === "POST") {
        return new Response(
          JSON.stringify({ app: { ...runningApp, status: "running", previous_image: "traefik/whoami@sha256:old" } }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/app-1/rollback" && init?.method === "POST") {
        return new Response(
          JSON.stringify({ app: { ...runningApp, status: "running", previous_image: "" } }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/app-1/env" && init?.method === "PUT") {
        return new Response(
          JSON.stringify({ app: { ...runningApp, env_config: { FOO: "baz" } } }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/app-1/status") {
        return new Response(
          JSON.stringify({ app: runningApp, status: { state: "running", running: true, exit_code: 0 } }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/app-1/logs?tail=200") {
        return new Response(JSON.stringify({ logs: "whoami listening on :80\n" }), { status: 200 });
      }
      if (url === "/api/admin/apps/reconcile" && init?.method === "POST") {
        return new Response(JSON.stringify({ reconciled: true }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    expect(await screen.findByText("Whoami")).toBeInTheDocument();

    // Stop -> Start -> Restart -> Update
    await user.click(screen.getByRole("button", { name: /^stop$/i }));
    expect(await screen.findByText("stopped")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^start$/i }));
    expect(await screen.findByText("running")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^restart$/i }));
    expect(screen.queryByRole("button", { name: /^rollback$/i })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^update$/i }));
    expect(await screen.findByRole("button", { name: /^rollback$/i })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^rollback$/i }));
    expect(screen.queryByRole("button", { name: /^rollback$/i })).not.toBeInTheDocument();

    // Edit Env
    await user.click(screen.getByRole("button", { name: /^env$/i }));
    const envInput = screen.getByLabelText(/edit environment variables/i);
    await user.clear(envInput);
    await user.type(envInput, "FOO=baz");
    await user.click(screen.getByRole("button", { name: /save env/i }));

    const envCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps/app-1/env" && init?.method === "PUT",
    );
    expect(envCall).toBeDefined();
    expect(JSON.parse(String(envCall?.[1]?.body))).toEqual({ env: { FOO: "baz" } });

    // Inspect status & logs
    await user.click(screen.getByRole("button", { name: /^logs$/i }));
    expect(await screen.findByText(/whoami listening on :80/i)).toBeInTheDocument();

    // Reconcile routes
    await user.click(screen.getByRole("button", { name: /reconcile routes/i }));
    expect(await screen.findByText(/routes reconciled/i)).toBeInTheDocument();
  });

  it("allows browsing the Catalog, previewing an ollin-app.json manifest with dynamic env & subdomain, and installing", async () => {
    const installedNotes = {
      id: "app-notes",
      slug: "notes",
      subdomain: "my-notes",
      name: "Ollin Notes",
      version: "1.0.0",
      image: "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
      source_type: "catalog",
      host_port: 8082,
      container_port: 3000,
      database_name: "ollin_app_my-notes",
      auth_mode: "headers",
      status: "running",
      url: "https://my-notes.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/catalog") {
        return new Response(
          JSON.stringify({
            entries: [
              {
                slug: "notes",
                name: "Ollin Notes",
                description: "Household Markdown notes",
                version: "1.0.0",
                manifest_url: "https://github.com/garrett-buryska/ollin-notes",
                category: "Productivity",
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/manifest/preview" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            resolved_url: "https://raw.githubusercontent.com/garrett-buryska/ollin-notes/main/ollin-app.json",
            manifest: {
              slug: "notes",
              name: "Ollin Notes",
              description: "Household Markdown notes",
              version: "1.0.0",
              image: "ghcr.io/garrett-buryska/ollin-notes:1.0.0",
              port: 3000,
              healthcheck: "/healthz",
              database: "postgres",
              auth_mode: "headers",
              volumes: ["notes-data:/data"],
              env: {
                NOTES_TITLE: { description: "Display title", default: "Family Notes" },
                NOTES_SECRET: { description: "Signing secret", required: true, secret: true },
              },
            },
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps" && init?.method === "POST") {
        return new Response(JSON.stringify({ app: installedNotes }), { status: 201 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));

    expect(await screen.findByText("Ollin Notes")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /configure & install/i }));

    const subdomainInput = await screen.findByLabelText(/manifest subdomain/i);
    expect(subdomainInput).toHaveValue("notes");
    await user.clear(subdomainInput);
    await user.type(subdomainInput, "my-notes");

    const titleInput = screen.getByLabelText(/NOTES_TITLE/i);
    expect(titleInput).toHaveValue("Family Notes");

    const secretInput = screen.getByLabelText(/NOTES_SECRET/i);
    expect(secretInput).toHaveAttribute("type", "password");
    await user.type(secretInput, "secret123");

    await user.click(screen.getByRole("button", { name: /install app/i }));

    await waitFor(() => {
      expect(screen.getByText(/my-notes\.example\.com/i)).toBeInTheDocument();
    });

    const postCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps" && init?.method === "POST",
    );
    expect(postCall).toBeDefined();
    expect(JSON.parse(String(postCall?.[1]?.body))).toEqual({
      manifest_url: "https://raw.githubusercontent.com/garrett-buryska/ollin-notes/main/ollin-app.json",
      source_type: "catalog",
      subdomain: "my-notes",
      env: {
        NOTES_TITLE: "Family Notes",
        NOTES_SECRET: "secret123",
      },
    });
  });

  it("allows an Admin to trigger Update All and displays the per-App partial-failure summary", async () => {
    const appNotes = {
      id: "app-notes",
      slug: "notes",
      subdomain: "notes",
      name: "Notes",
      image: "ollin/notes:latest",
      source_type: "oci",
      host_port: 8081,
      container_port: 3000,
      auth_mode: "proxy_only",
      status: "running",
      url: "https://notes.example.com",
    };
    const appBroken = {
      id: "app-broken",
      slug: "broken",
      subdomain: "broken",
      name: "Broken",
      image: "ollin/broken:latest",
      source_type: "oci",
      host_port: 8082,
      container_port: 4000,
      auth_mode: "proxy_only",
      status: "running",
      url: "https://broken.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({ member: { id: "m-1", username: "admin", role: "admin" }, status: "authenticated" }),
          { status: 200 },
        );
      }
      if (url === "/api/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/catalog") {
        return new Response(JSON.stringify({ catalog: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [appNotes, appBroken] }), { status: 200 });
      }
      if (url === "/api/admin/apps/update-all" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            succeeded: [
              {
                app_id: "app-notes",
                slug: "notes",
                name: "Notes",
                subdomain: "notes",
                image: "ollin/notes:latest",
                status: "succeeded",
              },
            ],
            failed: [
              {
                app_id: "app-broken",
                slug: "broken",
                name: "Broken",
                subdomain: "broken",
                image: "ollin/broken:latest",
                status: "failed",
                error: "registry unavailable",
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    await screen.findByText("Notes");

    await user.click(screen.getByRole("button", { name: /update all/i }));

    await waitFor(() => {
      expect(screen.getByText(/registry unavailable/i)).toBeInTheDocument();
    });
    expect(screen.getByText(/1 succeeded, 1 failed/i)).toBeInTheDocument();

    const updateAllCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps/update-all" && init?.method === "POST",
    );
    expect(updateAllCall).toBeDefined();
  });

  it("allows an Admin to edit and clear an attached App's icon", async () => {
    const rawApp = {
      id: "app-oci-1",
      slug: "whoami",
      subdomain: "whoami",
      name: "Whoami",
      image: "traefik/whoami:latest",
      source_type: "oci",
      host_port: 8081,
      container_port: 80,
      auth_mode: "proxy_only",
      status: "running",
      url: "https://whoami.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps" || url === "/api/admin/catalog") {
        return new Response(JSON.stringify({ apps: [], entries: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [rawApp] }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-oci-1/icon" && init?.method === "PUT") {
        return new Response(
          JSON.stringify({
            app: {
              ...rawApp,
              icon: "/custom.svg",
              icon_url: "https://whoami.example.com/custom.svg",
            },
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/apps/app-oci-1/icon" && init?.method === "DELETE") {
        return new Response(JSON.stringify({ app: rawApp }), { status: 200 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    await screen.findByText("Whoami");

    await user.click(screen.getByRole("button", { name: /^icon$/i }));

    const pathInput = screen.getByLabelText(/icon path or url/i, {
      selector: "#edit-icon-app-oci-1",
    });
    await user.type(pathInput, "/custom.svg");
    await user.click(screen.getByRole("button", { name: /save icon/i }));

    await waitFor(() => {
      const putCall = fetchMock.mock.calls.find(
        ([url, init]) => url === "/api/admin/apps/app-oci-1/icon" && init?.method === "PUT",
      );
      expect(putCall).toBeDefined();
      expect(JSON.parse(String(putCall?.[1]?.body))).toEqual({ icon: "/custom.svg" });
    });

    await user.click(screen.getByRole("button", { name: /^icon$/i }));
    await user.click(screen.getByRole("button", { name: /clear icon/i }));

    await waitFor(() => {
      const delCall = fetchMock.mock.calls.find(
        ([url, init]) => url === "/api/admin/apps/app-oci-1/icon" && init?.method === "DELETE",
      );
      expect(delCall).toBeDefined();
    });

    // Edit with an uploaded file
    await user.click(screen.getByRole("button", { name: /^icon$/i }));
    const editFileInput = screen.getByLabelText(/upload custom icon/i, {
      selector: "#edit-icon-file-app-oci-1",
    }) as HTMLInputElement;
    await user.upload(editFileInput, new File(["pngbytes"], "updated.png", { type: "image/png" }));
    await user.click(screen.getByRole("button", { name: /save icon/i }));

    await waitFor(() => {
      const uploadCall = fetchMock.mock.calls.find(
        ([url, init]) =>
          url === "/api/admin/apps/app-oci-1/icon" &&
          init?.method === "PUT" &&
          init.body instanceof FormData,
      );
      expect(uploadCall).toBeDefined();
    });
  });

  it("allows an Admin to toggle inject_launcher on an attached App", async () => {
    const appRecord = {
      id: "app-1",
      slug: "whoami",
      subdomain: "whoami",
      name: "Whoami",
      image: "traefik/whoami:latest",
      source_type: "oci",
      host_port: 8081,
      container_port: 80,
      auth_mode: "proxy_only",
      inject_launcher: true,
      status: "running",
      url: "https://whoami.example.com",
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        );
      }
      if (url === "/api/apps" || url === "/api/admin/catalog") {
        return new Response(JSON.stringify({ apps: [], entries: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [appRecord] }), { status: 200 });
      }
      if (url === "/api/admin/apps/app-1/launcher" && init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as { inject_launcher: boolean };
        return new Response(
          JSON.stringify({ app: { ...appRecord, inject_launcher: body.inject_launcher } }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    const toggle = await screen.findByRole("checkbox", { name: /inject launcher/i });
    expect(toggle).toBeChecked();

    await user.click(toggle);

    await waitFor(() => {
      expect(toggle).not.toBeChecked();
    });
    const putCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps/app-1/launcher" && init?.method === "PUT",
    );
    expect(putCall).toBeDefined();
    expect(JSON.parse(String(putCall?.[1]?.body))).toEqual({ inject_launcher: false });
  });
});
