import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App";

describe("Ollin Auth & Home Shell", () => {
  afterEach(() => {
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
    const submitButton = screen.getByRole("button", { name: /sign in/i });

    await user.type(usernameInput, "admin");
    await user.type(passwordInput, "secret-pass");
    await user.click(submitButton);

    await waitFor(() => {
      expect(screen.getByText(/welcome, admin/i)).toBeInTheDocument();
    });
    expect(screen.getByText("Household")).toBeInTheDocument();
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
    await user.click(screen.getByRole("button", { name: /sign in/i }));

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

    expect(await screen.findByRole("button", { name: /sign in/i })).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/auth/logout",
      expect.objectContaining({
        method: "POST",
        credentials: "same-origin",
      }),
    );
  });
});
