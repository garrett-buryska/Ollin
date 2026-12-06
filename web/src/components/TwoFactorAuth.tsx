import { FormEvent, useEffect, useState } from "react";
import { registerPasskey, requestJSON } from "../lib/webauthn";
import { PasskeySettingsCard } from "./PasskeySettings";

export interface Member {
  id: string;
  username: string;
  role: "admin" | "member";
}

export type AuthStatus = "authenticated" | "totp_enroll_required" | "totp_verify_required";

interface TotpSetupData {
  secret: string;
  otpauth_url: string;
  qr_data_url: string;
}

async function postJSON<T>(url: string, body: unknown, fallbackError: string): Promise<T> {
  return requestJSON<T>(
    url,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
    fallbackError,
  );
}

function TotpQrCard({ setup, alt }: { setup: TotpSetupData; alt: string }) {
  return (
    <div className="flex flex-col items-center gap-3 rounded-xl border border-stone-200 bg-stone-50 p-4">
      <img
        src={setup.qr_data_url}
        alt={alt}
        className="h-44 w-44 rounded-lg border border-stone-200 bg-white p-1"
      />
      <div className="text-center">
        <p className="text-xs text-stone-500">Manual setup key</p>
        <code className="mt-0.5 block break-all font-mono text-xs font-medium text-stone-800">
          {setup.secret}
        </code>
      </div>
    </div>
  );
}

export function RecoveryCodesPanel({
  codes,
  title,
  description,
  actionLabel,
  onContinue,
}: {
  codes: string[];
  title: string;
  description: string;
  actionLabel: string;
  onContinue: () => void;
}) {
  return (
    <div className="space-y-4">
      <div>
        <h2 className="text-lg font-semibold text-stone-900">{title}</h2>
        <p className="mt-1 text-sm text-stone-600">{description}</p>
      </div>

      <ul className="grid grid-cols-2 gap-2 rounded-xl border border-stone-200 bg-stone-50 p-4 font-mono text-sm text-stone-900">
        {codes.map((code) => (
          <li key={code} className="rounded border border-stone-200 bg-white px-2.5 py-1.5 text-center">
            {code}
          </li>
        ))}
      </ul>

      <button
        type="button"
        onClick={onContinue}
        className="w-full rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800"
      >
        {actionLabel}
      </button>
    </div>
  );
}

export function TotpEnrollmentScreen({
  member,
  onComplete,
  onLogout,
}: {
  member: Member;
  onComplete: (member: Member) => void;
  onLogout: () => void;
}) {
  const [setup, setSetup] = useState<TotpSetupData | null>(null);
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [enrolledMember, setEnrolledMember] = useState<Member>(member);
  const [passkeyPrompting, setPasskeyPrompting] = useState(false);
  const [passkeyDone, setPasskeyDone] = useState(false);
  const [passkeyError, setPasskeyError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    fetch("/api/auth/totp/enroll/setup", {
      method: "POST",
      credentials: "same-origin",
    })
      .then(async (res) => {
        if (!active) return;
        if (!res.ok) {
          const body = (await res.json().catch(() => ({}))) as { error?: string };
          setError(body.error ?? "Failed to initialize 2FA setup");
          return;
        }
        setSetup((await res.json()) as TotpSetupData);
      })
      .catch(() => {
        if (active) setError("Unable to reach server");
      });
    return () => {
      active = false;
    };
  }, []);

  async function handleVerify(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const data = await postJSON<{ member: Member; recovery_codes: string[] }>(
        "/api/auth/totp/enroll/verify",
        { code },
        "Verification failed",
      );
      setEnrolledMember(data.member);
      setRecoveryCodes(data.recovery_codes);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <main className="flex min-h-screen items-center justify-center bg-stone-50 px-4 py-8">
      <section className="w-full max-w-md rounded-2xl border border-stone-200 bg-white p-8 shadow-sm">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-stone-900">
              Set up Two-Factor Authentication
            </h1>
            <p className="mt-1 text-sm text-stone-600">
              2FA is required for {member.username}. Scan the offline QR code with your authenticator app.
            </p>
          </div>
          <button
            type="button"
            onClick={onLogout}
            className="shrink-0 rounded-lg border border-stone-300 px-2.5 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
          >
            Sign out
          </button>
        </div>

        {recoveryCodes ? (
          <div className="mt-6 space-y-4">
            <RecoveryCodesPanel
              codes={recoveryCodes}
              title="Save your backup recovery codes"
              description="Each code works once if you lose access to your authenticator app. Store them somewhere safe."
              actionLabel="Continue to Ollin"
              onContinue={() => onComplete(enrolledMember)}
            />
            <div className="rounded-xl border border-stone-200 bg-stone-50 p-4">
              <p className="text-xs font-medium text-stone-700">Optional: Add a Passkey for passwordless sign-in</p>
              {passkeyDone ? (
                <p className="mt-2 text-xs font-medium text-emerald-700">Passkey registered.</p>
              ) : (
                <div className="mt-2 space-y-2">
                  {passkeyError && (
                    <p role="alert" className="text-xs text-red-700">
                      {passkeyError}
                    </p>
                  )}
                  <button
                    type="button"
                    disabled={passkeyPrompting}
                    onClick={async () => {
                      setPasskeyError(null);
                      setPasskeyPrompting(true);
                      try {
                        await registerPasskey(`${enrolledMember.username}'s Passkey`);
                        setPasskeyDone(true);
                      } catch (err) {
                        setPasskeyError(err instanceof Error ? err.message : "Passkey registration failed");
                      } finally {
                        setPasskeyPrompting(false);
                      }
                    }}
                    className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
                  >
                    {passkeyPrompting ? "Waiting for Passkey…" : "Register a Passkey (optional)"}
                  </button>
                </div>
              )}
            </div>
          </div>
        ) : (
          <form onSubmit={handleVerify} className="mt-6 space-y-5">
            {setup && <TotpQrCard setup={setup} alt="TOTP QR Code" />}

            <div>
              <label htmlFor="enroll-code" className="block text-sm font-medium text-stone-700">
                Verification code
              </label>
              <input
                id="enroll-code"
                name="code"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                required
                value={code}
                onChange={(e) => setCode(e.target.value)}
                placeholder="123456"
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
              disabled={submitting || !setup}
              className="w-full rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
            >
              {submitting ? "Verifying…" : "Verify & Enable 2FA"}
            </button>
          </form>
        )}
      </section>
    </main>
  );
}

export function TotpVerifyScreen({
  member,
  onVerified,
  onLogout,
}: {
  member: Member;
  onVerified: (member: Member) => void;
  onLogout: () => void;
}) {
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const data = await postJSON<{ member: Member }>(
        "/api/auth/totp/verify",
        { code },
        "Verification failed",
      );
      onVerified(data.member);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <main className="flex min-h-screen items-center justify-center bg-stone-50 px-4">
      <section className="w-full max-w-sm rounded-2xl border border-stone-200 bg-white p-8 shadow-sm">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-stone-900">Two-Factor Verification</h1>
            <p className="mt-1 text-sm text-stone-600">
              Signing in as {member.username}. Enter an authenticator code or backup recovery code.
            </p>
          </div>
          <button
            type="button"
            onClick={onLogout}
            className="shrink-0 rounded-lg border border-stone-300 px-2.5 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
          >
            Sign out
          </button>
        </div>

        <form onSubmit={handleSubmit} className="mt-6 space-y-4">
          <div>
            <label htmlFor="verify-code" className="block text-sm font-medium text-stone-700">
              Verification or backup code
            </label>
            <input
              id="verify-code"
              name="code"
              type="text"
              autoComplete="one-time-code"
              required
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="123456 or AAAAA-11111"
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
            {submitting ? "Verifying…" : "Verify"}
          </button>
        </form>
      </section>
    </main>
  );
}

export function SecuritySettingsView({ onBack }: { onBack: () => void }) {
  const [password, setPassword] = useState("");
  const [setup, setSetup] = useState<TotpSetupData | null>(null);
  const [code, setCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [revokingSessions, setRevokingSessions] = useState(false);
  const [sessionsMessage, setSessionsMessage] = useState<string | null>(null);
  const [sessionsError, setSessionsError] = useState<string | null>(null);

  async function handleRevokeOtherSessions() {
    setSessionsError(null);
    setSessionsMessage(null);
    setRevokingSessions(true);
    try {
      const data = await postJSON<{ revoked_count: number }>(
        "/api/auth/sessions/revoke-others",
        {},
        "Failed to revoke other sessions",
      );
      setSessionsMessage(
        data.revoked_count === 0
          ? "No other active sessions found."
          : `Signed out ${data.revoked_count} other session${data.revoked_count === 1 ? "" : "s"}.`,
      );
    } catch (err) {
      setSessionsError(err instanceof Error ? err.message : "Unable to reach server");
    } finally {
      setRevokingSessions(false);
    }
  }

  async function handleStartRotate(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      setSetup(
        await postJSON<TotpSetupData>(
          "/api/auth/totp/rotate/setup",
          { password },
          "Re-authentication failed",
        ),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleConfirmRotate(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const data = await postJSON<{ recovery_codes: string[] }>(
        "/api/auth/totp/rotate/confirm",
        { password, code },
        "Rotation failed",
      );
      setRecoveryCodes(data.recovery_codes);
      setSetup(null);
      setPassword("");
      setCode("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to reach server");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="max-w-lg space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Security Settings</h1>
        <button
          type="button"
          onClick={onBack}
          className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
        >
          Back to Home
        </button>
      </div>

      <PasskeySettingsCard />

      <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
        <h2 className="text-lg font-medium text-stone-900">Active Sessions</h2>
        <p className="mt-1 text-sm text-stone-600">
          Sign out all other browsers or devices where your account is currently signed in.
        </p>
        {sessionsError && (
          <p role="alert" className="mt-3 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {sessionsError}
          </p>
        )}
        {sessionsMessage && (
          <p className="mt-3 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-800">
            {sessionsMessage}
          </p>
        )}
        <button
          type="button"
          onClick={handleRevokeOtherSessions}
          disabled={revokingSessions}
          className="mt-4 rounded-lg border border-stone-300 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-100 disabled:opacity-50"
        >
          {revokingSessions ? "Signing out…" : "Sign out other sessions"}
        </button>
      </section>

      <section className="rounded-2xl border border-stone-200 bg-white p-6 shadow-sm">
        {recoveryCodes ? (
          <RecoveryCodesPanel
            codes={recoveryCodes}
            title="New backup recovery codes"
            description="Your TOTP secret has been rotated and previous backup codes are invalidated. Save these new codes."
            actionLabel="Done"
            onContinue={() => setRecoveryCodes(null)}
          />
        ) : !setup ? (
          <form onSubmit={handleStartRotate} className="space-y-4">
            <div>
              <h2 className="text-lg font-medium text-stone-900">Rotate TOTP Secret</h2>
              <p className="mt-1 text-sm text-stone-600">
                Re-enter your current password to generate a new 2FA secret and recovery codes.
              </p>
            </div>

            <div>
              <label htmlFor="rotate-password" className="block text-sm font-medium text-stone-700">
                Current password
              </label>
              <input
                id="rotate-password"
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
              disabled={submitting}
              className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
            >
              {submitting ? "Checking…" : "Continue to Rotate 2FA"}
            </button>
          </form>
        ) : (
          <form onSubmit={handleConfirmRotate} className="space-y-4">
            <div>
              <h2 className="text-lg font-medium text-stone-900">Confirm New Authenticator</h2>
              <p className="mt-1 text-sm text-stone-600">
                Scan the new offline QR code and enter a verification code from your authenticator app.
              </p>
            </div>

            <TotpQrCard setup={setup} alt="New TOTP QR Code" />

            <div>
              <label htmlFor="rotate-code" className="block text-sm font-medium text-stone-700">
                New verification code
              </label>
              <input
                id="rotate-code"
                name="code"
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                required
                value={code}
                onChange={(e) => setCode(e.target.value)}
                placeholder="123456"
                className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            </div>

            {error && (
              <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
                {error}
              </p>
            )}

            <div className="flex gap-3">
              <button
                type="submit"
                disabled={submitting}
                className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
              >
                {submitting ? "Rotating…" : "Confirm Rotation"}
              </button>
              <button
                type="button"
                onClick={() => {
                  setSetup(null);
                  setCode("");
                  setError(null);
                }}
                className="rounded-lg border border-stone-300 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-100"
              >
                Cancel
              </button>
            </div>
          </form>
        )}
      </section>
    </div>
  );
}
