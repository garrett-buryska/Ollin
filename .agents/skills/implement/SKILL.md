---
name: implement
description: "Implement a piece of work based on a spec or set of tickets."
disable-model-invocation: true
---

Implement the work described by the user in the spec or tickets.

If the user passes a ticket reference, fetch it (and its spec, if any) from the issue tracker and state its title before starting. If the reference is ambiguous, ask.

If you are on `main`, create a feature branch for the ticket before making changes.

Call the Skill tool with "tdd" where possible, at pre-agreed seams.

Run typechecking regularly, single test files regularly, and the full test suite once at the end.

Once done, commit your work to the current branch.

Then call the Skill tool with "code-review" to review the work. Commit any fixes on top.

Finally, if implementing a GitHub issue:
1. Check off any completed acceptance criteria (`- [ ]` → `- [x]`) on the issue.
2. Push the branch and open a PR with `gh pr create` (using the `pr` skill template) that includes `Closes #<number>` in the body so merging the PR automatically closes the issue.
