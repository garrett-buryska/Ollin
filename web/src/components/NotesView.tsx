import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { NoteEditor } from "./NoteEditor";

export type NoteVisibility = "private" | "household_view" | "household_edit";

export interface Note {
  id: string;
  owner_id: string;
  owner_username?: string;
  last_edited_by?: string;
  last_edited_by_username?: string;
  title: string;
  body: string;
  visibility: NoteVisibility;
  tags?: string[];
  created_at: string;
  updated_at: string;
}

interface NotesViewProps {
  currentMemberId?: string;
  currentMemberRole?: "admin" | "member";
  onBack?: () => void;
}

const VISIBILITY_LABELS: Record<NoteVisibility, string> = {
  private: "Private",
  household_view: "Household View",
  household_edit: "Household Edit",
};

async function readErrorMessage(res: Response, fallback: string): Promise<string> {
  const payload = (await res.json().catch(() => ({}))) as { error?: string };
  return payload.error ?? fallback;
}

function normalizeTag(raw: string): string {
  return raw.trim().toLowerCase();
}

export function NotesView({ currentMemberId, currentMemberRole, onBack }: NotesViewProps) {
  const [notes, setNotes] = useState<Note[]>([]);
  const [loading, setLoading] = useState(true);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [isCreating, setIsCreating] = useState(false);

  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [visibility, setVisibility] = useState<NoteVisibility>("private");
  const [tags, setTags] = useState<string[]>([]);
  const [tagInput, setTagInput] = useState("");
  const [rawMode, setRawMode] = useState(false);

  const [searchInput, setSearchInput] = useState("");
  const [activeQuery, setActiveQuery] = useState("");
  const [activeTag, setActiveTag] = useState("");
  const [knownTags, setKnownTags] = useState<string[]>([]);

  const [saving, setSaving] = useState(false);
  const [updatingVisibility, setUpdatingVisibility] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);

  const applySelectedNote = useCallback((note: Note) => {
    setSelectedId(note.id);
    setIsCreating(false);
    setTitle(note.title);
    setBody(note.body);
    setVisibility(note.visibility);
    setTags(note.tags ?? []);
    setTagInput("");
    setConfirmDelete(false);
  }, []);

  const fetchNotes = useCallback(
    async (q: string, tag: string) => {
      const params = new URLSearchParams();
      if (q.trim()) params.set("q", q.trim());
      if (tag.trim()) params.set("tag", tag.trim());
      const queryStr = params.toString();
      const url = queryStr ? `/api/notes?${queryStr}` : "/api/notes";

      const res = await fetch(url, { credentials: "same-origin" });
      if (!res.ok) {
        setError(await readErrorMessage(res, "Failed to load notes"));
        return;
      }
      const data = (await res.json()) as { notes: Note[] };
      setNotes(data.notes);
      setKnownTags((prev) => {
        const next = new Set(q.trim() || tag.trim() ? prev : []);
        for (const n of data.notes) {
          for (const t of n.tags ?? []) {
            next.add(t);
          }
        }
        return Array.from(next).sort();
      });
      if (data.notes.length > 0) {
        applySelectedNote(data.notes[0]);
      } else {
        setSelectedId(null);
        if (!q.trim() && !tag.trim()) {
          setIsCreating(true);
        } else {
          setIsCreating(false);
        }
      }
    },
    [applySelectedNote],
  );

  useEffect(() => {
    let active = true;
    fetchNotes("", "")
      .catch(() => {
        if (active) setError("Unable to reach server");
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [fetchNotes]);

  const selectedNote = useMemo(
    () => notes.find((n) => n.id === selectedId) ?? null,
    [notes, selectedId],
  );

  const isOwner =
    !currentMemberId || isCreating || !selectedNote || selectedNote.owner_id === currentMemberId;
  const isAdmin = currentMemberRole === "admin";
  const canEdit = isCreating || isOwner || selectedNote?.visibility === "household_edit";
  const canAdminManage = isAdmin && selectedNote?.visibility === "household_edit";
  const canChangeVisibility = isCreating || isOwner || canAdminManage;
  const canDelete = !isCreating && !!selectedNote && (isOwner || canAdminManage);

  const availableTags = useMemo(() => {
    const set = new Set<string>(knownTags);
    for (const n of notes) {
      for (const t of n.tags ?? []) {
        set.add(t);
      }
    }
    if (activeTag) set.add(activeTag);
    return Array.from(set).sort();
  }, [knownTags, notes, activeTag]);

  function selectNote(note: Note) {
    applySelectedNote(note);
    setError(null);
    setStatusMessage(null);
  }

  function startNewNote() {
    setSelectedId(null);
    setIsCreating(true);
    setTitle("");
    setBody("");
    setVisibility("private");
    setTags([]);
    setTagInput("");
    setConfirmDelete(false);
    setError(null);
    setStatusMessage(null);
  }

  function addTagFromInput() {
    const clean = normalizeTag(tagInput);
    if (!clean) return;
    if (!tags.includes(clean)) {
      setTags((prev) => [...prev, clean]);
    }
    setTagInput("");
  }

  function removeTag(target: string) {
    setTags((prev) => prev.filter((t) => t !== target));
  }

  async function handleVisibilityChange(nextVis: NoteVisibility) {
    setError(null);
    setStatusMessage(null);
    if (isCreating || !selectedId) {
      setVisibility(nextVis);
      return;
    }

    setUpdatingVisibility(true);
    try {
      const res = await fetch(`/api/notes/${selectedId}/visibility`, {
        method: "PATCH",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ visibility: nextVis }),
      });
      if (!res.ok) {
        setError(await readErrorMessage(res, "Failed to update visibility"));
        return;
      }
      const data = (await res.json()) as { note: Note };
      setNotes((prev) => prev.map((n) => (n.id === data.note.id ? data.note : n)));
      setVisibility(data.note.visibility);
      setStatusMessage("Visibility updated");
    } catch {
      setError("Unable to reach server");
    } finally {
      setUpdatingVisibility(false);
    }
  }

  async function handleSave() {
    if (!canEdit) return;
    setError(null);
    setStatusMessage(null);
    const trimmedTitle = title.trim();
    if (!trimmedTitle) {
      setError("Title is required");
      return;
    }

    setSaving(true);
    try {
      const isNew = isCreating || !selectedId;
      const url = isNew ? "/api/notes" : `/api/notes/${selectedId}`;
      const method = isNew ? "POST" : "PUT";

      const res = await fetch(url, {
        method,
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          title: trimmedTitle,
          body,
          tags,
          ...(isNew ? { visibility } : {}),
        }),
      });
      if (!res.ok) {
        setError(await readErrorMessage(res, "Failed to save note"));
        return;
      }

      const data = (await res.json()) as { note: Note };
      if (isNew) {
        setNotes((prev) => [data.note, ...prev]);
        setSelectedId(data.note.id);
        setIsCreating(false);
      } else {
        setNotes((prev) => prev.map((n) => (n.id === data.note.id ? data.note : n)));
      }
      setTitle(data.note.title);
      setBody(data.note.body);
      setVisibility(data.note.visibility);
      setTags(data.note.tags ?? []);
      setStatusMessage("Saved");
    } catch {
      setError("Unable to reach server");
    } finally {
      setSaving(false);
    }
  }

  async function handleDelete() {
    if (!selectedId || !canDelete) return;
    setError(null);
    setStatusMessage(null);
    setDeleting(true);
    try {
      const res = await fetch(`/api/notes/${selectedId}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!res.ok) {
        setError(await readErrorMessage(res, "Failed to delete note"));
        return;
      }

      const remaining = notes.filter((n) => n.id !== selectedId);
      setNotes(remaining);
      setConfirmDelete(false);
      if (remaining.length > 0) {
        selectNote(remaining[0]);
      } else {
        startNewNote();
      }
    } catch {
      setError("Unable to reach server");
    } finally {
      setDeleting(false);
    }
  }

  async function runFilterFetch(q: string, tag: string) {
    setError(null);
    try {
      await fetchNotes(q, tag);
    } catch {
      setError("Unable to reach server");
    }
  }

  async function handleSearchSubmit(e: FormEvent) {
    e.preventDefault();
    setActiveQuery(searchInput);
    await runFilterFetch(searchInput, activeTag);
  }

  async function handleTagFilter(tag: string) {
    const nextTag = activeTag === tag ? "" : tag;
    setActiveTag(nextTag);
    await runFilterFetch(activeQuery, nextTag);
  }

  async function handleClearFilters() {
    setSearchInput("");
    setActiveQuery("");
    setActiveTag("");
    await runFilterFetch("", "");
  }

  if (loading) {
    return (
      <section className="rounded-2xl border border-stone-200 bg-white p-6">
        <p className="text-sm text-stone-600">Loading Notes…</p>
      </section>
    );
  }

  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          {onBack && (
            <button
              type="button"
              onClick={onBack}
              className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
            >
              Back
            </button>
          )}
          <div>
            <h1 className="text-xl font-semibold tracking-tight text-stone-900">Notes</h1>
            <p className="text-xs text-stone-500">
              Private and Household Markdown notes with tags and full-text search
            </p>
          </div>
        </div>

        <button
          type="button"
          onClick={startNewNote}
          className="rounded-lg bg-stone-900 px-3.5 py-2 text-sm font-medium text-white hover:bg-stone-800"
        >
          New Note
        </button>
      </div>

      <div className="grid gap-6 md:grid-cols-[260px_1fr]">
        <aside className="space-y-3 rounded-2xl border border-stone-200 bg-white p-3">
          <form onSubmit={handleSearchSubmit} className="flex gap-1.5">
            <input
              type="search"
              aria-label="Search notes"
              placeholder="Search notes…"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              className="min-w-0 flex-1 rounded-lg border border-stone-300 px-2.5 py-1.5 text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
            />
            <button
              type="submit"
              className="rounded-lg border border-stone-300 bg-white px-2.5 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
            >
              Search
            </button>
          </form>

          {(activeQuery || activeTag) && (
            <div className="flex items-center justify-between px-1 text-[11px] text-stone-500">
              <span>Filtered</span>
              <button
                type="button"
                onClick={handleClearFilters}
                className="font-medium text-stone-700 underline hover:text-stone-900"
              >
                Clear filters
              </button>
            </div>
          )}

          {availableTags.length > 0 && (
            <div className="flex flex-wrap gap-1 px-1">
              {availableTags.map((t) => {
                const selected = activeTag === t;
                return (
                  <button
                    key={t}
                    type="button"
                    aria-label={`Filter by tag ${t}`}
                    onClick={() => handleTagFilter(t)}
                    className={`rounded-full px-2 py-0.5 text-[11px] font-medium transition-colors ${
                      selected
                        ? "bg-stone-900 text-white"
                        : "bg-stone-100 text-stone-700 hover:bg-stone-200"
                    }`}
                  >
                    #{t}
                  </button>
                );
              })}
            </div>
          )}

          <div className="flex items-center justify-between px-2 py-1">
            <span className="text-xs font-medium uppercase tracking-wider text-stone-500">
              Accessible Notes
            </span>
          </div>

          {notes.length === 0 ? (
            <p className="px-2 py-4 text-xs text-stone-500">
              {activeQuery || activeTag
                ? "No notes match your search or tag filter."
                : "No notes yet. Create your first note."}
            </p>
          ) : (
            <ul className="space-y-1">
              {notes.map((n) => {
                const active = !isCreating && n.id === selectedId;
                return (
                  <li key={n.id}>
                    <button
                      type="button"
                      onClick={() => selectNote(n)}
                      className={`w-full rounded-lg px-3 py-2 text-left text-sm transition-colors ${
                        active
                          ? "bg-stone-900 font-medium text-white"
                          : "text-stone-700 hover:bg-stone-100"
                      }`}
                    >
                      <span className="block truncate">{n.title}</span>
                      <span
                        className={`mt-0.5 flex items-center gap-1.5 text-[11px] ${
                          active ? "text-stone-300" : "text-stone-400"
                        }`}
                      >
                        <span>{VISIBILITY_LABELS[n.visibility]}</span>
                        {n.owner_username && n.visibility !== "private" && (
                          <span>· {n.owner_username}</span>
                        )}
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </aside>

        <div className="space-y-4 rounded-2xl border border-stone-200 bg-white p-5">
          {!isCreating && !selectedId ? (
            <div className="py-12 text-center">
              <p className="text-sm text-stone-600">
                No notes match your current search or tag filter.
              </p>
              <div className="mt-4 flex justify-center gap-2">
                <button
                  type="button"
                  onClick={handleClearFilters}
                  className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
                >
                  Clear filters
                </button>
                <button
                  type="button"
                  onClick={startNewNote}
                  className="rounded-lg bg-stone-900 px-3 py-1.5 text-sm font-medium text-white hover:bg-stone-800"
                >
                  New Note
                </button>
              </div>
            </div>
          ) : (
            <>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-1 items-center gap-2">
              <input
                type="text"
                aria-label="Note title"
                placeholder="Note title"
                value={title}
                readOnly={!canEdit}
                onChange={(e) => setTitle(e.target.value)}
                className="w-full rounded-lg border border-stone-300 px-3 py-2 text-base font-medium text-stone-900 focus:border-stone-900 focus:outline-none read-only:bg-stone-50"
              />

              {canChangeVisibility ? (
                <select
                  aria-label="Visibility"
                  value={visibility}
                  disabled={updatingVisibility}
                  onChange={(e) => handleVisibilityChange(e.target.value as NoteVisibility)}
                  className="shrink-0 rounded-lg border border-stone-300 bg-white px-2.5 py-1.5 text-xs font-medium text-stone-700 focus:border-stone-900 focus:outline-none"
                >
                  <option value="private">Private</option>
                  <option value="household_view">Household View</option>
                  <option value="household_edit">Household Edit</option>
                </select>
              ) : (
                <span className="shrink-0 rounded-full bg-stone-100 px-2.5 py-1 text-xs font-medium text-stone-700">
                  {VISIBILITY_LABELS[visibility]}
                </span>
              )}

              {selectedNote &&
                selectedNote.visibility !== "private" &&
                selectedNote.last_edited_by_username && (
                  <span className="shrink-0 text-xs text-stone-500">
                    Last edited by {selectedNote.last_edited_by_username}
                  </span>
                )}

              {!canEdit && (
                <span className="shrink-0 rounded-full bg-amber-100 px-2.5 py-1 text-xs font-medium text-amber-800">
                  Read-only
                </span>
              )}
            </div>

            <button
              type="button"
              onClick={() => setRawMode((prev) => !prev)}
              className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
            >
              {rawMode ? "Rich Text" : "Raw Markdown"}
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {tags.map((tag) => (
              <span
                key={tag}
                className="inline-flex items-center gap-1 rounded-full bg-stone-100 px-2.5 py-0.5 text-xs font-medium text-stone-700"
              >
                <span>#{tag}</span>
                {canEdit && (
                  <button
                    type="button"
                    aria-label={`Remove tag ${tag}`}
                    onClick={() => removeTag(tag)}
                    className="ml-0.5 text-stone-500 hover:text-stone-900"
                  >
                    ×
                  </button>
                )}
              </span>
            ))}

            {canEdit && (
              <input
                type="text"
                aria-label="Add tag"
                placeholder="Add tag…"
                value={tagInput}
                onChange={(e) => setTagInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    addTagFromInput();
                  }
                }}
                className="rounded-full border border-stone-300 px-2.5 py-0.5 text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
              />
            )}
          </div>

          {rawMode ? (
            <textarea
              aria-label="Raw Markdown"
              value={body}
              readOnly={!canEdit}
              onChange={(e) => setBody(e.target.value)}
              rows={12}
              placeholder="Write Markdown…"
              className="w-full rounded-xl border border-stone-300 bg-stone-50 p-4 font-mono text-sm text-stone-900 focus:border-stone-900 focus:bg-white focus:outline-none"
            />
          ) : (
            <NoteEditor value={body} onChange={setBody} readOnly={!canEdit} />
          )}

          {error && (
            <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
              {error}
            </p>
          )}

          {statusMessage && (
            <p role="status" className="rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700">
              {statusMessage}
            </p>
          )}

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="flex items-center gap-2">
              {canEdit && (
                <button
                  type="button"
                  onClick={handleSave}
                  disabled={saving}
                  className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
                >
                  {saving ? "Saving…" : "Save"}
                </button>
              )}
            </div>

            {canDelete && (
              <div>
                {confirmDelete ? (
                  <div className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-1.5">
                    <span className="text-xs font-medium text-red-800">Delete this note?</span>
                    <button
                      type="button"
                      onClick={handleDelete}
                      disabled={deleting}
                      className="rounded bg-red-700 px-2.5 py-1 text-xs font-medium text-white hover:bg-red-800 disabled:opacity-50"
                    >
                      {deleting ? "Deleting…" : "Confirm delete"}
                    </button>
                    <button
                      type="button"
                      onClick={() => setConfirmDelete(false)}
                      className="rounded border border-stone-300 bg-white px-2.5 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
                    >
                      Cancel
                    </button>
                  </div>
                ) : (
                  <button
                    type="button"
                    onClick={() => setConfirmDelete(true)}
                    className="rounded-lg border border-red-200 bg-white px-3 py-1.5 text-sm font-medium text-red-700 hover:bg-red-50"
                  >
                    Delete
                  </button>
                )}
              </div>
            )}
          </div>
            </>
          )}
        </div>
      </div>
    </section>
  );
}
