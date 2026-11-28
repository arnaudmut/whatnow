# whatnow integrations: Forgejo

Forgejo uses the shared ticket picker in `2026-10-12-whatnow-integrations-design.md` and
`2026-10-12-whatnow-jira-design.md`. It pulls open issues from repositories owned by the token's
user, which keeps unrelated issues on a public forge such as Codeberg out of the morning.

- **Settings.** `forgejo` requires an **Address** and a secret **Access token** with read access
  to issues and the user. The address accepts HTTP or HTTPS and may end with a slash. The client
  sends `Authorization: token <token>` to that address and treats redirects as errors.
- **Pull.** Within 30 seconds, `GET /api/v1/user` finds the login and
  `GET /api/v1/repos/issues/search?state=open&type=issues&owner=<login>&limit=50` fetches one page.
  `More` is `X-Total-Count` minus the number shown, floored at zero. A missing header means zero.
- **Tickets.** One source labeled with the host keeps Forgejo's order. The key is
  `<owner>/<repo>#<number>` and the title is `<repo>#<number> <title>`. Notes preserve the Markdown
  body and are empty when it is null. The link is `html_url`.
- **Errors.** An invalid address, a network failure or timeout, a rejected token (`401` or `403`),
  another HTTP status, and an unexpected response each get a message that omits the token.
- **Wiring.** Both app modes register Forgejo after Linear. Hosted mode uses the guarded HTTP
  client. Sending issues from the user's computer is unavailable. The Playwright fake supplies
  its loopback address through settings and verifies that adding and skipping issues keeps them
  out of the next pull.
