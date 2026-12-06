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
});
