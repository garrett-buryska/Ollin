import { FormEvent, useEffect, useState } from "react";
import { deletePasskey, listPasskeys, PasskeySummary, registerPasskey } from "../lib/webauthn";

export function PasskeySettingsCard() {
  const [passkeys, setPasskeys] = useState<PasskeySummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [label, setLabel] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [removingId, setRemovingId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    listPasskeys()
      .then((items) => {
        if (active) setPasskeys(items);
      })
      .catch((err) => {
        if (active) setError(err instanceof Error ? err.message : "Failed to load Passkeys");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  async function handleAddPasskey(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const trimmed = label.trim();
    if (!trimmed) {
      setError("Passkey label is required");
      return;
    }
    setError(null);
    setSubmitting(true);
    try {
      const created = await registerPasskey(trimmed);
      setPasskeys((prev) => [...prev, created]);
      setLabel("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to register Passkey");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleRemovePasskey(id: string) {
    setError(null);
    setRemovingId(id);
    try {
      await deletePasskey(id);
      setPasskeys((prev) => prev.filter((p) => p.id !== id));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to remove Passkey");
    } finally {
      setRemovingId(null);
    }
  }

  return (
    <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm space-y-5">
      <div>
        <h2 className="text-lg font-medium text-stone-900">Passkeys</h2>
        <p className="mt-1 text-sm text-stone-600">
          Use a hardware security key or device biometrics to sign in without a password.
        </p>
      </div>

      {loading ? (
        <p className="text-sm text-stone-500">Loading Passkeys…</p>
      ) : passkeys.length === 0 ? (
        <p className="rounded-xl border border-dashed border-stone-200 bg-stone-50 px-4 py-3 text-sm text-stone-500">
          No Passkeys registered yet.
        </p>
      ) : (
        <ul className="divide-y divide-stone-200 rounded-xl border border-stone-200">
          {passkeys.map((pk) => (
            <li key={pk.id} className="flex items-center justify-between px-4 py-3">
              <div>
                <p className="text-sm font-medium text-stone-900">{pk.label}</p>
                <p className="text-xs text-stone-500">
                  Added {new Date(pk.created_at).toLocaleDateString()}
                  {pk.last_used_at ? ` · Last used ${new Date(pk.last_used_at).toLocaleDateString()}` : ""}
                </p>
              </div>
              <button
                type="button"
                onClick={() => handleRemovePasskey(pk.id)}
                disabled={removingId === pk.id}
                className="rounded-lg border border-stone-300 px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
              >
                {removingId === pk.id ? "Removing…" : "Remove"}
              </button>
            </li>
          ))}
        </ul>
      )}

      <form onSubmit={handleAddPasskey} className="space-y-3">
        <div>
          <label htmlFor="passkey-label" className="block text-sm font-medium text-stone-700">
            Passkey label
          </label>
          <input
            id="passkey-label"
            name="label"
            type="text"
            required
            maxLength={100}
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder="e.g. MacBook Touch ID"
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
          className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
        >
          {submitting ? "Adding Passkey…" : "Add Passkey"}
        </button>
      </form>
    </section>
  );
}
