# whatnow integrations: GitHub Projects

A GitHub Project uses the shared ticket picker in `2026-10-12-whatnow-integrations-design.md` and
`2026-10-12-whatnow-jira-design.md`. It offers the open issues and pull requests on the board, and
follows them, so closing a ticket finishes its task in whatnow at the next pull.

- **Settings.** `github` requires a **Project** address and a secret **Access token** with read
  access to projects and to the board's repositories. The address is the one the browser shows,
  `https://github.com/users/<login>/projects/<number>` or
  `https://github.com/orgs/<login>/projects/<number>`, and may end in a view.
- **Pull.** Within 30 seconds, one GraphQL request reads a page of up to 100 items of the user's or
  the organization's `projectV2`, and a pull reads at most three pages. `More` is the item count
  past the pages read.
- **Tickets.** One source labeled with the project's title, in the board's order. Only an open issue
  or pull request whose Status isn't "Done" is offered: a draft, an archived item and a closed
  ticket stay out. The key is `<owner>/<repo>#<number>` and the title `<repo>#<number> <title>`.
  Notes are the board's select and text fields, Title left out, as one line, then the body. The
  link is the ticket's `url`.
- **Following.** `github` is a `Tracker`. On each pull the runner hands it every open task's links,
  and the links of the tickets it closed before. It asks in requests of at most 50 tickets, each
  `repository(owner, name).issue(number)` or `.pullRequest(number)`, and reports a ticket that is
  closed or merged. Only a link on its own host whose label is the ticket's key is asked about, so
  another integration's ticket, or a link in passing, is left alone, as is a ticket GitHub can't
  find. The runner marks the open tasks done in one batch, and offers a ticket the source reopened
  past its done task for as long as a done or dropped task holds it. A task ticked off by hand keeps
  its ticket hidden.
- **Errors.** An invalid address, a network failure or timeout, a rejected token (`401`, `403`, or
  GraphQL `FORBIDDEN`, `UNAUTHORIZED`, `INSUFFICIENT_SCOPES`), a project GitHub can't find, a
  closed project, another HTTP status, and an unexpected response each get a message that omits the
  token. When the lookup fails, the pull shows why and offers nothing.
- **Wiring.** Both app modes register GitHub after Forgejo. Hosted mode uses the guarded HTTP
  client. The endpoint is GitHub's, or `Options.GitHubURL` for a fake. The Playwright fake answers
  GraphQL on a loopback address and verifies that a picked ticket's task is marked done once the
  fake closes it, and offered again once the fake reopens it.
