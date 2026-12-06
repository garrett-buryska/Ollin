import { FormEvent, useEffect, useState } from "react";

export type AttachedApp = {
  id: string;
  slug: string;
  subdomain: string;
  name: string;
  description?: string;
  version?: string;
  image: string;
  previous_image?: string;
  source_type: string;
  host_port: number;
  container_port: number;
  database_name?: string;
  database_user?: string;
  auth_mode: string;
  inject_launcher?: boolean;
  env_config?: Record<string, string>;
  status: string;
  url: string;
  icon?: string;
  icon_url?: string;
};

type LiveStatus = {
  state: string;
  running: boolean;
  exit_code: number;
  started_at?: string;
};

type UpdateAppResult = {
  app_id: string;
  slug: string;
  name: string;
  subdomain: string;
  image: string;
  status: string;
  error?: string;
};

type UpdateAllSummary = {
  succeeded: UpdateAppResult[];
  failed: UpdateAppResult[];
};

type CatalogEntry = {
  slug: string;
  name: string;
  description?: string;
  version?: string;
  image?: string;
  manifest_url: string;
  category?: string;
  icon?: string;
};

type ManifestEnvVar = {
  description?: string;
  required?: boolean;
  secret?: boolean;
  default?: string;
};

type AppManifest = {
  slug: string;
  name: string;
  description?: string;
  version: string;
  image: string;
  port: number;
  healthcheck?: string;
  database?: string;
  auth_mode?: string;
  volumes?: string[];
  env?: Record<string, ManifestEnvVar>;
};

function parseEnvText(text: string): Record<string, string> {
  const env: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf("=");
    if (eq > 0) {
      env[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1);
    }
  }
  return env;
}

function formatEnvText(env?: Record<string, string>): string {
  if (!env) return "";
  return Object.entries(env)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join("\n");
}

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
  const [iconInput, setIconInput] = useState("");
  const [iconFile, setIconFile] = useState<File | null>(null);
  const [iconFileKey, setIconFileKey] = useState(0);
  const [envText, setEnvText] = useState("");
  const [volumesText, setVolumesText] = useState("");
  const [provisionPostgres, setProvisionPostgres] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [updatingAll, setUpdatingAll] = useState(false);
  const [updateSummary, setUpdateSummary] = useState<UpdateAllSummary | null>(null);
  const [detachingAppId, setDetachingAppId] = useState<string | null>(null);
  const [deleteDataOnDetach, setDeleteDataOnDetach] = useState(false);
  const [detaching, setDetaching] = useState(false);
  const [busyAppId, setBusyAppId] = useState<string | null>(null);
  const [editingEnvAppId, setEditingEnvAppId] = useState<string | null>(null);
  const [editingEnvText, setEditingEnvText] = useState("");
  const [editingIconAppId, setEditingIconAppId] = useState<string | null>(null);
  const [editingIconInput, setEditingIconInput] = useState("");
  const [editingIconFile, setEditingIconFile] = useState<File | null>(null);
  const [logsAppId, setLogsAppId] = useState<string | null>(null);
  const [logsText, setLogsText] = useState("");
  const [liveStatus, setLiveStatus] = useState<LiveStatus | null>(null);
  const [logsLoading, setLogsLoading] = useState(false);
  const [reconciling, setReconciling] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [catalog, setCatalog] = useState<CatalogEntry[]>([]);
  const [manifestUrlInput, setManifestUrlInput] = useState("");
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [previewManifest, setPreviewManifest] = useState<AppManifest | null>(null);
  const [previewResolvedUrl, setPreviewResolvedUrl] = useState("");
  const [previewSourceType, setPreviewSourceType] = useState<"catalog" | "manifest">("manifest");
  const [manifestSubdomain, setManifestSubdomain] = useState("");
  const [manifestEnv, setManifestEnv] = useState<Record<string, string>>({});
  const [installingManifest, setInstallingManifest] = useState(false);

  useEffect(() => {
    let active = true;
    Promise.all([
      fetch("/api/admin/apps", { credentials: "same-origin" }),
      fetch("/api/admin/catalog", { credentials: "same-origin" }),
    ])
      .then(async ([appsRes, catalogRes]) => {
        if (!active) return;
        if (appsRes.ok) {
          const data = (await appsRes.json()) as { apps: AttachedApp[] };
          setApps(data.apps ?? []);
        }
        if (catalogRes.ok) {
          const catData = (await catalogRes.json()) as { entries: CatalogEntry[] };
          setCatalog(catData.entries ?? []);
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

  async function previewManifestFromUrl(url: string, sourceType: "catalog" | "manifest") {
    setPreviewError(null);
    setError(null);
    setPreviewManifest(null);
    setPreviewResolvedUrl("");
    setManifestSubdomain("");
    setManifestEnv({});
    setPreviewLoading(true);
    try {
      const res = await fetch("/api/admin/apps/manifest/preview", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ url: url.trim() }),
      });
      const body = (await res.json().catch(() => ({}))) as {
        manifest?: AppManifest;
        resolved_url?: string;
        error?: string;
      };
      if (!res.ok || !body.manifest) {
        setPreviewError(body.error ?? "Failed to preview App Manifest");
        return;
      }
      const initialEnv: Record<string, string> = {};
      for (const [key, spec] of Object.entries(body.manifest.env ?? {})) {
        initialEnv[key] = spec.default ?? "";
      }
      setPreviewManifest(body.manifest);
      setPreviewResolvedUrl(body.resolved_url ?? url.trim());
      setPreviewSourceType(sourceType);
      setManifestSubdomain(body.manifest.slug);
      setManifestEnv(initialEnv);
    } catch {
      setPreviewError("Unable to reach server");
    } finally {
      setPreviewLoading(false);
    }
  }

  async function handleManifestPreviewSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    await previewManifestFromUrl(manifestUrlInput, "manifest");
  }

  async function handleInstallManifest(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!previewManifest) return;
    setPreviewError(null);
    setInstallingManifest(true);
    try {
      const res = await fetch("/api/admin/apps", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          manifest_url: previewResolvedUrl,
          source_type: previewSourceType,
          subdomain: manifestSubdomain.trim(),
          env: manifestEnv,
        }),
      });
      const body = (await res.json().catch(() => ({}))) as { app?: AttachedApp; error?: string };
      if (!res.ok || !body.app) {
        setPreviewError(body.error ?? "Failed to install App");
        return;
      }
      setApps((prev) => [...prev, body.app!]);
      setPreviewManifest(null);
      setPreviewResolvedUrl("");
      setManifestUrlInput("");
      setManifestSubdomain("");
      setManifestEnv({});
      setNotice(`${body.app.name} installed at ${body.app.url}`);
    } catch {
      setPreviewError("Unable to reach server");
    } finally {
      setInstallingManifest(false);
    }
  }

  async function handleAttach(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);

    const parsedPort = Number.parseInt(containerPort, 10);
    const env = parseEnvText(envText);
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
          ...(provisionPostgres ? { database: "postgres" } : {}),
          ...(iconInput.trim() && !iconFile ? { icon: iconInput.trim() } : {}),
          env,
          volumes,
        }),
      });
      const body = (await res.json().catch(() => ({}))) as { app?: AttachedApp; error?: string };
      if (!res.ok || !body.app) {
        setError(body.error ?? "Failed to attach App");
        return;
      }
      let attached = body.app;
      if (iconFile) {
        const iconRes = await fetch(`/api/admin/apps/${encodeURIComponent(attached.id)}/icon`, {
          method: "PUT",
          credentials: "same-origin",
          body: buildIconFormData(iconFile),
        });
        const iconBody = (await iconRes.json().catch(() => ({}))) as {
          app?: AttachedApp;
          error?: string;
        };
        if (iconRes.ok && iconBody.app) {
          attached = iconBody.app;
        } else {
          setError(iconBody.error ?? "App attached, but failed to upload custom icon");
        }
      }
      setApps((prev) => [...prev, attached]);
      setName("");
      setSubdomain("");
      setImage("");
      setContainerPort("80");
      setIconInput("");
      setIconFile(null);
      setIconFileKey((k) => k + 1);
      setEnvText("");
      setVolumesText("");
      setProvisionPostgres(false);
    } catch {
      setError("Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  function openDetachConfirm(appId: string) {
    setDetachingAppId(appId);
    setDeleteDataOnDetach(false);
  }

  function closeDetachConfirm() {
    setDetachingAppId(null);
    setDeleteDataOnDetach(false);
  }

  async function handleDetach(appId: string) {
    setError(null);
    setDetaching(true);
    try {
      const res = await fetch(`/api/admin/apps/${encodeURIComponent(appId)}`, {
        method: "DELETE",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ delete_data: deleteDataOnDetach }),
      });
      const body = (await res.json().catch(() => ({}))) as { error?: string };
      if (!res.ok) {
        setError(body.error ?? "Failed to detach App");
        return;
      }
      setApps((prev) => prev.filter((item) => item.id !== appId));
      closeDetachConfirm();
    } catch {
      setError("Unable to reach server");
    } finally {
      setDetaching(false);
    }
  }

  async function runAppMutation(
    appId: string,
    url: string,
    init: RequestInit,
    fallbackError: string,
    onSuccess?: () => void,
  ) {
    setError(null);
    setNotice(null);
    setBusyAppId(appId);
    try {
      const res = await fetch(url, { credentials: "same-origin", ...init });
      const body = (await res.json().catch(() => ({}))) as { app?: AttachedApp; error?: string };
      if (!res.ok || !body.app) {
        setError(body.error ?? fallbackError);
        return;
      }
      setApps((prev) => prev.map((item) => (item.id === appId ? body.app! : item)));
      onSuccess?.();
    } catch {
      setError("Unable to reach server");
    } finally {
      setBusyAppId(null);
    }
  }

  function handleLifecycleAction(appId: string, action: "start" | "stop" | "restart" | "update" | "rollback") {
    return runAppMutation(
      appId,
      `/api/admin/apps/${encodeURIComponent(appId)}/${action}`,
      { method: "POST" },
      `Failed to ${action} App`,
    );
  }

  function handleToggleInjectLauncher(app: AttachedApp) {
    return runAppMutation(
      app.id,
      `/api/admin/apps/${encodeURIComponent(app.id)}/launcher`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ inject_launcher: !app.inject_launcher }),
      },
      "Failed to update launcher injection",
    );
  }

  function openEnvEditor(app: AttachedApp) {
    setEditingEnvAppId(app.id);
    setEditingEnvText(formatEnvText(app.env_config));
    setLogsAppId(null);
  }

  function handleSaveEnv(appId: string) {
    return runAppMutation(
      appId,
      `/api/admin/apps/${encodeURIComponent(appId)}/env`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ env: parseEnvText(editingEnvText) }),
      },
      "Failed to update environment variables",
      () => setEditingEnvAppId(null),
    );
  }

  function openIconEditor(app: AttachedApp) {
    setEditingIconAppId(app.id);
    setEditingIconInput(app.icon ?? "");
    setEditingIconFile(null);
    setEditingEnvAppId(null);
    setLogsAppId(null);
  }

  function buildIconFormData(file: File): FormData {
    const formData = new FormData();
    formData.append("icon", file);
    return formData;
  }

  function handleSaveIcon(app: AttachedApp) {
    if (editingIconFile) {
      return runAppMutation(
        app.id,
        `/api/admin/apps/${encodeURIComponent(app.id)}/icon`,
        {
          method: "PUT",
          body: buildIconFormData(editingIconFile),
        },
        "Failed to upload custom App icon",
        () => {
          setEditingIconAppId(null);
          setEditingIconFile(null);
        },
      );
    }
    const trimmed = editingIconInput.trim();
    if (!trimmed && !app.icon && app.icon_url) {
      setEditingIconAppId(null);
      return Promise.resolve();
    }
    return runAppMutation(
      app.id,
      `/api/admin/apps/${encodeURIComponent(app.id)}/icon`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ icon: trimmed }),
      },
      "Failed to update App icon",
      () => setEditingIconAppId(null),
    );
  }

  function handleClearIcon(appId: string) {
    return runAppMutation(
      appId,
      `/api/admin/apps/${encodeURIComponent(appId)}/icon`,
      { method: "DELETE" },
      "Failed to clear App icon",
      () => {
        setEditingIconAppId(null);
        setEditingIconInput("");
        setEditingIconFile(null);
      },
    );
  }

  async function fetchLogsAndStatus(appId: string) {
    setLogsAppId(appId);
    setEditingEnvAppId(null);
    setLogsLoading(true);
    setError(null);
    try {
      const [statusRes, logsRes] = await Promise.all([
        fetch(`/api/admin/apps/${encodeURIComponent(appId)}/status`, { credentials: "same-origin" }),
        fetch(`/api/admin/apps/${encodeURIComponent(appId)}/logs?tail=200`, { credentials: "same-origin" }),
      ]);
      if (statusRes.ok) {
        const statusBody = (await statusRes.json().catch(() => ({}))) as { status?: LiveStatus };
        setLiveStatus(statusBody.status ?? null);
      }
      if (logsRes.ok) {
        const logsBody = (await logsRes.json().catch(() => ({}))) as { logs?: string };
        setLogsText(logsBody.logs ?? "");
      } else {
        const errBody = (await logsRes.json().catch(() => ({}))) as { error?: string };
        setError(errBody.error ?? "Failed to load App logs");
      }
    } catch {
      setError("Unable to reach server");
    } finally {
      setLogsLoading(false);
    }
  }

  async function handleReconcileRoutes() {
    setError(null);
    setNotice(null);
    setReconciling(true);
    try {
      const res = await fetch("/api/admin/apps/reconcile", {
        method: "POST",
        credentials: "same-origin",
      });
      const body = (await res.json().catch(() => ({}))) as { error?: string };
      if (!res.ok) {
        setError(body.error ?? "Failed to reconcile routes");
        return;
      }
      setNotice("Routes reconciled.");
    } catch {
      setError("Unable to reach server");
    } finally {
      setReconciling(false);
    }
  }

  async function handleUpdateAll() {
    setError(null);
    setNotice(null);
    setUpdateSummary(null);
    setUpdatingAll(true);
    try {
      const res = await fetch("/api/admin/apps/update-all", {
        method: "POST",
        credentials: "same-origin",
      });
      const body = (await res.json().catch(() => ({}))) as Partial<UpdateAllSummary> & { error?: string };
      if (!res.ok) {
        setError(body.error ?? "Failed to update Apps");
        return;
      }
      setUpdateSummary({
        succeeded: body.succeeded ?? [],
        failed: body.failed ?? [],
      });
      const appsRes = await fetch("/api/admin/apps", { credentials: "same-origin" });
      if (appsRes.ok) {
        const data = (await appsRes.json().catch(() => ({}))) as { apps?: AttachedApp[] };
        setApps(data.apps ?? []);
      }
    } catch {
      setError("Unable to reach server");
    } finally {
      setUpdatingAll(false);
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
        <h2 className="text-lg font-medium text-stone-900">Official Catalog</h2>
        <p className="mt-1 text-sm text-stone-600">
          One-click install curated Household Apps from the official Catalog.
        </p>
        {catalog.length === 0 ? (
          <p className="mt-3 text-sm text-stone-500">No catalog entries available.</p>
        ) : (
          <div className="mt-4 grid gap-4 sm:grid-cols-2">
            {catalog.map((entry) => (
              <div
                key={entry.slug}
                className="flex flex-col justify-between rounded-xl border border-stone-200 bg-stone-50/50 p-4"
              >
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <h3 className="font-medium text-stone-900">{entry.name}</h3>
                    {entry.version && (
                      <span className="rounded-full bg-stone-200 px-2 py-0.5 text-xs font-medium text-stone-700">
                        v{entry.version}
                      </span>
                    )}
                  </div>
                  {entry.description && (
                    <p className="mt-1 text-xs text-stone-600">{entry.description}</p>
                  )}
                </div>
                <div className="mt-4">
                  <button
                    type="button"
                    disabled={previewLoading}
                    onClick={() => void previewManifestFromUrl(entry.manifest_url, "catalog")}
                    className="rounded-lg bg-stone-900 px-3 py-1.5 text-xs font-medium text-white hover:bg-stone-800 disabled:opacity-50"
                  >
                    Configure &amp; Install
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
        <h2 className="text-lg font-medium text-stone-900">Install from App Manifest (ollin-app.json)</h2>
        <p className="mt-1 text-sm text-stone-600">
          Paste a direct <code className="font-mono text-xs">ollin-app.json</code> URL or a GitHub repository URL.
        </p>
        <form onSubmit={handleManifestPreviewSubmit} className="mt-4 flex flex-wrap gap-3">
          <label htmlFor="manifest-url" className="sr-only">
            Manifest URL
          </label>
          <input
            id="manifest-url"
            type="url"
            required
            value={manifestUrlInput}
            onChange={(e) => setManifestUrlInput(e.target.value)}
            placeholder="https://github.com/owner/repo or https://.../ollin-app.json"
            className="min-w-64 flex-1 rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
          />
          <button
            type="submit"
            disabled={previewLoading}
            className="rounded-lg border border-stone-300 bg-white px-4 py-2 text-sm font-medium text-stone-800 hover:bg-stone-100 disabled:opacity-50"
          >
            {previewLoading ? "Loading..." : "Preview Manifest"}
          </button>
        </form>

        {previewError && (
          <p role="alert" className="mt-3 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {previewError}
          </p>
        )}

        {previewManifest && (
          <form onSubmit={handleInstallManifest} className="mt-5 space-y-4 rounded-xl border border-stone-200 bg-stone-50 p-4">
            <div className="flex flex-wrap items-start justify-between gap-3">
              <div>
                <h3 className="text-base font-semibold text-stone-900">
                  {previewManifest.name}{" "}
                  <span className="text-xs font-normal text-stone-500">v{previewManifest.version}</span>
                </h3>
                {previewManifest.description && (
                  <p className="mt-0.5 text-xs text-stone-600">{previewManifest.description}</p>
                )}
                <p className="mt-1 font-mono text-xs text-stone-500">
                  {previewManifest.image} · port {previewManifest.port} · auth: {previewManifest.auth_mode ?? "headers"}
                  {previewManifest.database ? ` · db: ${previewManifest.database}` : ""}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setPreviewManifest(null)}
                className="rounded-lg border border-stone-300 px-2.5 py-1 text-xs font-medium text-stone-600 hover:bg-stone-100"
              >
                Cancel
              </button>
            </div>

            <div>
              <label htmlFor="manifest-subdomain" className="block text-sm font-medium text-stone-700">
                Manifest Subdomain
              </label>
              <input
                id="manifest-subdomain"
                type="text"
                required
                value={manifestSubdomain}
                onChange={(e) => setManifestSubdomain(e.target.value)}
                className="mt-1 block w-full max-w-sm rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            </div>

            {previewManifest.env && Object.keys(previewManifest.env).length > 0 && (
              <div className="space-y-3">
                <h4 className="text-sm font-medium text-stone-800">Environment Configuration</h4>
                <div className="grid gap-3 sm:grid-cols-2">
                  {Object.entries(previewManifest.env)
                    .sort(([a], [b]) => a.localeCompare(b))
                    .map(([key, spec]) => (
                      <div key={key}>
                        <label htmlFor={`manifest-env-${key}`} className="block font-mono text-xs font-medium text-stone-700">
                          {key}
                          {spec.required && <span className="ml-1 text-red-600">*</span>}
                        </label>
                        {spec.description && (
                          <p className="text-xs text-stone-500">{spec.description}</p>
                        )}
                        <input
                          id={`manifest-env-${key}`}
                          type={spec.secret ? "password" : "text"}
                          required={Boolean(spec.required)}
                          value={manifestEnv[key] ?? ""}
                          onChange={(e) =>
                            setManifestEnv((prev) => ({ ...prev, [key]: e.target.value }))
                          }
                          className="mt-1 block w-full rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
                        />
                      </div>
                    ))}
                </div>
              </div>
            )}

            <div>
              <button
                type="submit"
                disabled={installingManifest}
                className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
              >
                {installingManifest ? "Installing..." : "Install App"}
              </button>
            </div>
          </form>
        )}
      </section>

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
            <label htmlFor="app-icon" className="block text-sm font-medium text-stone-700">
              Icon Path or URL (optional)
            </label>
            <input
              id="app-icon"
              type="text"
              value={iconInput}
              onChange={(e) => setIconInput(e.target.value)}
              placeholder="/icon.svg or https://..."
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
            />
          </div>

          <div>
            <label htmlFor="app-icon-file" className="block text-sm font-medium text-stone-700">
              Upload Custom Icon (optional, PNG/SVG/WebP)
            </label>
            <input
              key={iconFileKey}
              id="app-icon-file"
              type="file"
              accept=".png,.svg,.webp,image/png,image/svg+xml,image/webp"
              onChange={(e) => setIconFile(e.target.files?.[0] ?? null)}
              className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-1.5 text-sm text-stone-700 file:mr-3 file:rounded-md file:border-0 file:bg-stone-100 file:px-2.5 file:py-1 file:text-xs file:font-medium file:text-stone-800"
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

          <div className="sm:col-span-2">
            <label className="inline-flex items-center gap-2 text-sm font-medium text-stone-700">
              <input
                type="checkbox"
                checked={provisionPostgres}
                onChange={(e) => setProvisionPostgres(e.target.checked)}
                className="h-4 w-4 rounded border-stone-300 text-stone-900 focus:ring-stone-900"
              />
              Provision isolated PostgreSQL database
            </label>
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
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-lg font-medium text-stone-900">Installed Apps</h2>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={updatingAll || apps.length === 0}
              onClick={handleUpdateAll}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
            >
              {updatingAll ? "Updating All…" : "Update All"}
            </button>
            <button
              type="button"
              disabled={reconciling}
              onClick={handleReconcileRoutes}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
            >
              {reconciling ? "Reconciling…" : "Reconcile Routes"}
            </button>
          </div>
        </div>
        {notice && (
          <p className="mt-3 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-800">{notice}</p>
        )}
        {updateSummary && (
          <div className="mt-3 rounded-lg border border-stone-200 bg-stone-50 p-3 text-sm">
            <p className="font-medium text-stone-900">
              Update All summary: {updateSummary.succeeded.length} succeeded, {updateSummary.failed.length} failed
            </p>
            {(updateSummary.succeeded.length > 0 || updateSummary.failed.length > 0) && (
              <ul className="mt-2 space-y-1 text-xs">
                {updateSummary.succeeded.map((item) => (
                  <li key={item.app_id} className="text-emerald-800">
                    ✓ {item.name} ({item.slug}): updated
                  </li>
                ))}
                {updateSummary.failed.map((item) => (
                  <li key={item.app_id} className="text-red-700">
                    ✗ {item.name} ({item.slug}): {item.error ?? "update failed"}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        {loading ? (
          <p className="mt-3 text-sm text-stone-500">Loading installed Apps…</p>
        ) : apps.length === 0 ? (
          <p className="mt-3 text-sm text-stone-500">No Apps attached yet.</p>
        ) : (
          <ul className="mt-4 divide-y divide-stone-200">
            {apps.map((app) => (
              <li key={app.id} className="py-4">
                <div className="flex flex-wrap items-center justify-between gap-4">
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-stone-900">{app.name}</span>
                      <span
                        className={`rounded-full px-2 py-0.5 text-xs font-medium ${
                          app.status === "running"
                            ? "bg-emerald-50 text-emerald-700"
                            : "bg-stone-100 text-stone-700"
                        }`}
                      >
                        {app.status}
                      </span>
                    </div>
                    <p className="mt-0.5 text-xs text-stone-500">
                      {app.image} · {app.subdomain} (127.0.0.1:{app.host_port} → {app.container_port}) · {app.auth_mode}
                      {app.database_name ? ` · db: ${app.database_name}` : ""}
                    </p>
                    <label className="mt-1.5 inline-flex items-center gap-2 text-xs text-stone-700">
                      <input
                        type="checkbox"
                        checked={Boolean(app.inject_launcher)}
                        disabled={busyAppId === app.id}
                        onChange={() => handleToggleInjectLauncher(app)}
                        className="h-3.5 w-3.5 rounded border-stone-300"
                      />
                      Inject Launcher
                    </label>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <a
                      href={app.url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                    >
                      Open
                    </a>
                    {app.status === "running" ? (
                      <>
                        <button
                          type="button"
                          disabled={busyAppId === app.id}
                          onClick={() => handleLifecycleAction(app.id, "stop")}
                          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
                        >
                          Stop
                        </button>
                        <button
                          type="button"
                          disabled={busyAppId === app.id}
                          onClick={() => handleLifecycleAction(app.id, "restart")}
                          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
                        >
                          Restart
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        disabled={busyAppId === app.id}
                        onClick={() => handleLifecycleAction(app.id, "start")}
                        className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
                      >
                        Start
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={busyAppId === app.id}
                      onClick={() => handleLifecycleAction(app.id, "update")}
                      className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
                    >
                      Update
                    </button>
                    {app.previous_image ? (
                      <button
                        type="button"
                        disabled={busyAppId === app.id}
                        onClick={() => handleLifecycleAction(app.id, "rollback")}
                        className="rounded-lg border border-amber-300 px-3 py-1.5 text-sm font-medium text-amber-800 hover:bg-amber-50 disabled:opacity-50"
                      >
                        Rollback
                      </button>
                    ) : null}
                    <button
                      type="button"
                      onClick={() =>
                        editingEnvAppId === app.id ? setEditingEnvAppId(null) : openEnvEditor(app)
                      }
                      className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                    >
                      Env
                    </button>
                    {app.source_type === "oci" && (
                      <button
                        type="button"
                        onClick={() =>
                          editingIconAppId === app.id ? setEditingIconAppId(null) : openIconEditor(app)
                        }
                        className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                      >
                        Icon
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() =>
                        logsAppId === app.id ? setLogsAppId(null) : fetchLogsAndStatus(app.id)
                      }
                      className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                    >
                      Logs
                    </button>
                    {detachingAppId === app.id ? (
                      <div className="flex flex-wrap items-center gap-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2">
                        <label className="inline-flex items-center gap-1.5 text-xs font-medium text-red-900">
                          <input
                            type="checkbox"
                            checked={deleteDataOnDetach}
                            onChange={(e) => setDeleteDataOnDetach(e.target.checked)}
                            className="h-3.5 w-3.5 rounded border-red-300 text-red-700 focus:ring-red-700"
                          />
                          Also delete all app data
                        </label>
                        <button
                          type="button"
                          disabled={detaching}
                          onClick={() => handleDetach(app.id)}
                          className="rounded-md bg-red-700 px-2.5 py-1 text-xs font-medium text-white hover:bg-red-800 disabled:opacity-50"
                        >
                          {detaching ? "Detaching…" : "Confirm Detach"}
                        </button>
                        <button
                          type="button"
                          disabled={detaching}
                          onClick={closeDetachConfirm}
                          className="rounded-md border border-stone-300 bg-white px-2.5 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
                        >
                          Cancel
                        </button>
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => openDetachConfirm(app.id)}
                        className="rounded-lg border border-red-300 px-3 py-1.5 text-sm font-medium text-red-700 hover:bg-red-50"
                      >
                        Detach
                      </button>
                    )}
                  </div>
                </div>

                {editingEnvAppId === app.id && (
                  <div className="mt-4 rounded-xl border border-stone-200 bg-stone-50 p-4">
                    <label
                      htmlFor={`edit-env-${app.id}`}
                      className="block text-xs font-medium text-stone-700"
                    >
                      Edit Environment Variables (KEY=VALUE per line)
                    </label>
                    <textarea
                      id={`edit-env-${app.id}`}
                      rows={4}
                      value={editingEnvText}
                      onChange={(e) => setEditingEnvText(e.target.value)}
                      className="mt-1 block w-full rounded-lg border border-stone-300 bg-white px-3 py-2 font-mono text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
                    />
                    <div className="mt-2 flex items-center gap-2">
                      <button
                        type="button"
                        disabled={busyAppId === app.id}
                        onClick={() => handleSaveEnv(app.id)}
                        className="rounded-lg bg-stone-900 px-3 py-1.5 text-xs font-medium text-white hover:bg-stone-800 disabled:opacity-50"
                      >
                        Save Env
                      </button>
                      <button
                        type="button"
                        onClick={() => setEditingEnvAppId(null)}
                        className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                )}

                {editingIconAppId === app.id && (
                  <div className="mt-4 space-y-3 rounded-xl border border-stone-200 bg-stone-50 p-4">
                    <div className="grid gap-3 sm:grid-cols-2">
                      <div>
                        <label
                          htmlFor={`edit-icon-${app.id}`}
                          className="block text-xs font-medium text-stone-700"
                        >
                          Icon Path or URL
                        </label>
                        <input
                          id={`edit-icon-${app.id}`}
                          type="text"
                          value={editingIconInput}
                          onChange={(e) => setEditingIconInput(e.target.value)}
                          placeholder="/icon.svg or https://..."
                          className="mt-1 block w-full rounded-lg border border-stone-300 bg-white px-3 py-2 text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
                        />
                      </div>
                      <div>
                        <label
                          htmlFor={`edit-icon-file-${app.id}`}
                          className="block text-xs font-medium text-stone-700"
                        >
                          Upload Custom Icon (PNG, SVG, or WebP)
                        </label>
                        <input
                          id={`edit-icon-file-${app.id}`}
                          type="file"
                          accept=".png,.svg,.webp,image/png,image/svg+xml,image/webp"
                          onChange={(e) => setEditingIconFile(e.target.files?.[0] ?? null)}
                          className="mt-1 block w-full rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs text-stone-700 file:mr-2 file:rounded file:border-0 file:bg-stone-100 file:px-2 file:py-0.5 file:text-xs file:font-medium file:text-stone-800"
                        />
                      </div>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        disabled={busyAppId === app.id}
                        onClick={() => handleSaveIcon(app)}
                        className="rounded-lg bg-stone-900 px-3 py-1.5 text-xs font-medium text-white hover:bg-stone-800 disabled:opacity-50"
                      >
                        Save Icon
                      </button>
                      <button
                        type="button"
                        disabled={busyAppId === app.id}
                        onClick={() => handleClearIcon(app.id)}
                        className="rounded-lg border border-red-300 bg-white px-3 py-1.5 text-xs font-medium text-red-700 hover:bg-red-50 disabled:opacity-50"
                      >
                        Clear Icon
                      </button>
                      <button
                        type="button"
                        onClick={() => setEditingIconAppId(null)}
                        className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                )}

                {logsAppId === app.id && (
                  <div className="mt-4 rounded-xl border border-stone-200 bg-stone-950 p-4 text-stone-100">
                    <div className="flex items-center justify-between gap-2 text-xs text-stone-300">
                      <span>
                        Container status:{" "}
                        <strong className="text-white">
                          {liveStatus ? liveStatus.state : app.status}
                        </strong>
                        {liveStatus?.started_at ? ` · started ${liveStatus.started_at}` : ""}
                      </span>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          disabled={logsLoading}
                          onClick={() => fetchLogsAndStatus(app.id)}
                          className="rounded border border-stone-700 px-2 py-0.5 text-xs text-stone-200 hover:bg-stone-800"
                        >
                          Refresh
                        </button>
                        <button
                          type="button"
                          onClick={() => setLogsAppId(null)}
                          className="rounded border border-stone-700 px-2 py-0.5 text-xs text-stone-200 hover:bg-stone-800"
                        >
                          Close
                        </button>
                      </div>
                    </div>
                    <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap font-mono text-xs text-stone-200">
                      {logsLoading ? "Loading logs…" : logsText || "(no logs)"}
                    </pre>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
