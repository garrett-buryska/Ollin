# Ollin

A self-hosted, offline-first homeserver for a single **Household**, providing **Calendar**, **Notes**, and **Passkey** / 2FA authentication.

## Language

**Household**:
The single home or family group served by one Ollin server instance.
_Avoid_: Tenant, organization, workspace

**Member**:
A person with an account in the **Household** who owns private items and can share or view shared items.
_Avoid_: User, client, customer

**Admin**:
A **Member** with privileges to manage the **Household**, **Members**, and **Invites**, initially seeded from `.env` on first startup.
_Avoid_: Superuser, root

**Invite**:
A single-use, expiring token created by an **Admin** that allows a new **Member** to register an account in the **Household**.
_Avoid_: Registration link, signup token

**Note**:
A text document owned by a **Member** (stored as Markdown with a rich-text or Markdown editor), private by default or shared with the **Household**.
_Avoid_: Page, memo, post

**Event**:
A scheduled calendar entry owned by a **Member**, supporting all-day and recurring schedules, private by default or shared with the **Household**.
_Avoid_: Appointment, meeting, reminder

**Audit Entry**:
An immutable record of a security action or a change to a **Household**-shared **Note** or **Event**, capturing who acted and when.
_Avoid_: Activity log, history, event log
