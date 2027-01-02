# Dev notes

- **You may deploy Dingo whenever it's useful**, without asking first and as often as
  needed. Run the tests before, restart it once per deploy, check that it gets ready,
  and go back to the version before if it doesn't: never leave it restarting over and
  over. Pick a moment when no request is running.
- The same goes for `imconnect`, its iMessage connector, which is built from corten-matrix. The
  Matrix bridge in that repo is another program, which needs the owner's explicit permission each time.
- Keep it independent of any messaging platform. What is particular to one belongs
  in its connector, in another repo. `docs/connectors.md` is the contract: change it
  together with `src/connect/connector.go`, and raise `protocol` if old connectors would break.
- `src/agents/sandbox.sb` is what keeps people's requests off the Mac. After a change, check
  that the home folder, `/tmp`, localhost and the local network are still refused.
- **Don't add hard-coded commands.** What people text goes to the agent, which works out what
  they mean. If it can't do something by itself, give it a line to end its answer with, as in
  `src/settings.go`, and say so in its rules. The only texts Dingo answers itself are `stop`,
  `ping`, `auth`, `unauth` and the ones about agents and accounts, such as `login` and `logout`.
- Mail comes from anyone, so the Claude that reads it gets no tools, and its answer only ever
  goes out as text: keep both that way. Claude Code also reads files that a prompt names with
  an `@`, even without tools: `ask` turns that off, and `src/mail.go` writes the `@` another way.
- Git runs on folders that agents have written to, so it stays in `gitProfile`.
- **This repo is public**, every pushed branch and its history included. Keep out tokens, real
  phone numbers, emails, chats, locations and account or database IDs. They belong in
  Dingo's `data/` folder or a gitignored file (`config.yaml`, `allowed.yaml`, `names.yaml`,
  `email/wrangler.local.json`). Use 555 numbers and `example.com` in tests and docs, and
  "the owner" rather than a name. Before pushing, run `gitleaks git --redact --log-opts="--all" .`
  and read the diff for personal details, which gitleaks doesn't catch.

## Where things are

- `src/`: the messages themselves: sessions, queues, commands, memory, reminders,
  mail, updates.
- `src/work/`: a chat's folder, git, merging and GitHub. `src/agents/`: running the
  agents and the sandbox. `src/people/`, `src/texts/`, `src/connect/`: names and
  approval, formatting, and the connector.
- `email/`: the Cloudflare Worker that keeps mail until `src/mail.go` picks it up. Check it
  with `bun run check`.
- Tests are beside what they test. Those that need a whole Dingo are in `src/`.
- `main.go` stays at the top: a running Dingo builds its updates from there.
