import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App";

describe("Apps Admin & Member Launcher", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("allows an Admin to attach a raw OCI App and displays it in the list", async () => {
    const attachedApp = {
      id: "app-1",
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
      if (url === "/api/apps") {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && (!init?.method || init.method === "GET")) {
        return new Response(JSON.stringify({ apps: [] }), { status: 200 });
      }
      if (url === "/api/admin/apps" && init?.method === "POST") {
        return new Response(JSON.stringify({ app: attachedApp }), { status: 201 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    const appsNavBtn = await screen.findByRole("button", { name: /^apps$/i });
    await user.click(appsNavBtn);

    await user.type(await screen.findByLabelText(/app name/i), "Whoami");
    await user.type(screen.getByLabelText(/subdomain/i), "whoami");
    await user.type(screen.getByLabelText(/oci image/i), "traefik/whoami:latest");
    await user.clear(screen.getByLabelText(/container port/i));
    await user.type(screen.getByLabelText(/container port/i), "80");
    await user.type(screen.getByLabelText(/environment variables/i), "FOO=bar");
    await user.type(screen.getByLabelText(/volumes/i), "/tmp/data:/data");

    await user.click(screen.getByRole("button", { name: /attach app/i }));

    await waitFor(() => {
      expect(screen.getByText("Whoami")).toBeInTheDocument();
    });
    expect(screen.getByText(/traefik\/whoami:latest/i)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /open/i })).toHaveAttribute("href", "https://whoami.example.com");

    const postCall = fetchMock.mock.calls.find(
      ([url, init]) => url === "/api/admin/apps" && init?.method === "POST",
    );
    expect(postCall).toBeDefined();
    const sentBody = JSON.parse(String(postCall?.[1]?.body));
    expect(sentBody).toEqual({
      name: "Whoami",
      subdomain: "whoami",
      image: "traefik/whoami:latest",
      container_port: 80,
      env: { FOO: "bar" },
      volumes: ["/tmp/data:/data"],
    });
  });

  it("shows validation errors when attaching an App fails", async () => {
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
      if (url === "/api/admin/apps" && init?.method === "POST") {
        return new Response(JSON.stringify({ error: 'subdomain "ollin" is reserved' }), { status: 400 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /^apps$/i }));
    await user.type(await screen.findByLabelText(/subdomain/i), "ollin");
    await user.type(screen.getByLabelText(/oci image/i), "nginx:alpine");
    await user.clear(screen.getByLabelText(/container port/i));
    await user.type(screen.getByLabelText(/container port/i), "80");
    await user.click(screen.getByRole("button", { name: /attach app/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/reserved/i);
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
});
