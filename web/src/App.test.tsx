import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App";

describe("Ollin Auth & Home Shell", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("renders login form when unauthenticated and signs in to the home shell", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me check -> 401
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      // POST /api/auth/login -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    const usernameInput = await screen.findByLabelText(/username/i);
    const passwordInput = screen.getByLabelText(/password/i);
    const submitButton = screen.getByRole("button", { name: /^sign in$/i });

    await user.type(usernameInput, "admin");
    await user.type(passwordInput, "secret-pass");
    await user.click(submitButton);

    await waitFor(() => {
      expect(screen.getByText(/welcome, admin/i)).toBeInTheDocument();
    });
    expect(within(screen.getByRole("banner")).getByText("Household")).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/login",
      expect.objectContaining({
        method: "POST",
        credentials: "same-origin",
      }),
    );
  });

  it("shows an error when credentials are invalid", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "invalid credentials" }), { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "wrong");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/invalid credentials/i);
  });

  it("logs out from the home shell and returns to login", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me check -> authenticated
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/logout -> 204
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /sign out/i }));

    expect(await screen.findByRole("button", { name: /^sign in$/i })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/logout",
      expect.objectContaining({
        method: "POST",
        credentials: "same-origin",
      }),
    );
  });

  it("guides an unenrolled member through TOTP QR enrollment and displays backup recovery codes", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me -> 401
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      // POST /api/auth/login -> totp_enroll_required
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "totp_enroll_required",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/totp/enroll/setup -> QR data URL + secret
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            secret: "JBSWY3DPEHPK3PXP",
            otpauth_url: "otpauth://totp/Ollin:admin?secret=JBSWY3DPEHPK3PXP",
            qr_data_url: "data:image/png;base64,iVBORw0KGgo=",
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/totp/enroll/verify -> invalid code (401)
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "invalid TOTP code" }), { status: 401 }))
      // POST /api/auth/totp/enroll/verify -> valid code (200)
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
            recovery_codes: ["AAAAA-11111", "BBBBB-22222"],
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    // Enrollment screen shows offline QR code and manual secret.
    const qrImg = await screen.findByAltText(/totp qr code/i);
    expect(qrImg).toHaveAttribute("src", "data:image/png;base64,iVBORw0KGgo=");
    expect(screen.getByText("JBSWY3DPEHPK3PXP")).toBeInTheDocument();

    // Invalid code shows error.
    await user.type(screen.getByLabelText(/verification code/i), "000000");
    await user.click(screen.getByRole("button", { name: /verify & enable 2fa/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/invalid totp code/i);

    // Valid code shows recovery codes, then continues to home shell.
    await user.clear(screen.getByLabelText(/verification code/i));
    await user.type(screen.getByLabelText(/verification code/i), "123456");
    await user.click(screen.getByRole("button", { name: /verify & enable 2fa/i }));

    expect(await screen.findByText("AAAAA-11111")).toBeInTheDocument();
    expect(screen.getByText("BBBBB-22222")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /continue/i }));
    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
  });

  it("requires TOTP or backup code on subsequent login and supports backup code redemption", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me -> 401
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      // POST /api/auth/login -> totp_verify_required
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "totp_verify_required",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/totp/verify -> 401
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "invalid verification code" }), { status: 401 }))
      // POST /api/auth/totp/verify -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
            used_recovery_code: true,
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    const codeInput = await screen.findByLabelText(/verification or backup code/i);
    await user.type(codeInput, "BAD-CODE");
    await user.click(screen.getByRole("button", { name: /^verify$/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/invalid verification code/i);

    await user.clear(codeInput);
    await user.type(codeInput, "AAAAA-11111");
    await user.click(screen.getByRole("button", { name: /^verify$/i }));

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
  });

  it("allows an authenticated member to rotate their TOTP secret and regenerate backup codes", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me -> authenticated
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      // GET /api/apps on home launcher -> 200
      .mockResolvedValueOnce(new Response(JSON.stringify({ apps: [] }), { status: 200 }))
      // GET /api/auth/passkeys when Security settings opens -> 200
      .mockResolvedValueOnce(new Response(JSON.stringify({ passkeys: [] }), { status: 200 }))
      // POST /api/auth/totp/rotate/setup -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            secret: "NEWSECRETBASE32",
            otpauth_url: "otpauth://totp/Ollin:admin?secret=NEWSECRETBASE32",
            qr_data_url: "data:image/png;base64,NEWQR=",
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/totp/rotate/confirm -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            recovery_codes: ["NEW11-11111", "NEW22-22222"],
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /security settings/i }));

    await user.type(await screen.findByLabelText(/current password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /continue to rotate 2fa/i }));

    const newQr = await screen.findByAltText(/new totp qr code/i);
    expect(newQr).toHaveAttribute("src", "data:image/png;base64,NEWQR=");
    expect(screen.getByText("NEWSECRETBASE32")).toBeInTheDocument();

    await user.type(screen.getByLabelText(/new verification code/i), "654321");
    await user.click(screen.getByRole("button", { name: /confirm rotation/i }));

    expect(await screen.findByText("NEW11-11111")).toBeInTheDocument();
    expect(screen.getByText("NEW22-22222")).toBeInTheDocument();
  });

  it("signs in passwordlessly with a Passkey from the login screen", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me -> 401
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      // POST /api/auth/passkeys/login/begin -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            challenge_id: "ch-login-1",
            publicKey: {
              challenge: "Y2hhbGxlbmdl",
              rpId: "localhost",
            },
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/passkeys/login/finish -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const getMock = vi.fn().mockResolvedValueOnce({
      id: "Y3JlZC0x",
      rawId: new Uint8Array([1, 2, 3]).buffer,
      type: "public-key",
      response: {
        clientDataJSON: new Uint8Array([4, 5, 6]).buffer,
        authenticatorData: new Uint8Array([7, 8, 9]).buffer,
        signature: new Uint8Array([10, 11, 12]).buffer,
        userHandle: new Uint8Array([13, 14]).buffer,
      },
    });
    Object.defineProperty(navigator, "credentials", {
      configurable: true,
      value: { get: getMock, create: vi.fn() },
    });

    const user = userEvent.setup();
    render(<App />);

    const passkeyButton = await screen.findByRole("button", { name: /sign in with passkey/i });
    await user.click(passkeyButton);

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
    expect(getMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/passkeys/login/finish",
      expect.objectContaining({ method: "POST", credentials: "same-origin" }),
    );
  });

  it("registers, lists, and deletes a Passkey in Security settings", async () => {
    const fetchMock = vi
      .fn()
      // Initial /api/auth/me -> authenticated
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      // GET /api/apps on home launcher -> 200
      .mockResolvedValueOnce(new Response(JSON.stringify({ apps: [] }), { status: 200 }))
      // Initial GET /api/auth/passkeys -> empty
      .mockResolvedValueOnce(new Response(JSON.stringify({ passkeys: [] }), { status: 200 }))
      // POST /api/auth/passkeys/register/begin -> 200
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            challenge_id: "ch-reg-1",
            publicKey: {
              challenge: "Y2hhbGxlbmdl",
              rp: { id: "localhost", name: "Ollin" },
              user: { id: "bS0x", name: "admin", displayName: "admin" },
              pubKeyCredParams: [{ type: "public-key", alg: -7 }],
            },
          }),
          { status: 200 },
        ),
      )
      // POST /api/auth/passkeys/register/finish -> 201
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            id: "pk-1",
            label: "MacBook Touch ID",
            created_at: "2026-12-05T19:00:00Z",
          }),
          { status: 201 },
        ),
      )
      // DELETE /api/auth/passkeys/pk-1 -> 204
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    const createMock = vi.fn().mockResolvedValueOnce({
      id: "Y3JlZC0x",
      rawId: new Uint8Array([1, 2, 3]).buffer,
      type: "public-key",
      response: {
        clientDataJSON: new Uint8Array([4, 5, 6]).buffer,
        attestationObject: new Uint8Array([7, 8, 9]).buffer,
        getTransports: () => ["internal"],
      },
    });
    Object.defineProperty(navigator, "credentials", {
      configurable: true,
      value: { create: createMock, get: vi.fn() },
    });

    const user = userEvent.setup();
    render(<App />);

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /security settings/i }));

    await user.type(await screen.findByLabelText(/passkey label/i), "MacBook Touch ID");
    await user.click(screen.getByRole("button", { name: /add passkey/i }));

    expect(await screen.findByText("MacBook Touch ID")).toBeInTheDocument();
    expect(createMock).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: /remove/i }));
    await waitFor(() => {
      expect(screen.queryByText("MacBook Touch ID")).not.toBeInTheDocument();
    });
  });

  it("revokes other active sessions from Security Settings", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ member: { id: "m-1", username: "admin", role: "admin" } }), { status: 200 }),
      )
      .mockResolvedValueOnce(new Response(JSON.stringify({ apps: [] }), { status: 200 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ passkeys: [] }), { status: 200 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ revoked_count: 2 }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /security settings/i }));
    await user.click(await screen.findByRole("button", { name: /sign out other sessions/i }));

    expect(await screen.findByText(/signed out 2 other sessions\./i)).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/sessions/revoke-others",
      expect.objectContaining({ method: "POST", credentials: "same-origin" }),
    );
  });

  it("opens InviteOnboarding when entering a manual invite code on the sign-in screen", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ valid: true }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /have an invite code\?/i }));
    await user.type(screen.getByLabelText(/invite code or link/i), "abc-123");
    await user.click(screen.getByRole("button", { name: /^continue$/i }));

    expect(await screen.findByRole("heading", { name: /join household/i })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith("/api/invites/abc-123", expect.objectContaining({ credentials: "same-origin" }));
  });

  function stubLoginLocation(origin: string, redirect: string) {
    const assignMock = vi.fn();
    const parsed = new URL(origin);
    vi.stubGlobal("location", {
      ...window.location,
      origin: parsed.origin,
      hostname: parsed.hostname,
      search: `?redirect=${encodeURIComponent(redirect)}`,
      pathname: "/login",
      assign: assignMock,
    });
    return assignMock;
  }

  it("navigates to a validated redirect URL after password login", async () => {
    const assignMock = stubLoginLocation("http://ollin.localhost:8080", "http://notes.localhost:8080/notes/123");

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    await waitFor(() => {
      expect(assignMock).toHaveBeenCalledWith("http://notes.localhost:8080/notes/123");
    });
  });

  it("preserves redirect across TOTP 2FA verification and navigates upon completion", async () => {
    const assignMock = stubLoginLocation("https://ollin.example.com", "https://calendar.example.com/events");

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "totp_verify_required",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    const codeInput = await screen.findByLabelText(/verification or backup code/i);
    expect(assignMock).not.toHaveBeenCalled();

    await user.type(codeInput, "123456");
    await user.click(screen.getByRole("button", { name: /^verify$/i }));

    await waitFor(() => {
      expect(assignMock).toHaveBeenCalledWith("https://calendar.example.com/events");
    });
  });

  it("preserves redirect across TOTP 2FA enrollment and navigates upon completion", async () => {
    const assignMock = stubLoginLocation("https://ollin.example.com", "https://notes.example.com/welcome");

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "totp_enroll_required",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            secret: "JBSWY3DPEHPK3PXP",
            otpauth_url: "otpauth://totp/Ollin:admin?secret=JBSWY3DPEHPK3PXP",
            qr_data_url: "data:image/png;base64,iVBORw0KGgo=",
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            recovery_codes: ["ABCD-EFGH"],
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    await user.type(await screen.findByLabelText(/verification code/i), "123456");
    await user.click(screen.getByRole("button", { name: /verify & enable 2fa/i }));

    expect(assignMock).not.toHaveBeenCalled();
    await user.click(await screen.findByRole("button", { name: /continue to ollin/i }));

    expect(assignMock).toHaveBeenCalledWith("https://notes.example.com/welcome");
  });

  it("navigates to a validated redirect URL after Passkey login", async () => {
    const assignMock = stubLoginLocation("https://ollin.example.com", "https://notes.example.com/");

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            challenge_id: "ch-redirect",
            publicKey: { challenge: "AQID", timeout: 60000, rpId: "example.com" },
          }),
          { status: 200 },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            status: "authenticated",
            member: { id: "m-1", username: "admin", role: "admin" },
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const getMock = vi.fn().mockResolvedValue({
      id: "cred-1",
      rawId: new Uint8Array([1, 2, 3]).buffer,
      type: "public-key",
      response: {
        clientDataJSON: new Uint8Array([4, 5]).buffer,
        authenticatorData: new Uint8Array([6, 7]).buffer,
        signature: new Uint8Array([8, 9]).buffer,
        userHandle: null,
      },
    });
    Object.defineProperty(navigator, "credentials", {
      configurable: true,
      value: { get: getMock },
    });

    const user = userEvent.setup();
    render(<App />);

    await user.click(await screen.findByRole("button", { name: /sign in with passkey/i }));

    await waitFor(() => {
      expect(assignMock).toHaveBeenCalledWith("https://notes.example.com/");
    });
  });

  it("ignores off-domain redirect URLs and falls back to the Ollin landing page", async () => {
    const assignMock = stubLoginLocation("https://ollin.example.com", "https://evil.com/phish");

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ error: "unauthenticated" }), { status: 401 }))
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            member: { id: "m-1", username: "admin", role: "admin" },
            status: "authenticated",
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await user.type(await screen.findByLabelText(/username/i), "admin");
    await user.type(screen.getByLabelText(/password/i), "secret-pass");
    await user.click(screen.getByRole("button", { name: /^sign in$/i }));

    expect(await screen.findByText(/welcome, admin/i)).toBeInTheDocument();
    expect(assignMock).not.toHaveBeenCalled();
  });

  it("redirects an already-authenticated member visiting /login with a valid redirect", async () => {
    const assignMock = stubLoginLocation("https://ollin.example.com", "https://notes.example.com/inbox");

    const fetchMock = vi.fn().mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          member: { id: "m-1", username: "admin", role: "admin" },
          status: "authenticated",
        }),
        { status: 200 },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);

    await waitFor(() => {
      expect(assignMock).toHaveBeenCalledWith("https://notes.example.com/inbox");
    });
  });

  it("renders <ollin-app-launcher> in the top header across Home, Admin, Security, and Audit views", async () => {
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              status: "authenticated",
              member: { id: "m-1", username: "admin", role: "admin" },
            }),
            { status: 200 },
          ),
        );
      }
      if (url === "/api/apps") {
        return Promise.resolve(new Response(JSON.stringify({ apps: [] }), { status: 200 }));
      }
      if (url === "/api/admin/apps") {
        return Promise.resolve(new Response(JSON.stringify({ apps: [] }), { status: 200 }));
      }
      if (url === "/api/admin/catalog") {
        return Promise.resolve(new Response(JSON.stringify({ catalog: [] }), { status: 200 }));
      }
      if (url === "/api/auth/passkeys") {
        return Promise.resolve(new Response(JSON.stringify({ passkeys: [] }), { status: 200 }));
      }
      if (url.startsWith("/api/audit")) {
        return Promise.resolve(new Response(JSON.stringify({ entries: [] }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    // Home view
    await screen.findByText(/welcome, admin/i);
    expect(document.querySelector("header ollin-app-launcher")).not.toBeNull();

    // Admin (Apps) view
    await user.click(screen.getByRole("button", { name: /^apps$/i }));
    await screen.findByRole("heading", { name: /^apps$/i });
    expect(document.querySelector("header ollin-app-launcher")).not.toBeNull();

    // Security view
    await user.click(screen.getByRole("button", { name: /security settings/i }));
    await screen.findByRole("heading", { name: /security settings/i });
    expect(document.querySelector("header ollin-app-launcher")).not.toBeNull();

    // Audit view
    await user.click(screen.getByRole("button", { name: /audit log/i }));
    await screen.findByRole("heading", { name: /audit log/i });
    expect(document.querySelector("header ollin-app-launcher")).not.toBeNull();
  });

  it("renders enriched App cards on Home view that navigate in the same tab and role-tailored Core cards for a Member", async () => {
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              status: "authenticated",
              member: { id: "m-2", username: "alice", role: "member" },
            }),
            { status: 200 },
          ),
        );
      }
      if (url === "/api/apps") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              apps: [
                {
                  id: "app-notes",
                  slug: "notes",
                  subdomain: "notes",
                  name: "Ollin Notes",
                  description: "Private and Household-shared Markdown notes.",
                  version: "0.1.0",
                  status: "running",
                  url: "https://notes.example.com",
                  icon: "/icon.svg",
                  icon_url: "https://notes.example.com/icon.svg",
                },
                {
                  id: "app-whoami",
                  slug: "whoami",
                  subdomain: "whoami",
                  name: "Whoami",
                  version: "1.0.0",
                  status: "running",
                  url: "https://whoami.example.com",
                },
              ],
            }),
            { status: 200 },
          ),
        );
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<App />);

    const notesLink = await screen.findByRole("link", { name: /ollin notes/i });
    expect(notesLink).toHaveAttribute("href", "https://notes.example.com");
    expect(notesLink).not.toHaveAttribute("target", "_blank");
    const notesImg = notesLink.querySelector("img");
    expect(notesImg).not.toBeNull();
    expect(notesImg).toHaveAttribute("src", "https://notes.example.com/icon.svg");
    expect(within(notesLink).getByText("Private and Household-shared Markdown notes.")).toBeInTheDocument();
    expect(within(notesLink).getByText("running")).toBeInTheDocument();
    expect(within(notesLink).getByText(/0\.1\.0/)).toBeInTheDocument();

    const whoamiLink = screen.getByRole("link", { name: /whoami/i });
    expect(whoamiLink).toHaveAttribute("href", "https://whoami.example.com");
    expect(whoamiLink).not.toHaveAttribute("target", "_blank");
    expect(whoamiLink.querySelector("img")).toBeNull();
    expect(within(whoamiLink).getByText("W")).toBeInTheDocument();
    expect(within(whoamiLink).getByText(/1\.0\.0/)).toBeInTheDocument();

    const coreSection = screen.getByRole("region", { name: /ollin core/i });
    expect(within(coreSection).getByRole("heading", { name: /security settings/i })).toBeInTheDocument();
    expect(within(coreSection).queryByRole("heading", { name: /^apps$/i })).not.toBeInTheDocument();
    expect(within(coreSection).queryByRole("heading", { name: /^household$/i })).not.toBeInTheDocument();
    expect(within(coreSection).queryByRole("heading", { name: /^audit log$/i })).not.toBeInTheDocument();
  });

  it("renders Admin Core feature cards (Security Settings, Apps, Household, Audit Log) on Home view and navigates to them", async () => {
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/auth/me") {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              status: "authenticated",
              member: { id: "m-1", username: "admin", role: "admin" },
            }),
            { status: 200 },
          ),
        );
      }
      if (url === "/api/apps") {
        return Promise.resolve(new Response(JSON.stringify({ apps: [] }), { status: 200 }));
      }
      if (url === "/api/admin/apps") {
        return Promise.resolve(new Response(JSON.stringify({ apps: [] }), { status: 200 }));
      }
      if (url === "/api/admin/catalog") {
        return Promise.resolve(new Response(JSON.stringify({ entries: [] }), { status: 200 }));
      }
      if (url === "/api/admin/invites" || url === "/api/admin/members") {
        return Promise.resolve(new Response(JSON.stringify({ invites: [], members: [] }), { status: 200 }));
      }
      if (url.startsWith("/api/audit")) {
        return Promise.resolve(new Response(JSON.stringify({ entries: [] }), { status: 200 }));
      }
      if (url === "/api/auth/passkeys") {
        return Promise.resolve(new Response(JSON.stringify({ passkeys: [] }), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 200 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<App />);

    await screen.findByText(/welcome, admin/i);
    const coreSection = screen.getByRole("region", { name: /ollin core/i });

    expect(within(coreSection).getByRole("heading", { name: /security settings/i })).toBeInTheDocument();
    expect(within(coreSection).getByRole("heading", { name: /^apps$/i })).toBeInTheDocument();
    expect(within(coreSection).getByRole("heading", { name: /^household$/i })).toBeInTheDocument();
    expect(within(coreSection).getByRole("heading", { name: /^audit log$/i })).toBeInTheDocument();

    // Navigate via Apps feature card
    await user.click(within(coreSection).getByRole("button", { name: /manage apps/i }));
    await screen.findByRole("heading", { name: /^apps$/i });
  });
});
