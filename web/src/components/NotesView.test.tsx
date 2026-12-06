import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { NotesView } from "./NotesView";

describe("NotesView", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("loads private notes, creates a new note, and saves it", async () => {
    const fetchMock = vi
      .fn()
      // GET /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-1",
                owner_id: "m-1",
                title: "Existing Note",
                body: "# Hello\n\nSome **bold** text.",
                visibility: "private",
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // POST /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            note: {
              id: "note-2",
              owner_id: "m-1",
              title: "Packing List",
              body: "- [ ] Passport",
              visibility: "private",
              created_at: "2026-12-05T12:05:00Z",
              updated_at: "2026-12-05T12:05:00Z",
            },
          }),
          { status: 201 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<NotesView />);

    expect(await screen.findByText("Existing Note")).toBeInTheDocument();
    expect(screen.getAllByText("Private").length).toBeGreaterThan(0);

    await user.click(screen.getByRole("button", { name: /new note/i }));
    const titleInput = screen.getByLabelText(/note title/i);
    await user.clear(titleInput);
    await user.type(titleInput, "Packing List");

    // Switch to Raw Markdown to enter checklist markdown directly and verify toggle
    await user.click(screen.getByRole("button", { name: /raw markdown/i }));
    const rawTextarea = screen.getByLabelText(/raw markdown/i);
    await user.clear(rawTextarea);
    await user.type(rawTextarea, "- [[ ] Passport");

    await user.click(screen.getByRole("button", { name: /save/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes",
        expect.objectContaining({
          method: "POST",
          credentials: "same-origin",
        }),
      );
    });
    expect(await screen.findByRole("button", { name: /packing list/i })).toBeInTheDocument();
  });

  it("round-trips Markdown between WYSIWYG editor and Raw Markdown view and updates note", async () => {
    const fetchMock = vi
      .fn()
      // GET /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-1",
                owner_id: "m-1",
                title: "Recipe",
                body: "## Ingredients\n\n* **Flour**\n* *Sugar*",
                visibility: "private",
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // PUT /api/notes/note-1
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            note: {
              id: "note-1",
              owner_id: "m-1",
              title: "Recipe Updated",
              body: "## Ingredients\n\n- **Flour**\n- *Sugar*\n- [ ] Bake",
              visibility: "private",
              created_at: "2026-12-05T12:00:00Z",
              updated_at: "2026-12-05T12:10:00Z",
            },
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<NotesView />);

    expect(await screen.findByDisplayValue("Recipe")).toBeInTheDocument();
    // Formatting toolbar buttons should be visible in WYSIWYG mode
    expect(screen.getByRole("button", { name: /^bold$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^italic$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^checklist$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^link$/i })).toBeInTheDocument();

    // Toggle to Raw Markdown and verify TipTap serialized the loaded Markdown
    await user.click(screen.getByRole("button", { name: /raw markdown/i }));
    const rawTextarea = screen.getByLabelText(/raw markdown/i) as HTMLTextAreaElement;
    expect(rawTextarea.value).toContain("## Ingredients");
    expect(rawTextarea.value).toContain("**Flour**");

    // Edit raw markdown and toggle back to Rich Text
    await user.clear(rawTextarea);
    await user.type(rawTextarea, "## Ingredients\n\n- **Flour**\n- *Sugar*\n- [[ ] Bake");
    await user.click(screen.getByRole("button", { name: /rich text/i }));

    // Toggle back to Raw Markdown again to confirm round-trip through TipTap
    await user.click(screen.getByRole("button", { name: /raw markdown/i }));
    expect((screen.getByLabelText(/raw markdown/i) as HTMLTextAreaElement).value).toContain("- [ ] Bake");

    const titleInput = screen.getByLabelText(/note title/i);
    await user.clear(titleInput);
    await user.type(titleInput, "Recipe Updated");
    await user.click(screen.getByRole("button", { name: /save/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes/note-1",
        expect.objectContaining({
          method: "PUT",
          credentials: "same-origin",
        }),
      );
    });
  });

  it("deletes a note only after confirmation", async () => {
    const fetchMock = vi
      .fn()
      // GET /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-1",
                owner_id: "m-1",
                title: "Temporary Note",
                body: "Delete me",
                visibility: "private",
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // DELETE /api/notes/note-1
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<NotesView />);

    expect(await screen.findByDisplayValue("Temporary Note")).toBeInTheDocument();

    // First click opens confirmation prompt; cancel aborts deletion
    await user.click(screen.getByRole("button", { name: /^delete$/i }));
    expect(screen.getByText(/delete this note/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /cancel/i }));
    expect(fetchMock).toHaveBeenCalledTimes(1);

    // Confirm deletion
    await user.click(screen.getByRole("button", { name: /^delete$/i }));
    await user.click(screen.getByRole("button", { name: /confirm delete/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes/note-1",
        expect.objectContaining({
          method: "DELETE",
          credentials: "same-origin",
        }),
      );
    });
    expect(screen.queryByRole("button", { name: /temporary note/i })).not.toBeInTheDocument();
  });

  it("enforces visibility permissions in the UI and allows owner to change visibility", async () => {
    const fetchMock = vi
      .fn()
      // GET /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-owned",
                owner_id: "m-2",
                owner_username: "bob",
                title: "My Note",
                body: "Owned by me",
                visibility: "private",
                tags: [],
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
              {
                id: "note-view",
                owner_id: "m-1",
                owner_username: "alice",
                title: "Alice View Note",
                body: "Read only for bob",
                visibility: "household_view",
                tags: ["info"],
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
              {
                id: "note-edit",
                owner_id: "m-1",
                owner_username: "alice",
                title: "Alice Edit Note",
                body: "Collaborative",
                visibility: "household_edit",
                tags: [],
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // PATCH /api/notes/note-owned/visibility
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            note: {
              id: "note-owned",
              owner_id: "m-2",
              owner_username: "bob",
              title: "My Note",
              body: "Owned by me",
              visibility: "household_view",
              tags: [],
              created_at: "2026-12-05T12:00:00Z",
              updated_at: "2026-12-05T12:05:00Z",
            },
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<NotesView currentMemberId="m-2" currentMemberRole="member" />);

    expect(await screen.findByDisplayValue("My Note")).toBeInTheDocument();

    // Owner can change visibility via selector
    const visSelect = screen.getByLabelText(/visibility/i);
    await user.selectOptions(visSelect, "household_view");
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes/note-owned/visibility",
        expect.objectContaining({
          method: "PATCH",
          credentials: "same-origin",
        }),
      );
    });

    // Switch to Alice's household_view note -> Read-only, no Save or Delete
    await user.click(screen.getByRole("button", { name: /alice view note/i }));
    expect(screen.getByText(/read-only/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^save$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^delete$/i })).not.toBeInTheDocument();

    // Switch to Alice's household_edit note -> Save is available, Delete & visibility selector are not
    await user.click(screen.getByRole("button", { name: /alice edit note/i }));
    expect(screen.getByRole("button", { name: /^save$/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^delete$/i })).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/visibility/i)).not.toBeInTheDocument();
  });

  it("supports adding/removing tags, filtering by tag, and full-text search", async () => {
    const fetchMock = vi
      .fn()
      // Initial GET /api/notes
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-1",
                owner_id: "m-1",
                owner_username: "alice",
                title: "Groceries",
                body: "Milk",
                visibility: "household_edit",
                tags: ["food", "weekly"],
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:00:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // PUT /api/notes/note-1 after tag edits
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            note: {
              id: "note-1",
              owner_id: "m-1",
              owner_username: "alice",
              title: "Groceries",
              body: "Milk",
              visibility: "household_edit",
              tags: ["weekly", "errands"],
              created_at: "2026-12-05T12:00:00Z",
              updated_at: "2026-12-05T12:05:00Z",
            },
          }),
          { status: 200 },
        ),
      )
      // GET /api/notes?tag=weekly
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [
              {
                id: "note-1",
                owner_id: "m-1",
                owner_username: "alice",
                title: "Groceries",
                body: "Milk",
                visibility: "household_edit",
                tags: ["weekly", "errands"],
                created_at: "2026-12-05T12:00:00Z",
                updated_at: "2026-12-05T12:05:00Z",
              },
            ],
          }),
          { status: 200 },
        ),
      )
      // GET /api/notes?q=milk&tag=weekly
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            notes: [],
          }),
          { status: 200 },
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(<NotesView currentMemberId="m-1" currentMemberRole="admin" />);

    expect(await screen.findByDisplayValue("Groceries")).toBeInTheDocument();

    // Remove "food" tag and add "errands" tag, then save
    await user.click(screen.getByRole("button", { name: /remove tag food/i }));
    const tagInput = screen.getByLabelText(/add tag/i);
    await user.type(tagInput, "errands{enter}");
    await user.click(screen.getByRole("button", { name: /^save$/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes/note-1",
        expect.objectContaining({
          method: "PUT",
          body: expect.stringContaining('"tags":["weekly","errands"]'),
        }),
      );
    });

    // Filter by tag "weekly"
    await user.click(screen.getByRole("button", { name: /filter by tag weekly/i }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes?tag=weekly",
        expect.objectContaining({ credentials: "same-origin" }),
      );
    });

    // Search notes
    const searchInput = screen.getByLabelText(/search notes/i);
    await user.type(searchInput, "milk");
    await user.click(screen.getByRole("button", { name: /^search$/i }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/notes?q=milk&tag=weekly",
        expect.objectContaining({ credentials: "same-origin" }),
      );
    });
  });
});
