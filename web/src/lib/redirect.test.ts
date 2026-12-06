import { describe, expect, it } from "vitest";
import { validateRedirectUrl } from "./redirect";

describe("validateRedirectUrl", () => {
  it("allows a subdomain URL under the same parent DOMAIN", () => {
    expect(
      validateRedirectUrl(
        "https://notes.example.com/notes/123?tab=edit",
        "https://ollin.example.com",
      ),
    ).toBe("https://notes.example.com/notes/123?tab=edit");
  });

  it("allows localhost subdomains with ports in local dev", () => {
    expect(
      validateRedirectUrl("http://notes.localhost:8080/board", "http://ollin.localhost:8080"),
    ).toBe("http://notes.localhost:8080/board");
    expect(
      validateRedirectUrl("http://calendar.localhost:3000/", "http://localhost:3000"),
    ).toBe("http://calendar.localhost:3000/");
  });

  it("allows nested subdomains and same-origin relative paths", () => {
    expect(
      validateRedirectUrl("https://app.notes.example.com/path", "https://ollin.example.com"),
    ).toBe("https://app.notes.example.com/path");
    expect(validateRedirectUrl("/notes?id=1", "https://ollin.example.com")).toBe(
      "https://ollin.example.com/notes?id=1",
    );
  });

  it("rejects off-domain and lookalike URLs", () => {
    expect(validateRedirectUrl("https://evil.com/phish", "https://ollin.example.com")).toBeNull();
    expect(validateRedirectUrl("https://notexample.com/", "https://ollin.example.com")).toBeNull();
    expect(
      validateRedirectUrl("https://example.com.evil.com/", "https://ollin.example.com"),
    ).toBeNull();
    expect(validateRedirectUrl("//evil.com/phish", "https://ollin.example.com")).toBeNull();
    expect(
      validateRedirectUrl("http://notes.localhost:8080/", "https://ollin.example.com"),
    ).toBeNull();
  });

  it("rejects unsafe protocols, scheme downgrades, userinfo, and empty values", () => {
    expect(validateRedirectUrl("javascript:alert(1)", "https://ollin.example.com")).toBeNull();
    expect(
      validateRedirectUrl("data:text/html,<script>alert(1)</script>", "https://ollin.example.com"),
    ).toBeNull();
    expect(
      validateRedirectUrl("http://notes.example.com/", "https://ollin.example.com"),
    ).toBeNull();
    expect(
      validateRedirectUrl("https://evil.com/", "https://ollin.com"),
    ).toBeNull();
    expect(
      validateRedirectUrl("https://notes.example.com@evil.com/", "https://ollin.example.com"),
    ).toBeNull();
    expect(validateRedirectUrl("", "https://ollin.example.com")).toBeNull();
    expect(validateRedirectUrl(null, "https://ollin.example.com")).toBeNull();
  });
});
