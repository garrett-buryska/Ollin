import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CalendarView } from "./CalendarView";

const currentMember = {
  id: "m-1",
  username: "admin",
  role: "admin" as const,
};

const sampleEvents = [
  {
    id: "ev-1",
    owner_id: "m-1",
    owner_name: "admin",
    title: "Dentist Appointment",
    description: "Routine checkup",
    start_at: "2026-12-10T15:00:00Z",
    end_at: "2026-12-10T16:00:00Z",
    all_day: false,
    timezone: "UTC",
    visibility: "private" as const,
    created_at: "2026-12-01T12:00:00Z",
    updated_at: "2026-12-01T12:00:00Z",
  },
  {
    id: "ev-2",
    owner_id: "m-2",
    owner_name: "bob",
    title: "Family Dinner",
    description: "Sunday roast",
    start_at: "2026-12-13T00:00:00Z",
    end_at: "2026-12-13T23:59:59Z",
    all_day: true,
    timezone: "UTC",
    visibility: "household_view" as const,
    created_at: "2026-12-01T12:00:00Z",
    updated_at: "2026-12-01T12:00:00Z",
  },
];

describe("CalendarView", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders Month, Week, and Day views and navigates dates", async () => {
    const fetchMock = vi.fn().mockImplementation(() =>
      Promise.resolve(
        new Response(JSON.stringify({ events: sampleEvents }), { status: 200 }),
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(
      <CalendarView
        currentMember={currentMember}
        initialDate={new Date("2026-12-10T12:00:00Z")}
      />,
    );

    // Month view is active by default and displays December 2026 + events
    expect(await screen.findByText("December 2026")).toBeInTheDocument();
    expect(screen.getByText("Dentist Appointment")).toBeInTheDocument();
    expect(screen.getByText("Family Dinner")).toBeInTheDocument();

    // Switch to Week view
    await user.click(screen.getByRole("button", { name: /^week$/i }));
    expect(screen.getByTestId("calendar-week-view")).toBeInTheDocument();
    expect(screen.getByText("Dentist Appointment")).toBeInTheDocument();

    // Switch to Day view
    await user.click(screen.getByRole("button", { name: /^day$/i }));
    expect(screen.getByTestId("calendar-day-view")).toBeInTheDocument();
    expect(screen.getByText("Dentist Appointment")).toBeInTheDocument();
    expect(screen.getByText("Routine checkup")).toBeInTheDocument();

    // Navigate to Next day
    await user.click(screen.getByRole("button", { name: /next/i }));
    await waitFor(() => {
      expect(screen.queryByText("Dentist Appointment")).not.toBeInTheDocument();
    });
  });

  it("creates an all-day event, edits visibility, and deletes with confirmation", async () => {
    const createdEvent = {
      id: "ev-new",
      owner_id: "m-1",
      owner_name: "admin",
      title: "Holiday",
      description: "Day off",
      start_at: "2026-12-25T00:00:00Z",
      end_at: "2026-12-25T23:59:59Z",
      all_day: true,
      timezone: "America/Chicago",
      visibility: "private" as const,
      created_at: "2026-12-01T12:00:00Z",
      updated_at: "2026-12-01T12:00:00Z",
    };
    const updatedEvent = {
      ...createdEvent,
      visibility: "household_edit" as const,
    };

    const fetchMock = vi
      .fn()
      // Initial GET /api/events
      .mockResolvedValueOnce(new Response(JSON.stringify({ events: [] }), { status: 200 }))
      // POST /api/events
      .mockResolvedValueOnce(new Response(JSON.stringify({ event: createdEvent }), { status: 201 }))
      // PUT /api/events/ev-new
      .mockResolvedValueOnce(new Response(JSON.stringify({ event: updatedEvent }), { status: 200 }))
      // DELETE /api/events/ev-new
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(
      <CalendarView
        currentMember={currentMember}
        initialDate={new Date("2026-12-10T12:00:00Z")}
      />,
    );

    await screen.findByText("December 2026");

    // Open New Event modal
    await user.click(screen.getByRole("button", { name: /new event/i }));
    await user.type(screen.getByLabelText(/title/i), "Holiday");
    await user.type(screen.getByLabelText(/description/i), "Day off");
    await user.click(screen.getByLabelText(/all-day event/i));

    const startInput = screen.getByLabelText(/^start$/i);
    const endInput = screen.getByLabelText(/^end$/i);
    await user.clear(startInput);
    await user.type(startInput, "2026-12-25");
    await user.clear(endInput);
    await user.type(endInput, "2026-12-25");

    await user.selectOptions(screen.getByLabelText(/timezone/i), "America/Chicago");
    expect((screen.getByLabelText(/visibility/i) as HTMLSelectElement).value).toBe("private");

    await user.click(screen.getByRole("button", { name: /create event/i }));
    expect(await screen.findByText("Holiday")).toBeInTheDocument();

    // Open the created event, switch visibility to Household Edit, and save
    await user.click(screen.getByRole("button", { name: "Holiday" }));
    await user.selectOptions(screen.getByLabelText(/visibility/i), "household_edit");
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/events/ev-new",
        expect.objectContaining({ method: "PUT" }),
      );
    });

    // Open again and delete with confirmation
    await user.click(screen.getByRole("button", { name: "Holiday" }));
    await user.click(screen.getByRole("button", { name: /^delete$/i }));
    expect(screen.getByText(/delete this event\?/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /confirm delete/i }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/events/ev-new",
        expect.objectContaining({ method: "DELETE" }),
      );
    });
    expect(screen.queryByText("Holiday")).not.toBeInTheDocument();
  });

  it("creates, edits, and deletes a recurring event series", async () => {
    const baseSeries = {
      id: "ev-rec-1",
      owner_id: "m-1",
      owner_name: "admin",
      title: "Weekly Sync",
      description: "Team check-in",
      start_at: "2026-12-03T15:00:00Z",
      end_at: "2026-12-03T16:00:00Z",
      all_day: false,
      timezone: "UTC",
      visibility: "private" as const,
      recurrence: "weekly" as const,
      created_at: "2026-12-01T12:00:00Z",
      updated_at: "2026-12-01T12:00:00Z",
    };
    const expandedWeekly = [
      {
        ...baseSeries,
        start_at: "2026-12-03T15:00:00Z",
        end_at: "2026-12-03T16:00:00Z",
        series_start_at: baseSeries.start_at,
        series_end_at: baseSeries.end_at,
      },
      {
        ...baseSeries,
        start_at: "2026-12-10T15:00:00Z",
        end_at: "2026-12-10T16:00:00Z",
        series_start_at: baseSeries.start_at,
        series_end_at: baseSeries.end_at,
      },
    ];
    const updatedSeries = {
      ...baseSeries,
      title: "Daily Sync",
      recurrence: "daily" as const,
    };
    const expandedDaily = [
      {
        ...updatedSeries,
        start_at: "2026-12-03T15:00:00Z",
        end_at: "2026-12-03T16:00:00Z",
        series_start_at: updatedSeries.start_at,
        series_end_at: updatedSeries.end_at,
      },
      {
        ...updatedSeries,
        start_at: "2026-12-04T15:00:00Z",
        end_at: "2026-12-04T16:00:00Z",
        series_start_at: updatedSeries.start_at,
        series_end_at: updatedSeries.end_at,
      },
    ];

    const fetchMock = vi
      .fn()
      // Initial GET
      .mockResolvedValueOnce(new Response(JSON.stringify({ events: [] }), { status: 200 }))
      // POST /api/events
      .mockResolvedValueOnce(new Response(JSON.stringify({ event: baseSeries }), { status: 201 }))
      // Reload GET after creating recurring event
      .mockResolvedValueOnce(new Response(JSON.stringify({ events: expandedWeekly }), { status: 200 }))
      // PUT /api/events/ev-rec-1
      .mockResolvedValueOnce(new Response(JSON.stringify({ event: updatedSeries }), { status: 200 }))
      // Reload GET after editing recurring event
      .mockResolvedValueOnce(new Response(JSON.stringify({ events: expandedDaily }), { status: 200 }))
      // DELETE /api/events/ev-rec-1
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    const user = userEvent.setup();
    render(
      <CalendarView
        currentMember={currentMember}
        initialDate={new Date("2026-12-10T12:00:00Z")}
      />,
    );

    await screen.findByText("December 2026");

    // Create a weekly recurring event
    await user.click(screen.getByRole("button", { name: /new event/i }));
    await user.type(screen.getByLabelText(/title/i), "Weekly Sync");
    await user.selectOptions(screen.getByLabelText(/recurrence/i), "weekly");
    await user.click(screen.getByRole("button", { name: /create event/i }));

    // Both expanded weekly occurrences appear
    expect(await screen.findAllByRole("button", { name: "Weekly Sync" })).toHaveLength(2);
    const postCall = fetchMock.mock.calls[1];
    expect(JSON.parse(postCall[1].body as string).recurrence).toBe("weekly");

    // Click the second occurrence (Dec 10); modal should load the series anchor start/end (Dec 03)
    const occButtons = screen.getAllByRole("button", { name: "Weekly Sync" });
    await user.click(occButtons[1]);
    expect((screen.getByLabelText(/recurrence/i) as HTMLSelectElement).value).toBe("weekly");
    expect((screen.getByLabelText(/^start$/i) as HTMLInputElement).value).toMatch(/^2026-12-03T/);

    // Edit entire series to Daily Sync
    const titleInput = screen.getByLabelText(/title/i);
    await user.clear(titleInput);
    await user.type(titleInput, "Daily Sync");
    await user.selectOptions(screen.getByLabelText(/recurrence/i), "daily");
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    expect(await screen.findAllByRole("button", { name: "Daily Sync" })).toHaveLength(2);
    const putCall = fetchMock.mock.calls[3];
    expect(putCall[0]).toBe("/api/events/ev-rec-1");
    expect(JSON.parse(putCall[1].body as string).recurrence).toBe("daily");

    // Delete entire series with confirmation
    await user.click(screen.getAllByRole("button", { name: "Daily Sync" })[0]);
    await user.click(screen.getByRole("button", { name: /^delete$/i }));
    expect(screen.getByText(/delete entire series\?/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /confirm delete/i }));

    await waitFor(() => {
      expect(screen.queryByText("Daily Sync")).not.toBeInTheDocument();
    });
  });
});
