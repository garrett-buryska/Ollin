import { useEffect, useState } from "react";

export interface AuditEntry {
  id: string;
  created_at: string;
  actor_id?: string;
  actor_username: string;
  category: "security" | "note" | "event";
  action: string;
  target_type?: string;
  target_id?: string;
  target_label?: string;
  visibility?: string;
  metadata?: Record<string, unknown>;
}

interface MemberOption {
  id: string;
  username: string;
  role: "admin" | "member";
}

interface AuditLogViewProps {
  currentMemberRole: "admin" | "member";
  onBack: () => void;
}

export function AuditLogView({ currentMemberRole, onBack }: AuditLogViewProps) {
  const isAdmin = currentMemberRole === "admin";
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  const [members, setMembers] = useState<MemberOption[]>([]);
  const [category, setCategory] = useState("");
  const [actorId, setActorId] = useState("");
  const [actionFilter, setActionFilter] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!isAdmin) return;
    let active = true;
    fetch("/api/admin/members", { credentials: "same-origin" })
      .then(async (res) => {
        if (!active || !res.ok) return;
        const data = (await res.json()) as { members?: MemberOption[] };
        if (active && data.members) {
          setMembers(data.members);
        }
      })
      .catch(() => {
        // Ignore member filter preload failure; audit log still loads.
      });
    return () => {
      active = false;
    };
  }, [isAdmin]);

  useEffect(() => {
    let active = true;
    setLoading(true);
    setError(null);

    const params = new URLSearchParams();
    if (category) params.set("category", category);
    if (isAdmin && actorId) params.set("actor_id", actorId);
    if (actionFilter.trim()) params.set("action", actionFilter.trim());

    const qs = params.toString();
    const url = qs ? `/api/audit?${qs}` : "/api/audit";

    fetch(url, { credentials: "same-origin" })
      .then(async (res) => {
        if (!active) return;
        if (!res.ok) {
          const body = (await res.json().catch(() => ({}))) as { error?: string };
          setError(body.error ?? "Failed to load audit log");
          setEntries([]);
          return;
        }
        const data = (await res.json()) as { entries: AuditEntry[] };
        setEntries(data.entries ?? []);
      })
      .catch(() => {
        if (active) setError("Unable to reach server");
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [category, actorId, actionFilter, isAdmin]);

  return (
    <section className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-stone-900">
            {isAdmin ? "Household Audit Log" : "Audit Log"}
          </h1>
          <p className="mt-1 text-sm text-stone-600">
            {isAdmin
              ? "Immutable record of Household security events and shared Note/Event changes."
              : "Your security Audit Entries and changes to Household-shared Notes and Events."}
          </p>
        </div>
        <button
          type="button"
          onClick={onBack}
          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
        >
          Back
        </button>
      </div>

      <div className="flex flex-wrap items-end gap-4 rounded-xl border border-stone-200 bg-white p-4">
        <div>
          <label htmlFor="audit-category" className="block text-xs font-medium text-stone-600">
            Category
          </label>
          <select
            id="audit-category"
            value={category}
            onChange={(e) => setCategory(e.target.value)}
            className="mt-1 rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm text-stone-900"
          >
            <option value="">All categories</option>
            <option value="security">Security</option>
            <option value="note">Notes</option>
            <option value="event">Calendar Events</option>
          </select>
        </div>

        {isAdmin && (
          <div>
            <label htmlFor="audit-member" className="block text-xs font-medium text-stone-600">
              Member
            </label>
            <select
              id="audit-member"
              value={actorId}
              onChange={(e) => setActorId(e.target.value)}
              className="mt-1 rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm text-stone-900"
            >
              <option value="">All members</option>
              {members.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.username}
                </option>
              ))}
            </select>
          </div>
        )}

        <div className="min-w-48 flex-1">
          <label htmlFor="audit-action" className="block text-xs font-medium text-stone-600">
            Action
          </label>
          <input
            id="audit-action"
            type="text"
            value={actionFilter}
            onChange={(e) => setActionFilter(e.target.value)}
            placeholder="e.g. auth.login.success"
            className="mt-1 w-full rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm text-stone-900"
          />
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700" role="alert">
          {error}
        </div>
      )}

      {loading ? (
        <p className="text-sm text-stone-500">Loading audit entries…</p>
      ) : entries.length === 0 ? (
        <div className="rounded-xl border border-stone-200 bg-white p-8 text-center text-sm text-stone-500">
          No audit entries match the current filter.
        </div>
      ) : (
        <div className="overflow-hidden rounded-xl border border-stone-200 bg-white">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-stone-200 bg-stone-50 text-xs font-medium uppercase text-stone-500">
              <tr>
                <th className="px-4 py-3">When</th>
                <th className="px-4 py-3">Member</th>
                <th className="px-4 py-3">Category</th>
                <th className="px-4 py-3">Action</th>
                <th className="px-4 py-3">Target</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-100">
              {entries.map((entry) => (
                <tr key={entry.id} className="hover:bg-stone-50">
                  <td className="whitespace-nowrap px-4 py-3 text-xs text-stone-500">
                    {new Date(entry.created_at).toLocaleString()}
                  </td>
                  <td className="px-4 py-3 font-medium text-stone-900">
                    {entry.actor_username || "—"}
                  </td>
                  <td className="px-4 py-3">
                    <span className="rounded-full bg-stone-100 px-2 py-0.5 text-xs font-medium text-stone-700">
                      {entry.category}
                    </span>
                  </td>
                  <td className="px-4 py-3 font-mono text-xs text-stone-800">{entry.action}</td>
                  <td className="px-4 py-3 text-stone-700">
                    {entry.target_label || entry.target_type || "—"}
                    {entry.visibility ? (
                      <span className="ml-2 rounded bg-stone-100 px-1.5 py-0.5 text-xs text-stone-600">
                        {entry.visibility}
                      </span>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
