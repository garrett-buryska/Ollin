import { FormEvent, useCallback, useEffect, useMemo, useState } from "react";

export type EventVisibility = "private" | "household_view" | "household_edit";
export type RecurrenceRule = "none" | "daily" | "weekly" | "monthly" | "yearly";
export type CalendarMode = "month" | "week" | "day";

export interface CalendarEvent {
  id: string;
  owner_id: string;
  owner_name?: string;
  last_edited_by?: string;
  last_edited_by_name?: string;
  title: string;
  description: string;
  start_at: string;
  end_at: string;
  series_start_at?: string;
  series_end_at?: string;
  all_day: boolean;
  timezone: string;
  visibility: EventVisibility;
  recurrence?: RecurrenceRule;
  created_at: string;
  updated_at: string;
}

export interface CalendarMember {
  id: string;
  username: string;
  role: "admin" | "member";
}

interface CalendarViewProps {
  currentMember: CalendarMember;
  onBack?: () => void;
  initialDate?: Date;
}

const VISIBILITY_LABELS: Record<EventVisibility, string> = {
  private: "Private",
  household_view: "Household View",
  household_edit: "Household Edit",
};

const COMMON_TIMEZONES = [
  "UTC",
  "America/New_York",
  "America/Chicago",
  "America/Denver",
  "America/Los_Angeles",
  "Europe/London",
  "Europe/Paris",
  "Asia/Tokyo",
  "Australia/Sydney",
];

function getLocalTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

function toUTCDateKey(d: Date): string {
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function addDaysUTC(d: Date, days: number): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() + days, 12, 0, 0));
}

function startOfMonthGridUTC(d: Date): Date {
  const firstOfMonth = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1, 12, 0, 0));
  const dow = firstOfMonth.getUTCDay();
  return addDaysUTC(firstOfMonth, -dow);
}

function startOfWeekUTC(d: Date): Date {
  const dow = d.getUTCDay();
  return addDaysUTC(new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate(), 12, 0, 0)), -dow);
}

function formatEventTime(ev: CalendarEvent): string {
  if (ev.all_day) {
    return "All day";
  }
  try {
    const start = new Date(ev.start_at);
    const end = new Date(ev.end_at);
    const fmt = new Intl.DateTimeFormat("en-US", {
      hour: "numeric",
      minute: "2-digit",
      timeZone: ev.timezone || "UTC",
    });
    return `${fmt.format(start)} – ${fmt.format(end)}`;
  } catch {
    return `${ev.start_at.slice(11, 16)} – ${ev.end_at.slice(11, 16)}`;
  }
}

function todayUTCNoon(): Date {
  const now = new Date();
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), 12, 0, 0));
}

function getDatePartsInTimeZone(date: Date, timeZone: string) {
  const parts = new Intl.DateTimeFormat("en-CA", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
    timeZone,
  }).formatToParts(date);
  const map: Record<string, string> = {};
  for (const p of parts) {
    if (p.type !== "literal") map[p.type] = p.value;
  }
  return map;
}

function dateKeyInTimeZone(iso: string, timeZone: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso.slice(0, 10);
  try {
    const p = getDatePartsInTimeZone(d, timeZone);
    return `${p.year}-${p.month}-${p.day}`;
  } catch {
    return d.toISOString().slice(0, 10);
  }
}

function eventOverlapsDay(ev: CalendarEvent, dayKey: string): boolean {
  if (ev.all_day) {
    const startKey = ev.start_at.slice(0, 10);
    const endKey = ev.end_at.slice(0, 10);
    return dayKey >= startKey && dayKey <= endKey;
  }
  const tz = ev.timezone || "UTC";
  const startKey = dateKeyInTimeZone(ev.start_at, tz);
  const endKey = dateKeyInTimeZone(ev.end_at, tz);
  return dayKey >= startKey && dayKey <= endKey;
}

function toDatetimeLocalValue(iso: string, timeZone: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  try {
    const p = getDatePartsInTimeZone(d, timeZone || "UTC");
    return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`;
  } catch {
    return d.toISOString().slice(0, 16);
  }
}

function toEventISO(value: string, allDay: boolean, isEnd: boolean, timeZone: string): string {
  if (allDay) {
    return `${value.slice(0, 10)}T${isEnd ? "23:59:59" : "00:00:00"}Z`;
  }
  const [datePart, timePart = "00:00"] = value.split("T");
  const [y, m, d] = datePart.split("-").map(Number);
  const [hh, mm] = timePart.split(":").map(Number);
  const utcGuess = Date.UTC(y, m - 1, d, hh, mm, 0);
  try {
    const p = getDatePartsInTimeZone(new Date(utcGuess), timeZone || "UTC");
    const tzAsUTC = Date.UTC(Number(p.year), Number(p.month) - 1, Number(p.day), Number(p.hour), Number(p.minute), Number(p.second));
    return new Date(utcGuess - (tzAsUTC - utcGuess)).toISOString();
  } catch {
    return new Date(utcGuess).toISOString();
  }
}

async function extractErrorMessage(res: Response, fallback: string): Promise<string> {
  const data = (await res.json().catch(() => ({}))) as { error?: string };
  return data.error ?? fallback;
}

export function CalendarView({ currentMember, onBack, initialDate }: CalendarViewProps) {
  const [mode, setMode] = useState<CalendarMode>("month");
  const [activeDate, setActiveDate] = useState<Date>(() => initialDate ?? todayUTCNoon());
  const [events, setEvents] = useState<CalendarEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  // Modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [editingEvent, setEditingEvent] = useState<CalendarEvent | null>(null);
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [allDay, setAllDay] = useState(false);
  const [startValue, setStartValue] = useState("");
  const [endValue, setEndValue] = useState("");
  const [timezone, setTimezone] = useState<string>(() => getLocalTimezone());
  const [visibility, setVisibility] = useState<EventVisibility>("private");
  const [recurrence, setRecurrence] = useState<RecurrenceRule>("none");
  const [saving, setSaving] = useState(false);
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const timezoneOptions = useMemo(() => {
    const set = new Set(COMMON_TIMEZONES);
    set.add(getLocalTimezone());
    if (editingEvent?.timezone) {
      set.add(editingEvent.timezone);
    }
    return Array.from(set);
  }, [editingEvent]);

  const { rangeStart, rangeEnd } = useMemo(() => {
    if (mode === "month") {
      const gridStart = startOfMonthGridUTC(activeDate);
      const gridEnd = addDaysUTC(gridStart, 41);
      return {
        rangeStart: `${toUTCDateKey(gridStart)}T00:00:00Z`,
        rangeEnd: `${toUTCDateKey(gridEnd)}T23:59:59Z`,
      };
    }
    if (mode === "week") {
      const weekStart = startOfWeekUTC(activeDate);
      const weekEnd = addDaysUTC(weekStart, 6);
      return {
        rangeStart: `${toUTCDateKey(weekStart)}T00:00:00Z`,
        rangeEnd: `${toUTCDateKey(weekEnd)}T23:59:59Z`,
      };
    }
    const dayKey = toUTCDateKey(activeDate);
    return {
      rangeStart: `${dayKey}T00:00:00Z`,
      rangeEnd: `${dayKey}T23:59:59Z`,
    };
  }, [activeDate, mode]);

  const loadEvents = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const params = new URLSearchParams({ start: rangeStart, end: rangeEnd });
      const res = await fetch(`/api/events?${params.toString()}`, {
        credentials: "same-origin",
      });
      if (!res.ok) {
        setError(await extractErrorMessage(res, "Failed to load events"));
        return;
      }
      const data = (await res.json()) as { events: CalendarEvent[] };
      setEvents(data.events ?? []);
    } catch {
      setError("Unable to reach server");
    } finally {
      setLoading(false);
    }
  }, [rangeStart, rangeEnd]);

  useEffect(() => {
    void loadEvents();
  }, [loadEvents]);

  function navigatePeriod(direction: -1 | 1) {
    setActiveDate((prev) => {
      if (mode === "month") {
        return new Date(Date.UTC(prev.getUTCFullYear(), prev.getUTCMonth() + direction, 1, 12, 0, 0));
      }
      if (mode === "week") {
        return addDaysUTC(prev, direction * 7);
      }
      return addDaysUTC(prev, direction);
    });
  }

  function openCreateModal(dateForDay?: Date) {
    const base = dateForDay ?? activeDate;
    const dayKey = toUTCDateKey(base);
    setEditingEvent(null);
    setTitle("");
    setDescription("");
    setAllDay(false);
    setStartValue(`${dayKey}T09:00`);
    setEndValue(`${dayKey}T10:00`);
    setTimezone(getLocalTimezone());
    setVisibility("private");
    setRecurrence("none");
    setConfirmingDelete(false);
    setError(null);
    setModalOpen(true);
  }

  function openEventModal(ev: CalendarEvent) {
    const anchorStart = ev.series_start_at ?? ev.start_at;
    const anchorEnd = ev.series_end_at ?? ev.end_at;
    setEditingEvent(ev);
    setTitle(ev.title);
    setDescription(ev.description);
    setAllDay(ev.all_day);
    if (ev.all_day) {
      setStartValue(anchorStart.slice(0, 10));
      setEndValue(anchorEnd.slice(0, 10));
    } else {
      setStartValue(toDatetimeLocalValue(anchorStart, ev.timezone || "UTC"));
      setEndValue(toDatetimeLocalValue(anchorEnd, ev.timezone || "UTC"));
    }
    setTimezone(ev.timezone || "UTC");
    setVisibility(ev.visibility);
    setRecurrence(ev.recurrence ?? "none");
    setConfirmingDelete(false);
    setError(null);
    setModalOpen(true);
  }

  function handleAllDayToggle(checked: boolean) {
    setAllDay(checked);
    if (checked) {
      setStartValue((prev) => (prev ? prev.slice(0, 10) : toUTCDateKey(activeDate)));
      setEndValue((prev) => (prev ? prev.slice(0, 10) : toUTCDateKey(activeDate)));
    } else {
      setStartValue((prev) => (prev.length === 10 ? `${prev}T09:00` : prev));
      setEndValue((prev) => (prev.length === 10 ? `${prev}T10:00` : prev));
    }
  }

  const canEditContent =
    !editingEvent ||
    editingEvent.owner_id === currentMember.id ||
    editingEvent.visibility === "household_edit";

  const canChangeVisibilityAndDelete =
    !editingEvent ||
    editingEvent.owner_id === currentMember.id ||
    (editingEvent.visibility === "household_edit" && currentMember.role === "admin");

  async function handleSave(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!canEditContent) return;

    setSaving(true);
    setError(null);

    const startAt = toEventISO(startValue, allDay, false, timezone);
    const endAt = toEventISO(endValue, allDay, true, timezone);

    const payload = {
      title,
      description,
      start_at: startAt,
      end_at: endAt,
      all_day: allDay,
      timezone,
      visibility,
      recurrence,
    };

    try {
      const url = editingEvent ? `/api/events/${editingEvent.id}` : "/api/events";
      const method = editingEvent ? "PUT" : "POST";
      const res = await fetch(url, {
        method,
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        setError(await extractErrorMessage(res, "Failed to save event"));
        return;
      }
      const data = (await res.json()) as { event: CalendarEvent };
      const involvesRecurrence =
        recurrence !== "none" || (editingEvent?.recurrence && editingEvent.recurrence !== "none");
      setModalOpen(false);
      if (involvesRecurrence) {
        await loadEvents();
      } else {
        setEvents((prev) =>
          editingEvent
            ? prev.map((ev) => (ev.id === data.event.id ? data.event : ev))
            : [...prev, data.event],
        );
      }
    } catch {
      setError("Unable to reach server");
    } finally {
      setSaving(false);
    }
  }

  async function handleDelete() {
    if (!editingEvent || !canChangeVisibilityAndDelete) return;
    setDeleting(true);
    setError(null);
    try {
      const res = await fetch(`/api/events/${editingEvent.id}`, {
        method: "DELETE",
        credentials: "same-origin",
      });
      if (!res.ok) {
        setError(await extractErrorMessage(res, "Failed to delete event"));
        return;
      }
      setEvents((prev) => prev.filter((ev) => ev.id !== editingEvent.id));
      setModalOpen(false);
      setConfirmingDelete(false);
    } catch {
      setError("Unable to reach server");
    } finally {
      setDeleting(false);
    }
  }

  const periodHeading = useMemo(() => {
    if (mode === "month") {
      return new Intl.DateTimeFormat("en-US", {
        month: "long",
        year: "numeric",
        timeZone: "UTC",
      }).format(activeDate);
    }
    if (mode === "week") {
      const start = startOfWeekUTC(activeDate);
      const end = addDaysUTC(start, 6);
      const fmt = new Intl.DateTimeFormat("en-US", {
        month: "short",
        day: "numeric",
        timeZone: "UTC",
      });
      return `${fmt.format(start)} – ${fmt.format(end)}, ${end.getUTCFullYear()}`;
    }
    return new Intl.DateTimeFormat("en-US", {
      weekday: "long",
      month: "short",
      day: "numeric",
      year: "numeric",
      timeZone: "UTC",
    }).format(activeDate);
  }, [activeDate, mode]);

  const monthDays = useMemo(() => {
    const start = startOfMonthGridUTC(activeDate);
    return Array.from({ length: 42 }, (_, idx) => addDaysUTC(start, idx));
  }, [activeDate]);

  const weekDays = useMemo(() => {
    const start = startOfWeekUTC(activeDate);
    return Array.from({ length: 7 }, (_, idx) => addDaysUTC(start, idx));
  }, [activeDate]);

  const activeDayKey = toUTCDateKey(activeDate);
  const dayEvents = useMemo(
    () => events.filter((ev) => eventOverlapsDay(ev, activeDayKey)),
    [events, activeDayKey],
  );

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          {onBack && (
            <button
              type="button"
              onClick={onBack}
              className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-100"
            >
              ← Home
            </button>
          )}
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-stone-900">Calendar</h1>
            <p className="text-sm text-stone-500">Private and Household events</p>
          </div>
        </div>

        <button
          type="button"
          onClick={() => openCreateModal()}
          className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800"
        >
          New Event
        </button>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-stone-200 bg-white px-4 py-3">
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => navigatePeriod(-1)}
            className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-50"
          >
            Previous
          </button>
          <button
            type="button"
            onClick={() => setActiveDate(todayUTCNoon())}
            className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-50"
          >
            Today
          </button>
          <button
            type="button"
            onClick={() => navigatePeriod(1)}
            className="rounded-lg border border-stone-300 px-3 py-1.5 text-sm font-medium text-stone-700 hover:bg-stone-50"
          >
            Next
          </button>
          <h2 className="ml-2 text-base font-semibold text-stone-900">{periodHeading}</h2>
        </div>

        <div className="inline-flex rounded-lg border border-stone-300 bg-stone-50 p-0.5">
          {(["month", "week", "day"] as const).map((viewMode) => (
            <button
              key={viewMode}
              type="button"
              onClick={() => setMode(viewMode)}
              className={`rounded-md px-3 py-1 text-sm font-medium capitalize ${
                mode === viewMode
                  ? "bg-white text-stone-900 shadow-xs"
                  : "text-stone-600 hover:text-stone-900"
              }`}
            >
              {viewMode}
            </button>
          ))}
        </div>
      </div>

      {error && !modalOpen && (
        <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
          {error}
        </p>
      )}

      {loading && (
        <p className="text-sm text-stone-500">Loading events…</p>
      )}

      {mode === "month" && (
        <div
          data-testid="calendar-month-view"
          className="overflow-hidden rounded-xl border border-stone-200 bg-white"
        >
          <div className="grid grid-cols-7 border-b border-stone-200 bg-stone-50 text-center text-xs font-medium text-stone-500">
            {["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"].map((label) => (
              <div key={label} className="py-2">
                {label}
              </div>
            ))}
          </div>
          <div className="grid grid-cols-7">
            {monthDays.map((day) => {
              const dayKey = toUTCDateKey(day);
              const inMonth = day.getUTCMonth() === activeDate.getUTCMonth();
              const dayItems = events.filter((ev) => eventOverlapsDay(ev, dayKey));
              return (
                <div
                  key={dayKey}
                  className={`min-h-24 border-b border-r border-stone-100 p-2 ${
                    inMonth ? "bg-white" : "bg-stone-50/70 text-stone-400"
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-medium">{day.getUTCDate()}</span>
                    <button
                      type="button"
                      aria-label={`Add event on ${dayKey}`}
                      onClick={() => openCreateModal(day)}
                      className="rounded px-1 text-xs text-stone-400 hover:bg-stone-100 hover:text-stone-700"
                    >
                      +
                    </button>
                  </div>
                  <div className="mt-1 space-y-1">
                    {dayItems.map((ev) => (
                      <button
                        key={`${ev.id}-${ev.start_at}`}
                        type="button"
                        onClick={() => openEventModal(ev)}
                        className="block w-full truncate rounded bg-stone-100 px-1.5 py-0.5 text-left text-xs font-medium text-stone-800 hover:bg-stone-200"
                      >
                        {ev.title}
                      </button>
                    ))}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {mode === "week" && (
        <div
          data-testid="calendar-week-view"
          className="grid grid-cols-1 gap-3 md:grid-cols-7"
        >
          {weekDays.map((day) => {
            const dayKey = toUTCDateKey(day);
            const dayItems = events.filter((ev) => eventOverlapsDay(ev, dayKey));
            const label = new Intl.DateTimeFormat("en-US", {
              weekday: "short",
              month: "short",
              day: "numeric",
              timeZone: "UTC",
            }).format(day);

            return (
              <div
                key={dayKey}
                className="flex min-h-48 flex-col rounded-xl border border-stone-200 bg-white p-3"
              >
                <div className="flex items-center justify-between border-b border-stone-100 pb-2">
                  <span className="text-xs font-semibold text-stone-700">{label}</span>
                  <button
                    type="button"
                    aria-label={`Add event on ${dayKey}`}
                    onClick={() => openCreateModal(day)}
                    className="rounded px-1 text-xs text-stone-400 hover:bg-stone-100 hover:text-stone-700"
                  >
                    +
                  </button>
                </div>
                <div className="mt-2 space-y-2">
                  {dayItems.length === 0 ? (
                    <p className="text-xs text-stone-400">No events</p>
                  ) : (
                    dayItems.map((ev) => (
                      <button
                        key={`${ev.id}-${ev.start_at}`}
                        type="button"
                        onClick={() => openEventModal(ev)}
                        className="block w-full rounded-lg border border-stone-200 bg-stone-50 p-2 text-left hover:border-stone-400"
                      >
                        <div className="truncate text-xs font-semibold text-stone-900">{ev.title}</div>
                        <div className="mt-0.5 text-[11px] text-stone-500">{formatEventTime(ev)}</div>
                        <div className="mt-1 text-[10px] text-stone-500">
                          {VISIBILITY_LABELS[ev.visibility]}
                        </div>
                      </button>
                    ))
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      {mode === "day" && (
        <div
          data-testid="calendar-day-view"
          className="rounded-xl border border-stone-200 bg-white p-5"
        >
          {dayEvents.length === 0 ? (
            <p className="text-sm text-stone-500">No events scheduled for this day.</p>
          ) : (
            <ul className="space-y-3">
              {dayEvents.map((ev) => (
                <li key={`${ev.id}-${ev.start_at}`}>
                  <button
                    type="button"
                    onClick={() => openEventModal(ev)}
                    className="flex w-full items-start justify-between gap-4 rounded-xl border border-stone-200 p-4 text-left hover:border-stone-400"
                  >
                    <div>
                      <h3 className="font-semibold text-stone-900">{ev.title}</h3>
                      <p className="mt-0.5 text-xs text-stone-500">
                        {formatEventTime(ev)} ({ev.timezone})
                      </p>
                      {ev.description && (
                        <p className="mt-2 text-sm text-stone-600">{ev.description}</p>
                      )}
                    </div>
                    <span className="shrink-0 rounded-full bg-stone-100 px-2.5 py-0.5 text-xs font-medium text-stone-700">
                      {VISIBILITY_LABELS[ev.visibility]}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {modalOpen && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={editingEvent ? "Event Details" : "Create Event"}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
        >
          <div className="w-full max-w-lg rounded-2xl border border-stone-200 bg-white p-6 shadow-xl">
            <div className="flex items-center justify-between">
              <h2 className="text-lg font-semibold text-stone-900">
                {editingEvent ? "Event Details" : "New Event"}
              </h2>
              <button
                type="button"
                onClick={() => setModalOpen(false)}
                className="rounded-lg px-2 py-1 text-sm text-stone-500 hover:bg-stone-100"
              >
                Close
              </button>
            </div>

            <form onSubmit={handleSave} className="mt-4 space-y-4">
              <div>
                <label htmlFor="event-title" className="block text-sm font-medium text-stone-700">
                  Title
                </label>
                <input
                  id="event-title"
                  type="text"
                  required
                  disabled={!canEditContent}
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                />
              </div>

              <div>
                <label htmlFor="event-description" className="block text-sm font-medium text-stone-700">
                  Description
                </label>
                <textarea
                  id="event-description"
                  rows={2}
                  disabled={!canEditContent}
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                />
              </div>

              <label className="flex items-center gap-2 text-sm text-stone-700">
                <input
                  type="checkbox"
                  disabled={!canEditContent}
                  checked={allDay}
                  onChange={(e) => handleAllDayToggle(e.target.checked)}
                  className="rounded border-stone-300"
                />
                All-day event
              </label>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor="event-start" className="block text-sm font-medium text-stone-700">
                    Start
                  </label>
                  <input
                    id="event-start"
                    type={allDay ? "date" : "datetime-local"}
                    required
                    disabled={!canEditContent}
                    value={startValue}
                    onChange={(e) => setStartValue(e.target.value)}
                    className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                  />
                </div>
                <div>
                  <label htmlFor="event-end" className="block text-sm font-medium text-stone-700">
                    End
                  </label>
                  <input
                    id="event-end"
                    type={allDay ? "date" : "datetime-local"}
                    required
                    disabled={!canEditContent}
                    value={endValue}
                    onChange={(e) => setEndValue(e.target.value)}
                    className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                  />
                </div>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor="event-timezone" className="block text-sm font-medium text-stone-700">
                    Timezone
                  </label>
                  <select
                    id="event-timezone"
                    disabled={!canEditContent}
                    value={timezone}
                    onChange={(e) => setTimezone(e.target.value)}
                    className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                  >
                    {timezoneOptions.map((tz) => (
                      <option key={tz} value={tz}>
                        {tz}
                      </option>
                    ))}
                  </select>
                </div>

                <div>
                  <label htmlFor="event-visibility" className="block text-sm font-medium text-stone-700">
                    Visibility
                  </label>
                  <select
                    id="event-visibility"
                    disabled={!canChangeVisibilityAndDelete}
                    value={visibility}
                    onChange={(e) => setVisibility(e.target.value as EventVisibility)}
                    className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                  >
                    <option value="private">Private</option>
                    <option value="household_view">Household View</option>
                    <option value="household_edit">Household Edit</option>
                  </select>
                </div>
              </div>

              <div>
                <label htmlFor="event-recurrence" className="block text-sm font-medium text-stone-700">
                  Recurrence
                </label>
                <select
                  id="event-recurrence"
                  disabled={!canEditContent}
                  value={recurrence}
                  onChange={(e) => setRecurrence(e.target.value as RecurrenceRule)}
                  className="mt-1 block w-full rounded-lg border border-stone-300 px-3 py-2 text-sm text-stone-900 disabled:bg-stone-100"
                >
                  <option value="none">Does not repeat</option>
                  <option value="daily">Daily</option>
                  <option value="weekly">Weekly</option>
                  <option value="monthly">Monthly</option>
                  <option value="yearly">Yearly</option>
                </select>
              </div>

              {editingEvent &&
                editingEvent.visibility !== "private" &&
                editingEvent.last_edited_by_name && (
                  <p className="text-xs text-stone-500">
                    Last edited by {editingEvent.last_edited_by_name}
                  </p>
                )}

              {error && (
                <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
                  {error}
                </p>
              )}

              <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
                {editingEvent && canChangeVisibilityAndDelete ? (
                  confirmingDelete ? (
                    <div className="flex items-center gap-2">
                      <span className="text-xs text-red-700">
                        {editingEvent.recurrence && editingEvent.recurrence !== "none"
                          ? "Delete entire series?"
                          : "Delete this event?"}
                      </span>
                      <button
                        type="button"
                        disabled={deleting}
                        onClick={handleDelete}
                        className="rounded-lg bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-700 disabled:opacity-50"
                      >
                        {deleting ? "Deleting…" : "Confirm Delete"}
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmingDelete(false)}
                        className="rounded-lg border border-stone-300 px-3 py-1.5 text-xs font-medium text-stone-700"
                      >
                        Cancel
                      </button>
                    </div>
                  ) : (
                    <button
                      type="button"
                      onClick={() => setConfirmingDelete(true)}
                      className="rounded-lg border border-red-300 px-3 py-1.5 text-sm font-medium text-red-700 hover:bg-red-50"
                    >
                      Delete
                    </button>
                  )
                ) : (
                  <div />
                )}

                {canEditContent && (
                  <button
                    type="submit"
                    disabled={saving}
                    className="rounded-lg bg-stone-900 px-4 py-2 text-sm font-medium text-white hover:bg-stone-800 disabled:opacity-50"
                  >
                    {saving ? "Saving…" : editingEvent ? "Save Changes" : "Create Event"}
                  </button>
                )}
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
