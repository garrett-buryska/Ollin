# Ollin

A self-hosted, offline-first homeserver platform for a single **Household**, providing **Ollin Core** (authentication, **Admin** dashboard, and **App** orchestration) and attachable **Apps**.

## Language

**Ollin Core**:
The base server providing **Household** management, **Member** authentication/SSO, **Audit Entries**, and the **Admin** dashboard for attaching **Apps**.
_Avoid_: Platform, host, monolith

**App**:
An installable, containerized capability (first-party or community-built) attached to **Ollin Core** with its own isolated database and subdomain routing.
_Avoid_: Plugin, module, extension, addon

**App Manifest**:
A JSON descriptor (`ollin-app.json`) declaring an **App**'s OCI image, HTTP port, healthcheck, database requirement, and authentication mode.
_Avoid_: Plugin config, spec file

**Catalog**:
A curated index of official **Apps** that an **Admin** can browse and attach to **Ollin Core** from the dashboard.
_Avoid_: App store, marketplace, registry

**App Launcher**:
The navigation grid shared across **Ollin Core** and **Apps** that lets a **Member** switch between **Ollin Core** and any running attached **App**.
_Avoid_: App switcher, suite grid, app drawer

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
