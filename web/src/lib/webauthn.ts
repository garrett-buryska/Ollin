import type { AuthStatus, Member } from "../components/TwoFactorAuth";

export interface PasskeySummary {
  id: string;
  label: string;
  created_at: string;
  last_used_at?: string;
}

interface RegisterBeginResponse {
  challenge_id: string;
  publicKey: {
    challenge: string;
    rp: PublicKeyCredentialRpEntity;
    user: {
      id: string;
      name: string;
      displayName: string;
    };
    pubKeyCredParams: PublicKeyCredentialParameters[];
    timeout?: number;
    excludeCredentials?: Array<{
      type: PublicKeyCredentialType;
      id: string;
      transports?: AuthenticatorTransport[];
    }>;
    authenticatorSelection?: AuthenticatorSelectionCriteria;
    attestation?: AttestationConveyancePreference;
  };
}

interface LoginBeginResponse {
  challenge_id: string;
  publicKey: {
    challenge: string;
    timeout?: number;
    rpId?: string;
    allowCredentials?: Array<{
      type: PublicKeyCredentialType;
      id: string;
      transports?: AuthenticatorTransport[];
    }>;
    userVerification?: UserVerificationRequirement;
  };
}

export function base64urlToBuffer(b64url: string): ArrayBuffer {
  const padded = b64url.replace(/-/g, "+").replace(/_/g, "/");
  const padLen = (4 - (padded.length % 4)) % 4;
  const binary = atob(padded + "=".repeat(padLen));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes.buffer;
}

export function bufferToBase64url(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export async function requestJSON<T>(url: string, init: RequestInit, fallbackError: string): Promise<T> {
  const res = await fetch(url, {
    credentials: "same-origin",
    ...init,
  });
  if (!res.ok) {
    const body = (await res.json().catch(() => ({}))) as { error?: string };
    throw new Error(body.error ?? fallbackError);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

export async function listPasskeys(): Promise<PasskeySummary[]> {
  const data = await requestJSON<{ passkeys: PasskeySummary[] }>(
    "/api/auth/passkeys",
    { method: "GET" },
    "Failed to load Passkeys",
  );
  return data.passkeys ?? [];
}

export async function deletePasskey(id: string): Promise<void> {
  await requestJSON<void>(
    `/api/auth/passkeys/${encodeURIComponent(id)}`,
    { method: "DELETE" },
    "Failed to remove Passkey",
  );
}

export async function registerPasskey(label: string): Promise<PasskeySummary> {
  if (!navigator.credentials?.create) {
    throw new Error("Passkeys are not supported in this browser");
  }

  const begin = await requestJSON<RegisterBeginResponse>(
    "/api/auth/passkeys/register/begin",
    { method: "POST" },
    "Failed to start Passkey registration",
  );

  const publicKey: PublicKeyCredentialCreationOptions = {
    ...begin.publicKey,
    challenge: base64urlToBuffer(begin.publicKey.challenge),
    user: {
      ...begin.publicKey.user,
      id: base64urlToBuffer(begin.publicKey.user.id),
    },
    excludeCredentials: begin.publicKey.excludeCredentials?.map((c) => ({
      ...c,
      id: base64urlToBuffer(c.id),
    })),
  };

  const cred = (await navigator.credentials.create({ publicKey })) as PublicKeyCredential | null;
  if (!cred) {
    throw new Error("Passkey registration was cancelled");
  }

  const attestation = cred.response as AuthenticatorAttestationResponse & {
    getTransports?: () => AuthenticatorTransport[];
  };

  return requestJSON<PasskeySummary>(
    "/api/auth/passkeys/register/finish",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        challenge_id: begin.challenge_id,
        label,
        credential: {
          id: cred.id,
          rawId: bufferToBase64url(cred.rawId),
          type: cred.type,
          response: {
            clientDataJSON: bufferToBase64url(attestation.clientDataJSON),
            attestationObject: bufferToBase64url(attestation.attestationObject),
            transports: attestation.getTransports ? attestation.getTransports() : undefined,
          },
        },
      }),
    },
    "Failed to complete Passkey registration",
  );
}

export async function loginWithPasskey(): Promise<{ status: AuthStatus; member: Member }> {
  if (!navigator.credentials?.get) {
    throw new Error("Passkeys are not supported in this browser");
  }

  const begin = await requestJSON<LoginBeginResponse>(
    "/api/auth/passkeys/login/begin",
    { method: "POST" },
    "Failed to start Passkey sign in",
  );

  const publicKey: PublicKeyCredentialRequestOptions = {
    ...begin.publicKey,
    challenge: base64urlToBuffer(begin.publicKey.challenge),
    allowCredentials: begin.publicKey.allowCredentials?.map((c) => ({
      ...c,
      id: base64urlToBuffer(c.id),
    })),
  };

  const cred = (await navigator.credentials.get({ publicKey })) as PublicKeyCredential | null;
  if (!cred) {
    throw new Error("Passkey sign in was cancelled");
  }

  const assertion = cred.response as AuthenticatorAssertionResponse;

  return requestJSON<{ status: AuthStatus; member: Member }>(
    "/api/auth/passkeys/login/finish",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        challenge_id: begin.challenge_id,
        credential: {
          id: cred.id,
          rawId: bufferToBase64url(cred.rawId),
          type: cred.type,
          response: {
            clientDataJSON: bufferToBase64url(assertion.clientDataJSON),
            authenticatorData: bufferToBase64url(assertion.authenticatorData),
            signature: bufferToBase64url(assertion.signature),
            userHandle: assertion.userHandle ? bufferToBase64url(assertion.userHandle) : undefined,
          },
        },
      }),
    },
    "Passkey sign in failed",
  );
}
