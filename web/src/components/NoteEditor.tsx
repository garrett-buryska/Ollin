import { EditorContent, useEditor, type Editor } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import TaskList from "@tiptap/extension-task-list";
import TaskItem from "@tiptap/extension-task-item";
import { Markdown } from "tiptap-markdown";
import { useEffect, useState } from "react";

interface NoteEditorProps {
  value: string;
  onChange: (markdown: string) => void;
  readOnly?: boolean;
}

interface MarkdownStorage {
  markdown?: {
    getMarkdown: () => string;
  };
}

function getEditorMarkdown(editor: Editor): string {
  const storage = editor.storage as unknown as MarkdownStorage;
  return storage.markdown?.getMarkdown() ?? "";
}

export function NoteEditor({ value, onChange, readOnly = false }: NoteEditorProps) {
  const [linkOpen, setLinkOpen] = useState(false);
  const [linkUrl, setLinkUrl] = useState("");

  const editor = useEditor({
    editable: !readOnly,
    extensions: [
      StarterKit.configure({
        link: { openOnClick: false, autolink: true },
      }),
      TaskList,
      TaskItem.configure({ nested: true }),
      Markdown.configure({
        html: false,
        tightLists: true,
        bulletListMarker: "-",
      }),
    ],
    content: value,
    onUpdate({ editor: updated }) {
      onChange(getEditorMarkdown(updated));
    },
  });

  useEffect(() => {
    if (!editor) return;
    if (editor.isEditable !== !readOnly) {
      editor.setEditable(!readOnly);
    }
  }, [editor, readOnly]);

  useEffect(() => {
    if (!editor) return;
    const current = getEditorMarkdown(editor);
    if (current !== value) {
      editor.commands.setContent(value, { emitUpdate: false });
    }
  }, [editor, value]);

  if (!editor) {
    return (
      <div className="min-h-64 rounded-lg border border-stone-300 bg-white p-4 text-sm text-stone-500">
        Loading editor…
      </div>
    );
  }

  function applyLink() {
    if (!editor) return;
    const trimmed = linkUrl.trim();
    if (trimmed === "") {
      editor.chain().focus().extendMarkRange("link").unsetLink().run();
    } else {
      editor.chain().focus().extendMarkRange("link").setLink({ href: trimmed }).run();
    }
    setLinkOpen(false);
    setLinkUrl("");
  }

  const btnBase =
    "rounded px-2 py-1 text-xs font-medium transition-colors border";
  const btnInactive =
    "border-stone-200 bg-white text-stone-700 hover:bg-stone-100";
  const btnActive =
    "border-stone-900 bg-stone-900 text-white";

  const formattingButtons: Array<{
    label: string;
    display: string;
    active: boolean;
    extraClass?: string;
    separatorBefore?: boolean;
    onClick: () => void;
  }> = [
    {
      label: "Bold",
      display: "B",
      extraClass: "font-bold",
      active: editor.isActive("bold"),
      onClick: () => editor.chain().focus().toggleBold().run(),
    },
    {
      label: "Italic",
      display: "I",
      extraClass: "italic",
      active: editor.isActive("italic"),
      onClick: () => editor.chain().focus().toggleItalic().run(),
    },
    {
      label: "Heading 1",
      display: "H1",
      separatorBefore: true,
      active: editor.isActive("heading", { level: 1 }),
      onClick: () => editor.chain().focus().toggleHeading({ level: 1 }).run(),
    },
    {
      label: "Heading 2",
      display: "H2",
      active: editor.isActive("heading", { level: 2 }),
      onClick: () => editor.chain().focus().toggleHeading({ level: 2 }).run(),
    },
    {
      label: "Heading 3",
      display: "H3",
      active: editor.isActive("heading", { level: 3 }),
      onClick: () => editor.chain().focus().toggleHeading({ level: 3 }).run(),
    },
    {
      label: "Bullet list",
      display: "• List",
      separatorBefore: true,
      active: editor.isActive("bulletList"),
      onClick: () => editor.chain().focus().toggleBulletList().run(),
    },
    {
      label: "Ordered list",
      display: "1. List",
      active: editor.isActive("orderedList"),
      onClick: () => editor.chain().focus().toggleOrderedList().run(),
    },
    {
      label: "Checklist",
      display: "☑ Checklist",
      active: editor.isActive("taskList"),
      onClick: () => editor.chain().focus().toggleTaskList().run(),
    },
  ];

  return (
    <div className="rounded-xl border border-stone-300 bg-white">
      {!readOnly && (
        <div
          role="toolbar"
          aria-label="Formatting toolbar"
          className="flex flex-wrap items-center gap-1.5 border-b border-stone-200 bg-stone-50 px-3 py-2 rounded-t-xl"
        >
        {formattingButtons.map((btn) => (
          <span key={btn.label} className="contents">
            {btn.separatorBefore && (
              <span className="mx-1 h-4 w-px bg-stone-300" aria-hidden="true" />
            )}
            <button
              type="button"
              aria-label={btn.label}
              onClick={btn.onClick}
              className={`${btnBase} ${btn.extraClass ?? ""} ${btn.active ? btnActive : btnInactive}`}
            >
              {btn.display}
            </button>
          </span>
        ))}

        <span className="mx-1 h-4 w-px bg-stone-300" aria-hidden="true" />

        <button
          type="button"
          aria-label="Link"
          onClick={() => {
            const existing = editor.getAttributes("link").href as string | undefined;
            setLinkUrl(existing ?? "");
            setLinkOpen((prev) => !prev);
          }}
          className={`${btnBase} ${editor.isActive("link") || linkOpen ? btnActive : btnInactive}`}
        >
          Link
        </button>
        </div>
      )}

      {!readOnly && linkOpen && (
        <div className="flex flex-wrap items-center gap-2 border-b border-stone-200 bg-stone-50 px-3 py-2">
          <input
            type="url"
            aria-label="Link URL"
            placeholder="https://example.com"
            value={linkUrl}
            onChange={(e) => setLinkUrl(e.target.value)}
            className="min-w-56 flex-1 rounded-md border border-stone-300 bg-white px-2.5 py-1 text-xs text-stone-900 focus:border-stone-900 focus:outline-none"
          />
          <button
            type="button"
            onClick={applyLink}
            className="rounded-md bg-stone-900 px-2.5 py-1 text-xs font-medium text-white hover:bg-stone-800"
          >
            Apply link
          </button>
          <button
            type="button"
            onClick={() => {
              setLinkOpen(false);
              setLinkUrl("");
            }}
            className="rounded-md border border-stone-300 bg-white px-2.5 py-1 text-xs font-medium text-stone-700 hover:bg-stone-100"
          >
            Cancel
          </button>
        </div>
      )}

      <EditorContent
        editor={editor}
        className="tiptap-wrapper min-h-64 px-4 py-3 text-sm text-stone-900"
      />
    </div>
  );
}
