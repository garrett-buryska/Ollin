import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App";

describe("Household Invites, Onboarding & Admin Management", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    window.history.pushState({}, "", "/");
  });

  it("allows an Admin to create/revoke invites and manage household members", async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";

      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-admin", username: "admin", role: "admin" },
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/invites" && method === "GET") {
        return new Response(
          JSON.stringify({
            invites: [
              {
                id: "inv-1",
                status: "pending",
                expires_at: "2026-12-12T00:00:00Z",
                created_at: "2026-12-05T00:00:00Z",
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/invites" && method === "POST") {
        return new Response(
          JSON.stringify({
            token: "secret-invite-tok",
            invite_path: "/invite/secret-invite-tok",
            invite: {
              id: "inv-2",
              status: "pending",
              expires_at: "2026-12-12T00:00:00Z",
              created_at: "2026-12-05T00:00:00Z",
            },
          }),
          { status: 201 },
        );
      }
      if (url === "/api/admin/invites/inv-1" && method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      if (url === "/api/admin/members" && method === "GET") {
        return new Response(
          JSON.stringify({
            members: [
              {
                id: "m-admin",
                username: "admin",
                role: "admin",
                totp_enrolled: true,
                passkey_count: 1,
                created_at: "2026-12-01T00:00:00Z",
              },
              {
                id: "m-alice",
                username: "alice",
                role: "member",
                totp_enrolled: true,
                passkey_count: 0,
                created_at: "2026-12-02T00:00:00Z",
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url === "/api/admin/members/m-alice/reset-auth" && method === "POST") {
        return new Response(null, { status: 204 });
      }
      if (url === "/api/admin/members/m-alice/disable" && method === "POST") {
        return new Response(null, { status: 204 });
      }
      if (url === "/api/admin/members/m-alice" && method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    const householdBtn = await screen.findByRole("button", { name: /invites & members/i });
    await user.click(householdBtn);

    expect(await screen.findByText("alice")).toBeInTheDocument();

    // Create invite
    await user.click(screen.getByRole("button", { name: /create invite/i }));
    expect(await screen.findByText(/\/invite\/secret-invite-tok/)).toBeInTheDocument();

    // Revoke invite (inv-1 is second after inv-2 was prepended)
    await user.click(screen.getAllByRole("button", { name: /^revoke$/i })[1]);
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/admin/invites/inv-1",
        expect.objectContaining({ method: "DELETE" }),
      );
    });

    // Reset 2FA & Passkeys for alice
    await user.click(screen.getByRole("button", { name: /reset 2fa/i }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/admin/members/m-alice/reset-auth",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // Disable alice
    await user.click(screen.getByRole("button", { name: /^disable$/i }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/admin/members/m-alice/disable",
        expect.objectContaining({ method: "POST" }),
      );
    });

    // Remove alice
    await user.click(screen.getByRole("button", { name: /^remove$/i }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/admin/members/m-alice",
        expect.objectContaining({ method: "DELETE" }),
      );
    });
  });

  it("onboards a new Member from an Invite link into TOTP enrollment", async () => {
    window.history.pushState({}, "", "/invite/tok-123");

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";

      if (url === "/api/auth/me") {
        return new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 });
      }
      if (url === "/api/invites/tok-123" && method === "GET") {
        return new Response(JSON.stringify({ valid: true, expires_at: "2026-12-12T00:00:00Z" }), { status: 200 });
      }
      if (url === "/api/invites/tok-123/accept" && method === "POST") {
        return new Response(
          JSON.stringify({
            status: "totp_enroll_required",
            member: { id: "m-bob", username: "bob", role: "member" },
          }),
          { status: 201 },
        );
      }
      if (url === "/api/auth/totp/enroll/setup" && method === "POST") {
        return new Response(
          JSON.stringify({
            secret: "JBSWY3DPEHPK3PXP",
            otpauth_url: "otpauth://totp/Ollin:bob?secret=JBSWY3DPEHPK3PXP",
            qr_data_url: "data:image/png;base64,iVBORw0KGgo=",
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    const usernameInput = await screen.findByLabelText(/choose username/i);
    const passwordInput = screen.getByLabelText(/choose password/i);
    await user.type(usernameInput, "bob");
    await user.type(passwordInput, "bob-strong-pass");
    await user.click(screen.getByRole("button", { name: /create account/i }));

    expect(await screen.findByText(/set up two-factor authentication/i)).toBeInTheDocument();
  });

  it("shows an error when opening an expired or revoked Invite", async () => {
    window.history.pushState({}, "", "/invite/bad-tok");

    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 });
      }
      if (url === "/api/invites/bad-tok") {
        return new Response(JSON.stringify({ error: "invite is revoked" }), { status: 410 });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/invite is revoked/i);
  });
});
