import { useEffect, useState } from "react";

interface InviteSummary {
  id: string;
  status: string;
  expires_at: string;
  created_at: string;
  used_at?: string;
  used_by_username?: string;
  revoked_at?: string;
}

interface MemberSummary {
  id: string;
  username: string;
  role: "admin" | "member";
  disabled_at?: string;
  totp_enrolled: boolean;
  passkey_count: number;
  created_at: string;
}

export function HouseholdAdmin({
  currentMemberId,
  onBack,
}: {
  currentMemberId: string;
  onBack: () => void;
}) {
  const [invites, setInvites] = useState<InviteSummary[]>([]);
  const [members, setMembers] = useState<MemberSummary[]>([]);
  const [createdLink, setCreatedLink] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  async function loadAll() {
    setError(null);
    try {
      const [invRes, memRes] = await Promise.all([
        fetch("/api/admin/invites", { credentials: "same-origin" }),
        fetch("/api/admin/members", { credentials: "same-origin" }),
      ]);
      if (!invRes.ok || !memRes.ok) {
        setError("Failed to load Household data");
        return;
      }
      const invData = (await invRes.json()) as { invites: InviteSummary[] };
      const memData = (await memRes.json()) as { members: MemberSummary[] };
      setInvites(invData.invites);
      setMembers(memData.members);
    } catch {
      setError("Unable to reach server");
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    void loadAll();
  }, []);

  async function runAction(errorMessage: string, fn: () => Promise<void>) {
    setError(null);
    try {
      await fn();
    } catch (err) {
      setError(err instanceof Error ? err.message : errorMessage);
    }
  }

  async function handleCreateInvite() {
    await runAction("Failed to create Invite", async () => {
      const res = await fetch("/api/admin/invites", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ expires_in_hours: 168 }),
      });
      if (!res.ok) throw new Error("Failed to create Invite");
      const data = (await res.json()) as { invite_path: string; invite: InviteSummary };
      setCreatedLink(window.location.origin + data.invite_path);
      setInvites((prev) => [data.invite, ...prev]);
    });
  }

  async function handleRevokeInvite(id: string) {
    await runAction("Failed to revoke Invite", async () => {
      const res = await fetch(`/api/admin/invites/${id}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error("Failed to revoke Invite");
      setInvites((prev) => prev.map((inv) => (inv.id === id ? { ...inv, status: "revoked" } : inv)));
    });
  }

  async function handleResetAuth(id: string) {
    await runAction("Failed to reset Member 2FA and Passkeys", async () => {
      const res = await fetch(`/api/admin/members/${id}/reset-auth`, {
        method: "POST",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error("Failed to reset Member 2FA and Passkeys");
      setMembers((prev) =>
        prev.map((m) => (m.id === id ? { ...m, totp_enrolled: false, passkey_count: 0 } : m)),
      );
    });
  }

  async function handleToggleDisable(m: MemberSummary) {
    const action = m.disabled_at ? "enable" : "disable";
    await runAction(`Failed to ${action} Member`, async () => {
      const res = await fetch(`/api/admin/members/${m.id}/${action}`, {
        method: "POST",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error(`Failed to ${action} Member`);
      setMembers((prev) =>
        prev.map((item) =>
          item.id === m.id
            ? { ...item, disabled_at: action === "disable" ? new Date().toISOString() : undefined }
            : item,
        ),
      );
    });
  }

  async function handleRemoveMember(id: string) {
    await runAction("Failed to remove Member", async () => {
      const res = await fetch(`/api/admin/members/${id}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!res.ok) throw new Error("Failed to remove Member");
      setMembers((prev) => prev.filter((m) => m.id !== id));
    });
  }

  return (
    <div className="space-y-8">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Household Management</h1>
          <p className="mt-1 text-sm text-stone-600">
            Create single-use Invites and manage Household Members.
          </p>
        </div>
        <button
          type="button"
          onClick={onBack}
          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
        >
          Back to home
        </button>
      </div>

      {error && (
        <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </p>
      )}

      {loading ? (
        <p className="text-sm text-stone-500">Loading Household…</p>
      ) : (
        <>
          <section className="rounded-xl border border-stone-200 bg-white p-6">
            <div className="flex items-center justify-between">
              <div>
                <h2 className="text-lg font-medium text-stone-900">Invites</h2>
                <p className="text-sm text-stone-500">Single-use links that expire in 7 days.</p>
              </div>
              <button
                type="button"
                onClick={handleCreateInvite}
                className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800"
              >
                Create Invite
              </button>
            </div>

            {createdLink && (
              <div className="mt-4 rounded-lg border border-stone-200 bg-stone-50 p-3 text-sm">
                <p className="font-medium text-stone-900">Share this single-use Invite link:</p>
                <code className="mt-1 block break-all text-xs text-stone-700">{createdLink}</code>
              </div>
            )}

            <ul className="mt-4 divide-y divide-stone-200">
              {invites.length === 0 ? (
                <li className="py-3 text-sm text-stone-500">No Invites yet.</li>
              ) : (
                invites.map((inv) => (
                  <li key={inv.id} className="flex items-center justify-between py-3 text-sm">
                    <div>
                      <span className="font-medium capitalize text-stone-900">{inv.status}</span>
                      {inv.used_by_username && (
                        <span className="ml-2 text-stone-600">by {inv.used_by_username}</span>
                      )}
                      <span className="ml-2 text-xs text-stone-500">
                        Expires {new Date(inv.expires_at).toLocaleDateString()}
                      </span>
                    </div>
                    {inv.status === "pending" && (
                      <button
                        type="button"
                        onClick={() => handleRevokeInvite(inv.id)}
                        className="rounded-lg border border-stone-300 px-3 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
                      >
                        Revoke
                      </button>
                    )}
                  </li>
                ))
              )}
            </ul>
          </section>

          <section className="rounded-xl border border-stone-200 bg-white p-6">
            <h2 className="text-lg font-medium text-stone-900">Members</h2>
            <ul className="mt-4 divide-y divide-stone-200">
              {members.map((m) => (
                <li key={m.id} className="flex flex-wrap items-center justify-between gap-4 py-3 text-sm">
                  <div>
                    <span className="font-medium text-stone-900">{m.username}</span>
                    <span className="ml-2 rounded-full bg-stone-100 px-2 py-0.5 text-xs text-stone-700">
                      {m.role}
                    </span>
                    {m.disabled_at && (
                      <span className="ml-2 rounded-full bg-red-50 px-2 py-0.5 text-xs text-red-700">
                        disabled
                      </span>
                    )}
                    <p className="mt-0.5 text-xs text-stone-500">
                      2FA: {m.totp_enrolled ? "Enrolled" : "Pending"} · Passkeys: {m.passkey_count}
                    </p>
                  </div>
                  {m.id !== currentMemberId && (
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={() => handleResetAuth(m.id)}
                        className="rounded-lg border border-stone-300 px-3 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
                      >
                        Reset 2FA & Passkeys
                      </button>
                      <button
                        type="button"
                        onClick={() => handleToggleDisable(m)}
                        className="rounded-lg border border-stone-300 px-3 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
                      >
                        {m.disabled_at ? "Enable" : "Disable"}
                      </button>
                      <button
                        type="button"
                        onClick={() => handleRemoveMember(m.id)}
                        className="rounded-lg border border-red-200 px-3 py-1 text-xs font-medium text-red-700 hover:bg-red-50"
                      >
                        Remove
                      </button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          </section>
        </>
      )}
    </div>
  );
}
