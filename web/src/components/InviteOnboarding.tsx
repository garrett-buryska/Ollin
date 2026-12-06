import { FormEvent, useEffect, useState } from "react";
import { AuthStatus, Member } from "./TwoFactorAuth";

export function InviteOnboarding({
  token,
  onAccepted,
  onCancel,
}: {
  token: string;
  onAccepted: (member: Member, status: AuthStatus) => void;
  onCancel: () => void;
}) {
  const [checking, setChecking] = useState(true);
  const [valid, setValid] = useState(false);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    let active = true;
    fetch(`/api/invites/${encodeURIComponent(token)}`, { credentials: "same-origin" })
      .then(async (res) => {
        if (!active) return;
        if (res.ok) {
          setValid(true);
        } else {
          const body = (await res.json().catch(() => ({}))) as { error?: string };
          setError(body.error ?? "Invite is invalid or expired");
        }
      })
      .catch(() => {
        if (active) setError("Unable to reach server");
      })
      .finally(() => {
        if (active) setChecking(false);
      });
    return () => {
      active = false;
    };
  }, [token]);

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const res = await fetch(`/api/invites/${encodeURIComponent(token)}/accept`, {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username, password }),
      });
      if (!res.ok) {
        const body = (await res.json().catch(() => ({}))) as { error?: string };
        setError(body.error ?? "Failed to create account");
        return;
      }
      const data = (await res.json()) as { member: Member; status: AuthStatus };
      window.history.replaceState({}, "", "/");
      onAccepted(data.member, data.status);
    } catch {
      setError("Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <main className="flex min-h-screen items-center justify-center bg-stone-50 px-4">
      <section className="w-full max-w-sm rounded-2xl border border-stone-200 bg-white p-8 shadow-sm">
        <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Join Household</h1>
        <p className="mt-1 text-sm text-stone-600">Create your Ollin Member account</p>

        {checking ? (
          <p className="mt-6 text-sm text-stone-500">Checking Invite…</p>
        ) : !valid ? (
          <div className="mt-6 space-y-4">
            <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
              {error ?? "Invite is invalid"}
            </p>
            <button
              type="button"
              onClick={onCancel}
              className="w-full rounded-lg border border-stone-300 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50"
            >
              Back to sign in
            </button>
          </div>
        ) : (
          <form onSubmit={handleSubmit} className="mt-6 space-y-4">
            <div>
              <label htmlFor="invite-username" className="block text-sm font-medium text-stone-700">
                Choose username
              </label>
              <input
                id="invite-username"
                type="text"
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            </div>

            <div>
              <label htmlFor="invite-password" className="block text-sm font-medium text-stone-700">
                Choose password
              </label>
              <input
                id="invite-password"
                type="password"
                minLength={8}
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            </div>

            {error && (
              <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
                {error}
              </p>
            )}

            <button
              type="submit"
              disabled={submitting}
              className="w-full rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
            >
              {submitting ? "Creating account…" : "Create account"}
            </button>

            <button
              type="button"
              onClick={onCancel}
              className="w-full rounded-lg border border-stone-300 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50"
            >
              Back to sign in
            </button>
          </form>
        )}
      </section>
    </main>
  );
}
