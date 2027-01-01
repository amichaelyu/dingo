# Dev notes

- **You may deploy Dingo whenever it's useful**, without asking first and as often as
  needed. Run the tests before, restart it once per deploy, check that it gets ready,
  and go back to the version before if it doesn't: never leave it restarting over and
  over. Pick a moment when no request is running.
- Keep it independent of any messaging platform. What is particular to one belongs
  in its connector, in another repo. `docs/connectors.md` is the contract: change it
  together with `src/connect/connector.go`, and raise `protocol` if old connectors would break.
- `src/agents/sandbox.sb` is what keeps people's requests off the Mac. After a change, check
  that the home folder, `/tmp`, localhost and the local network are still refused.
- Git runs on folders that agents have written to, so it stays in `gitProfile`.

## Where things are

- `src/`: the messages themselves: sessions, queues, commands, memory, reminders,
  updates.
- `src/work/`: a chat's folder, git, merging and GitHub. `src/agents/`: running the
  agents and the sandbox. `src/people/`, `src/texts/`, `src/connect/`: names and
  approval, formatting, and the connector.
- Tests are beside what they test. Those that need a whole Dingo are in `src/`.
- `main.go` stays at the top: a running Dingo builds its updates from there.
