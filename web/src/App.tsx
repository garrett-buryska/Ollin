import { FormEvent, useEffect, useState } from "react";
import "./launcher/index";
import { validateRedirectUrl } from "./lib/redirect";
import { loginWithPasskey } from "./lib/webauthn";
import { HouseholdAdmin } from "./components/HouseholdAdmin";
import { InviteOnboarding } from "./components/InviteOnboarding";
import { AuditLogView } from "./components/AuditLogView";
import { AppsAdmin, AttachedApp } from "./components/AppsAdmin";
import {
  AuthStatus,
  Member,
  SecuritySettingsView,
  TotpEnrollmentScreen,
  TotpVerifyScreen,
} from "./components/TwoFactorAuth";

export default function App() {
  const [member, setMember] = useState<Member | null>(null);
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null);
  const [view, setView] = useState<"home" | "apps" | "security" | "household" | "audit">("home");
  const [launcherApps, setLauncherApps] = useState<AttachedApp[]>([]);
  const [inviteToken, setInviteToken] = useState<string | null>(() => {
    const match = window.location.pathname.match(/^\/invite\/([^/]+)$/);
    return match ? decodeURIComponent(match[1]) : null;
  });
  const [redirectTarget] = useState<string | null>(() => {
    const raw = new URLSearchParams(window.location.search).get("redirect");
    return validateRedirectUrl(raw, window.location.origin);
  });
  const [checkingSession, setCheckingSession] = useState(true);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [passkeySubmitting, setPasskeySubmitting] = useState(false);
  const [showInviteCodeForm, setShowInviteCodeForm] = useState(false);
  const [inviteCodeInput, setInviteCodeInput] = useState("");

  function applyAuthOrRedirect(nextMember: Member, status: AuthStatus = "authenticated"): boolean {
    if (status === "authenticated" && redirectTarget) {
      window.location.assign(redirectTarget);
      return true;
    }
    setMember(nextMember);
    setAuthStatus(status);
    return false;
  }

  useEffect(() => {
    let active = true;
    fetch("/api/auth/me", { credentials: "same-origin" })
      .then(async (res) => {
        if (!active) return;
        if (res.ok) {
          const data = (await res.json()) as { member: Member; status?: AuthStatus };
          applyAuthOrRedirect(data.member, data.status ?? "authenticated");
        }
      })
      .catch(() => {
        // Network error leaves member null so login form is shown.
      })
      .finally(() => {
        if (active) setCheckingSession(false);
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!member || (authStatus && authStatus !== "authenticated") || view !== "home") {
      return;
    }
    let active = true;
    Promise.resolve(fetch("/api/apps", { credentials: "same-origin" }))
      .then(async (res) => {
        if (!active || !res?.ok) return;
        const data = (await res.json()) as { apps?: AttachedApp[] };
        if (active && Array.isArray(data.apps)) {
          setLauncherApps(data.apps);
        }
      })
      .catch(() => {
        // Ignore transient launcher fetch errors.
      });
    return () => {
      active = false;
    };
  }, [member, authStatus, view]);

  async function handleLogin(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const res = await fetch("/api/auth/login", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username, password }),
      });
      if (!res.ok) {
        const body = (await res.json().catch(() => ({}))) as { error?: string };
        setError(body.error ?? "Sign in failed");
        return;
      }
      const data = (await res.json()) as { member: Member; status?: AuthStatus };
      if (applyAuthOrRedirect(data.member, data.status ?? "authenticated")) {
        return;
      }
      setView("home");
      setPassword("");
    } catch {
      setError("Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  async function handlePasskeyLogin() {
    setError(null);
    setPasskeySubmitting(true);
    try {
      const data = await loginWithPasskey();
      if (applyAuthOrRedirect(data.member, data.status ?? "authenticated")) {
        return;
      }
      setView("home");
      setPassword("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey sign in failed");
    } finally {
      setPasskeySubmitting(false);
    }
  }

  async function handleLogout() {
    await fetch("/api/auth/logout", {
      method: "POST",
      credentials: "same-origin",
    });
    setMember(null);
    setAuthStatus(null);
    setView("home");
    setUsername("");
    setPassword("");
  }

  if (checkingSession) {
    return (
      <main className="flex min-h-screen items-center justify-center bg-stone-50 text-stone-600">
        <p className="text-sm">Loading Ollin…</p>
      </main>
    );
  }

  if (!member) {
    if (inviteToken) {
      return (
        <InviteOnboarding
          token={inviteToken}
          onAccepted={(newMember, status) => {
            setMember(newMember);
            setAuthStatus(status);
            setInviteToken(null);
          }}
          onCancel={() => {
            window.history.replaceState({}, "", "/");
            setInviteToken(null);
          }}
        />
      );
    }

    return (
      <main className="flex min-h-screen items-center justify-center bg-stone-50 px-4">
        <section className="w-full max-w-sm rounded-2xl border border-stone-200 bg-white p-8 shadow-sm">
          <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Ollin</h1>
          <p className="mt-1 text-sm text-stone-600">Sign in to your Household homeserver</p>

          <form onSubmit={handleLogin} className="mt-6 space-y-4">
            <div>
              <label htmlFor="username" className="block text-sm font-medium text-stone-700">
                Username
              </label>
              <input
                id="username"
                name="username"
                type="text"
                autoComplete="username"
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            </div>

            <div>
              <label htmlFor="password" className="block text-sm font-medium text-stone-700">
                Password
              </label>
              <input
                id="password"
                name="password"
                type="password"
                autoComplete="current-password"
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
              disabled={submitting || passkeySubmitting}
              className="w-full rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
            >
              {submitting ? "Signing in…" : "Sign in"}
            </button>
          </form>

          <div className="mt-4 flex items-center gap-3">
            <div className="h-px flex-1 bg-stone-200" />
            <span className="text-xs text-stone-400">or</span>
            <div className="h-px flex-1 bg-stone-200" />
          </div>

          <button
            type="button"
            onClick={handlePasskeyLogin}
            disabled={submitting || passkeySubmitting}
            className="mt-4 w-full rounded-lg border border-stone-300 bg-white px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50 disabled:opacity-50"
          >
            {passkeySubmitting ? "Waiting for Passkey…" : "Sign in with Passkey"}
          </button>

          <div className="mt-4 text-center">
            <button
              type="button"
              onClick={() => {
                setShowInviteCodeForm((prev) => !prev);
                setError(null);
              }}
              className="text-xs font-medium text-stone-600 underline hover:text-stone-900"
            >
              {showInviteCodeForm ? "Hide invite code form" : "Have an invite code?"}
            </button>
          </div>

          {showInviteCodeForm && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const raw = inviteCodeInput.trim();
                if (!raw) return;
                const urlMatch = raw.match(/\/invite\/([^/?#]+)/);
                const extracted = urlMatch ? decodeURIComponent(urlMatch[1]) : raw;
                setInviteToken(extracted);
                setInviteCodeInput("");
                setShowInviteCodeForm(false);
              }}
              className="mt-3 space-y-2 rounded-xl border border-stone-200 bg-stone-50 p-3"
            >
              <label htmlFor="manual-invite-code" className="block text-xs font-medium text-stone-700">
                Invite code or link
              </label>
              <div className="flex gap-2">
                <input
                  id="manual-invite-code"
                  type="text"
                  required
                  value={inviteCodeInput}
                  onChange={(e) => setInviteCodeInput(e.target.value)}
                  placeholder="Paste invite code or /invite/..."
                  className="min-w-0 flex-1 rounded-lg border border-stone-300 bg-white px-2.5 py-1.5 text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
                />
                <button
                  type="submit"
                  className="rounded-lg bg-stone-900 px-3 py-1.5 text-xs font-medium text-white hover:bg-stone-800"
                >
                  Continue
                </button>
              </div>
            </form>
          )}
        </section>
      </main>
    );
  }

  if (authStatus === "totp_enroll_required") {
    return (
      <TotpEnrollmentScreen
        member={member}
        onComplete={(enrolled) => {
          applyAuthOrRedirect(enrolled, "authenticated");
        }}
        onLogout={handleLogout}
      />
    );
  }

  if (authStatus === "totp_verify_required") {
    return (
      <TotpVerifyScreen
        member={member}
        onVerified={(verified) => {
          applyAuthOrRedirect(verified, "authenticated");
        }}
        onLogout={handleLogout}
      />
    );
  }

  return (
    <div className="min-h-screen bg-stone-50 text-stone-900">
      <header className="border-b border-stone-200 bg-white">
        <div className="mx-auto flex max-w-5xl items-center justify-between px-6 py-4">
          <div className="flex items-center gap-3">
            <span className="text-lg font-semibold tracking-tight">Ollin</span>
            <span className="rounded-full bg-stone-100 px-2.5 py-0.5 text-xs font-medium text-stone-700">
              Household
            </span>
          </div>
          <div className="flex items-center gap-4">
            <span className="text-sm text-stone-600">
              {member.username} ({member.role})
            </span>
            <button
              type="button"
              onClick={() => setView("audit")}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
            >
              Audit Log
            </button>
            {member.role === "admin" && (
              <button
                type="button"
                onClick={() => setView("apps")}
                className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
              >
                Apps
              </button>
            )}
            {member.role === "admin" && (
              <button
                type="button"
                onClick={() => setView("household")}
                className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
              >
                Invites & Members
              </button>
            )}
            <button
              type="button"
              onClick={() => setView("security")}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
            >
              Security settings
            </button>
            <button
              type="button"
              onClick={handleLogout}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
            >
              Sign out
            </button>
            <ollin-app-launcher theme="light" />
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-5xl px-6 py-10">
        {inviteToken ? (
          <div className="mx-auto max-w-md rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
            <h1 className="text-lg font-semibold text-stone-900">Invite link opened</h1>
            <p className="mt-2 text-sm text-stone-600">
              You are currently signed in as <span className="font-medium">{member.username}</span>. Sign out to
              accept this Invite with a new Member account, or return home.
            </p>
            <div className="mt-4 flex gap-3">
              <button
                type="button"
                onClick={handleLogout}
                className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800"
              >
                Sign out to continue
              </button>
              <button
                type="button"
                onClick={() => {
                  window.history.replaceState({}, "", "/");
                  setInviteToken(null);
                }}
                className="rounded-lg border border-stone-300 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50"
              >
                Return home
              </button>
            </div>
          </div>
        ) : view === "apps" && member.role === "admin" ? (
          <AppsAdmin onBack={() => setView("home")} />
        ) : view === "household" && member.role === "admin" ? (
          <HouseholdAdmin currentMemberId={member.id} onBack={() => setView("home")} />
        ) : view === "audit" ? (
          <AuditLogView currentMemberRole={member.role} onBack={() => setView("home")} />
        ) : view === "security" ? (
          <SecuritySettingsView onBack={() => setView("home")} />
        ) : (
          <HomeHub member={member} apps={launcherApps} onNavigate={setView} />
        )}
      </main>
    </div>
  );
}

type HomeView = "home" | "apps" | "security" | "household" | "audit";

function AppIcon({ name, iconUrl }: { name: string; iconUrl?: string }) {
  const [failed, setFailed] = useState(false);
  const src = (iconUrl ?? "").trim();
  const initial = name.trim().charAt(0).toUpperCase() || "?";

  if (!src || failed) {
    return (
      <span
        aria-hidden="true"
        className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-stone-100 text-sm font-semibold text-stone-700"
      >
        {initial}
      </span>
    );
  }

  return (
    <img
      src={src}
      alt=""
      onError={() => setFailed(true)}
      className="h-10 w-10 shrink-0 rounded-xl border border-stone-200 bg-white object-contain p-1"
    />
  );
}

function HomeHub({
  member,
  apps,
  onNavigate,
}: {
  member: Member;
  apps: AttachedApp[];
  onNavigate: (view: HomeView) => void;
}) {
  const coreFeatures: Array<{
    title: string;
    description: string;
    actionLabel: string;
    view: HomeView;
  }> = [
    {
      title: "Security Settings",
      description: "Manage Passkeys, 2FA, and active sessions.",
      actionLabel: "Open settings",
      view: "security",
    },
    ...(member.role === "admin"
      ? [
          {
            title: "Apps",
            description: "Browse the Catalog, attach Apps, and manage running containers.",
            actionLabel: "Manage apps",
            view: "apps" as const,
          },
          {
            title: "Household",
            description: "Invite new Members and manage Household accounts.",
            actionLabel: "Manage household",
            view: "household" as const,
          },
          {
            title: "Audit Log",
            description: "Review security actions and Household activity.",
            actionLabel: "View audit",
            view: "audit" as const,
          },
        ]
      : []),
  ];

  return (
    <div className="space-y-10">
      <div>
        <h1 className="text-2xl font-semibold tracking-tight">Welcome, {member.username}</h1>
        <p className="mt-2 text-sm text-stone-600">
          Your Household homeserver is ready. Launch attached Apps or manage Ollin Core below.
        </p>
      </div>

      <section aria-labelledby="home-apps-heading">
        <h2 id="home-apps-heading" className="text-sm font-semibold uppercase tracking-wide text-stone-500">
          Apps
        </h2>
        <div className="mt-3 grid gap-4 sm:grid-cols-2">
          {apps.length > 0 ? (
            apps.map((app) => (
              <a
                key={app.id}
                href={app.url}
                className="flex items-start gap-4 rounded-xl border border-stone-200 bg-white p-5 text-left transition-colors hover:border-stone-400"
              >
                <AppIcon name={app.name} iconUrl={app.icon_url ?? app.icon} />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center justify-between gap-2">
                    <h3 className="truncate font-medium text-stone-900">{app.name}</h3>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {app.version && (
                        <span className="rounded-full bg-stone-100 px-2 py-0.5 text-xs font-medium text-stone-600">
                          v{app.version}
                        </span>
                      )}
                      <span className="rounded-full bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700">
                        {app.status}
                      </span>
                    </div>
                  </div>
                  <p className="mt-1 text-sm text-stone-600">{app.description || app.url}</p>
                </div>
              </a>
            ))
          ) : (
            <div className="rounded-xl border border-dashed border-stone-300 bg-white p-5 sm:col-span-2">
              <h3 className="font-medium text-stone-900">No running Apps yet</h3>
              <p className="mt-1 text-sm text-stone-500">
                Attached Household Apps will appear here and in the App Launcher.
              </p>
            </div>
          )}
        </div>
      </section>

      <section aria-labelledby="home-core-heading">
        <h2 id="home-core-heading" className="text-sm font-semibold uppercase tracking-wide text-stone-500">
          Ollin Core
        </h2>
        <div className="mt-3 grid gap-4 sm:grid-cols-2">
          {coreFeatures.map((feature) => (
            <div
              key={feature.view}
              className="flex flex-col justify-between rounded-xl border border-stone-200 bg-white p-5"
            >
              <div>
                <h3 className="font-medium text-stone-900">{feature.title}</h3>
                <p className="mt-1 text-sm text-stone-600">{feature.description}</p>
              </div>
              <div className="mt-4">
                <button
                  type="button"
                  onClick={() => onNavigate(feature.view)}
                  className="rounded-lg border border-stone-300 px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
                >
                  {feature.actionLabel}
                </button>
              </div>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
