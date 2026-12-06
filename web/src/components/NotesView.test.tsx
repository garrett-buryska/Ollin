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
});
