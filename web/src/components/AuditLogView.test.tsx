import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AuditLogView } from "./AuditLogView";

const sampleEntries = [
  {
    id: "e1",
    created_at: "2026-06-10T12:00:00Z",
    actor_id: "u1",
    actor_username: "admin",
    category: "security",
    action: "auth.login.success",
    target_type: "member",
    target_id: "u1",
    target_label: "admin",
  },
  {
    id: "e2",
    created_at: "2026-06-10T11:00:00Z",
    actor_id: "u2",
    actor_username: "alice",
    category: "note",
    action: "note.updated",
    target_type: "note",
    target_id: "n1",
    target_label: "Family Grocery List",
    visibility: "household_edit",
  },
];

describe("AuditLogView", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("renders Admin full household audit log with category and actor filters", async () => {
    const fetchMock = vi.fn().mockImplementation(async (url: string) => {
      if (url.startsWith("/api/audit")) {
        return new Response(JSON.stringify({ entries: sampleEntries }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/admin/members") {
        return new Response(
          JSON.stringify({
            members: [
              { id: "u1", username: "admin", role: "admin" },
              { id: "u2", username: "alice", role: "member" },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response("{}", { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<AuditLogView currentMemberRole="admin" onBack={() => {}} />);

    expect(screen.getByText("Household Audit Log")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText("auth.login.success")).toBeInTheDocument();
      expect(screen.getByText("Family Grocery List")).toBeInTheDocument();
    });

    const user = userEvent.setup();
    await user.selectOptions(screen.getByLabelText("Category"), "note");
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("/api/audit?category=note"),
        expect.any(Object),
      );
    });

    await user.selectOptions(screen.getByLabelText("Member"), "u2");
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("actor_id=u2"),
        expect.any(Object),
      );
    });

    await user.type(screen.getByLabelText("Action"), "note.updated");
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("action=note.updated"),
        expect.any(Object),
      );
    });
  });

  it("renders Member view for own security events and shared-item edit history without Admin member filter", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ entries: [sampleEntries[1]] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<AuditLogView currentMemberRole="member" onBack={() => {}} />);

    expect(screen.getByText("Audit Log")).toBeInTheDocument();
    expect(screen.queryByLabelText("Member")).not.toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByText("note.updated")).toBeInTheDocument();
      expect(screen.getByText("Family Grocery List")).toBeInTheDocument();
    });
  });
});
