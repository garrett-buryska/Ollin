import { FormEvent, useEffect, useState } from "react";

export type AttachedApp = {
  id: string;
  slug: string;
  subdomain: string;
  name: string;
  description?: string;
  version?: string;
  image: string;
  source_type: string;
  host_port: number;
  container_port: number;
  auth_mode: string;
  status: string;
  url: string;
};

type AppsAdminProps = {
  onBack: () => void;
};

export function AppsAdmin({ onBack }: AppsAdminProps) {
  const [apps, setApps] = useState<AttachedApp[]>([]);
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState("");
  const [subdomain, setSubdomain] = useState("");
  const [image, setImage] = useState("");
  const [containerPort, setContainerPort] = useState("80");
  const [envText, setEnvText] = useState("");
  const [volumesText, setVolumesText] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    fetch("/api/admin/apps", { credentials: "same-origin" })
      .then(async (res) => {
        if (!active) return;
        if (res.ok) {
          const data = (await res.json()) as { apps: AttachedApp[] };
          setApps(data.apps ?? []);
        }
      })
      .catch(() => {
        // Keep empty list on transient error.
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  async function handleAttach(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);

    const parsedPort = Number.parseInt(containerPort, 10);
    const env: Record<string, string> = {};
    for (const line of envText.split("\n")) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      const eq = trimmed.indexOf("=");
      if (eq > 0) {
        env[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1);
      }
    }
    const volumes = volumesText
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean);

    try {
      const res = await fetch("/api/admin/apps", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: name.trim(),
          subdomain: subdomain.trim(),
          image: image.trim(),
          container_port: parsedPort,
          env,
          volumes,
        }),
      });
      const body = (await res.json().catch(() => ({}))) as { app?: AttachedApp; error?: string };
      if (!res.ok || !body.app) {
        setError(body.error ?? "Failed to attach App");
        return;
      }
      setApps((prev) => [...prev, body.app!]);
      setName("");
      setSubdomain("");
      setImage("");
      setContainerPort("80");
      setEnvText("");
      setVolumesText("");
    } catch {
      setError("Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="space-y-8">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Apps</h1>
          <p className="mt-1 text-sm text-stone-600">
            Attach a prebuilt OCI image to expose it on its own Household subdomain with Ollin SSO.
          </p>
        </div>
        <button
          type="button"
          onClick={onBack}
          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
        >
          Back to Home
        </button>
      </div>

      <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
        <h2 className="text-lg font-medium text-stone-900">Attach Raw OCI App</h2>
        <form onSubmit={handleAttach} className="mt-4 grid gap-4 sm:grid-cols-2">
          <div>
            <label htmlFor="app-name" className="block text-sm font-medium text-stone-700">
              App Name
            </label>
            <input
              id="app-name"
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Whoami"
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-subdomain" className="block text-sm font-medium text-stone-700">
              Subdomain
            </label>
            <input
              id="app-subdomain"
              type="text"
              required
              value={subdomain}
              onChange={(e) => setSubdomain(e.target.value)}
              placeholder="whoami"
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-image" className="block text-sm font-medium text-stone-700">
              OCI Image
            </label>
            <input
              id="app-image"
              type="text"
              required
              value={image}
              onChange={(e) => setImage(e.target.value)}
              placeholder="traefik/whoami:latest"
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-port" className="block text-sm font-medium text-stone-700">
              Container Port
            </label>
            <input
              id="app-port"
              type="number"
              min={1}
              max={65535}
              required
              value={containerPort}
              onChange={(e) => setContainerPort(e.target.value)}
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-env" className="block text-sm font-medium text-stone-700">
              Environment Variables (optional, KEY=VALUE per line)
            </label>
            <textarea
              id="app-env"
              rows={3}
              value={envText}
              onChange={(e) => setEnvText(e.target.value)}
              placeholder="KEY=value"
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 font-mono text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-volumes" className="block text-sm font-medium text-stone-700">
              Volumes (optional, host:container per line)
            </label>
            <textarea
              id="app-volumes"
              rows={3}
              value={volumesText}
              onChange={(e) => setVolumesText(e.target.value)}
              placeholder="/var/lib/app:/data"
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 font-mono text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          {error && (
            <div className="sm:col-span-2">
              <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
                {error}
              </p>
            </div>
          )}

          <div className="sm:col-span-2">
            <button
              type="submit"
              disabled={submitting}
              className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
            >
              {submitting ? "Attaching…" : "Attach App"}
            </button>
          </div>
        </form>
      </section>

      <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
        <h2 className="text-lg font-medium text-stone-900">Installed Apps</h2>
        {loading ? (
          <p className="mt-3 text-sm text-stone-500">Loading installed Apps…</p>
        ) : apps.length === 0 ? (
          <p className="mt-3 text-sm text-stone-500">No Apps attached yet.</p>
        ) : (
          <ul className="mt-4 divide-y divide-stone-200">
            {apps.map((app) => (
              <li key={app.id} className="flex flex-wrap items-center justify-between gap-4 py-4">
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-medium text-stone-900">{app.name}</span>
                    <span className="rounded-full bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700">
                      {app.status}
                    </span>
                  </div>
                  <p className="mt-0.5 text-xs text-stone-500">
                    {app.image} · {app.subdomain} (127.0.0.1:{app.host_port} → {app.container_port}) · {app.auth_mode}
                  </p>
                </div>
                <a
                  href={app.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                >
                  Open
                </a>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
