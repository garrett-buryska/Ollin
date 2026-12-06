/**
 * Validates a post-login redirect target against the current Ollin origin's domain.
 * Returns the normalized URL string if safe, or null if invalid or off-domain.
 */
export function validateRedirectUrl(rawRedirect: string | null | undefined, currentOrigin: string): string | null {
  if (!rawRedirect) {
    return null;
  }
  const trimmed = rawRedirect.trim();
  if (!trimmed) {
    return null;
  }

  let current: URL;
  try {
    current = new URL(currentOrigin);
  } catch {
    return null;
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed, current);
  } catch {
    return null;
  }

  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    return null;
  }
  if (current.protocol === "https:" && parsed.protocol !== "https:") {
    return null;
  }
  if (parsed.username !== "" || parsed.password !== "") {
    return null;
  }

  const baseHost = current.hostname.toLowerCase().replace(/\.$/, "");
  const ollinRemainder = baseHost.startsWith("ollin.") ? baseHost.slice("ollin.".length) : "";
  const domain =
    ollinRemainder === "localhost" || ollinRemainder.includes(".") ? ollinRemainder : baseHost;
  const targetHost = parsed.hostname.toLowerCase().replace(/\.$/, "");

  if (!domain || !targetHost) {
    return null;
  }
  if (targetHost !== domain && !targetHost.endsWith(`.${domain}`)) {
    return null;
  }

  return parsed.toString();
}
