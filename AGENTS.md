# Dev notes

- **Never deploy without explicit authorization**: copying a binary to a host, or
  installing, starting or restarting Dingo. Approval for one deploy doesn't carry
  over to the next.
- Keep it independent of any messaging platform. What is particular to one belongs
  in its connector, in another repo. `docs/connectors.md` is the contract: change it
  together with `connector.go`, and raise `protocol` if old connectors would break.
- `sandbox.sb` is what keeps people's requests off the Mac. After a change, check
  that the home folder, `/tmp`, localhost and the local network are still refused.
- Git runs on folders that agents have written to, so it stays in `gitProfile`.
