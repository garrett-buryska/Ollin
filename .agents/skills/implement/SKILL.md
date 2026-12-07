---
name: implement
description: "Implement a piece of work based on a spec or set of tickets."
disable-model-invocation: true
---

Implement the work described by the user in the spec or tickets.

If the user passes a ticket reference, fetch it (and its spec, if any) from the issue tracker and state its title before starting. If the reference is ambiguous, ask.

Before making changes, check whether you are working on a spec with existing tickets:
- For the **first ticket of a spec** (or a standalone ticket with no existing feature branch): run `git fetch origin` and create a feature branch from `origin/main` for the spec/work.
- For **subsequent tickets of a spec**: stay on (or check out) the existing feature branch for that spec instead of creating a new branch from `origin/main`.

Call the Skill tool with "tdd" where possible, at pre-agreed seams.

Run typechecking regularly, single test files regularly, and the full test suite once at the end.

Once done, commit your work to the current branch.

Then call the Skill tool with "code-review" to review the work. Commit any fixes on top.

Finally, if implementing a GitHub issue:
1. Check off any completed acceptance criteria (`- [ ]` → `- [x]`) on the issue.
2. Post a brief summary comment (`gh issue comment <number> --body "..."`) and close the issue directly (`gh issue close <number>`).
3. If this is the **last open ticket of a spec** (no other tickets for the spec remain open) or a standalone ticket on a feature branch: push the branch and open a PR with `gh pr create` (using the `pr` skill template) that references the spec/tickets (e.g. `Closes #<spec-number>` if the spec is a GitHub issue). Otherwise, do not open a PR yet.
