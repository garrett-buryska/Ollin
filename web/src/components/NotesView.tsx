import { useEffect, useState } from "react";
import { NoteEditor } from "./NoteEditor";

export interface Note {
  id: string;
  owner_id: string;
  title: string;
  body: string;
  visibility: "private";
  created_at: string;
  updated_at: string;
}

interface NotesViewProps {
  onBack?: () => void;
}

export function NotesView({ onBack }: NotesViewProps) {
  const [notes, setNotes] = useState<Note[]>([]);
  const [loading, setLoading] = useState(true);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [isCreating, setIsCreating] = useState(false);

  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [rawMode, setRawMode] = useState(false);

  const [saving, setSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    fetch("/api/notes", { credentials: "same-origin" })
      .then(async (res) => {
        if (!active) return;
        if (!res.ok) {
          const payload = (await res.json().catch(() => ({}))) as { error?: string };
          setError(payload.error ?? "Failed to load notes");
          return;
        }
        const data = (await res.json()) as { notes: Note[] };
        setNotes(data.notes);
        if (data.notes.length > 0) {
          const first = data.notes[0];
          setSelectedId(first.id);
          setTitle(first.title);
          setBody(first.body);
          setIsCreating(false);
        } else {
          setIsCreating(true);
        }
      })
      .catch(() => {
        if (active) setError("Unable to reach server");
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, []);

  function selectNote(note: Note) {
    setSelectedId(note.id);
    setIsCreating(false);
    setTitle(note.title);
    setBody(note.body);
    setConfirmDelete(false);
    setError(null);
    setStatusMessage(null);
  }

  function startNewNote() {
    setSelectedId(null);
    setIsCreating(true);
    setTitle("");
    setBody("");
    setConfirmDelete(false);
    setError(null);
    setStatusMessage(null);
  }

  async function handleSave() {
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
        body: JSON.stringify({ title: trimmedTitle, body }),
      });
      if (!res.ok) {
        const payload = (await res.json().catch(() => ({}))) as { error?: string };
        setError(payload.error ?? "Failed to save note");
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
      setStatusMessage("Saved");
    } catch {
      setError("Unable to reach server");
    } finally {
      setSaving(false);
    }
  }

  async function handleDelete() {
    if (!selectedId) return;
    setError(null);
    setStatusMessage(null);
    setDeleting(true);
    try {
      const res = await fetch(`/api/notes/${selectedId}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!res.ok) {
        const payload = (await res.json().catch(() => ({}))) as { error?: string };
        setError(payload.error ?? "Failed to delete note");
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
            <p className="text-xs text-stone-500">Private Markdown notes visible only to you</p>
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

      <div className="grid gap-6 md:grid-cols-[240px_1fr]">
        <aside className="rounded-2xl border border-stone-200 bg-white p-3">
          <div className="mb-2 flex items-center justify-between px-2 py-1">
            <span className="text-xs font-medium uppercase tracking-wider text-stone-500">
              Your Notes
            </span>
            <span className="rounded-full bg-stone-100 px-2 py-0.5 text-[11px] font-medium text-stone-600">
              Private
            </span>
          </div>

          {notes.length === 0 ? (
            <p className="px-2 py-4 text-xs text-stone-500">
              No notes yet. Create your first private note.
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
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </aside>

        <div className="space-y-4 rounded-2xl border border-stone-200 bg-white p-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-1 items-center gap-2">
              <input
                type="text"
                aria-label="Note title"
                placeholder="Note title"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                className="w-full rounded-lg border border-stone-300 px-3 py-2 text-base font-medium text-stone-900 focus:border-stone-900 focus:outline-none"
              />
              <span className="shrink-0 rounded-full bg-stone-100 px-2.5 py-1 text-xs font-medium text-stone-700">
                Private
              </span>
            </div>

            <button
              type="button"
              onClick={() => setRawMode((prev) => !prev)}
              className="rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-xs font-medium text-stone-700 hover:bg-stone-100"
            >
              {rawMode ? "Rich Text" : "Raw Markdown"}
            </button>
          </div>

          {rawMode ? (
            <textarea
              aria-label="Raw Markdown"
              value={body}
              onChange={(e) => setBody(e.target.value)}
              rows={12}
              placeholder="Write Markdown…"
              className="w-full rounded-xl border border-stone-300 bg-stone-50 p-4 font-mono text-sm text-stone-900 focus:border-stone-900 focus:bg-white focus:outline-none"
            />
          ) : (
            <NoteEditor value={body} onChange={setBody} />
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
              <button
                type="button"
                onClick={handleSave}
                disabled={saving}
                className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
              >
                {saving ? "Saving…" : "Save"}
              </button>
            </div>

            {!isCreating && selectedId && (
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
        </div>
      </div>
    </section>
  );
}
