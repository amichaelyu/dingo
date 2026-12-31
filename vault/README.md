# dingo-web

Lets Dingo use websites as its owner without any cloud model seeing a password, address or
SSN. The reasons behind it are in [docs/vault.md](../docs/vault.md).

- **A Claude with only these tools** (`src/tools.ts`) does the task: it opens pages, reads them,
  types ordinary text, and says which field is which when the broker is stuck. It has web
  search but no shell and no files, and runs in a sandbox (`src/claude.sb`) that keeps it from
  the owner's files, other programs and this Mac's own services. A page that tricks it
  can't reach the Mac.
- **A second Claude** checks a site's address before anything private goes there. If it
  says the site is fake, nothing goes in. Otherwise its opinion goes into the approval.
- **The broker** (`src/broker.ts`) holds the browser and the vault, and types the values.
- **A local model** finds fields that the rules in `src/fields.ts` can't. It gets no values.
- **The owner** approves every sign-in, fill and send, in Telegram.

Once something secret is filled in, Claude sees nothing of that tab until it is closed.

## Set up

Once, at the Mac:

1. `brew install --cask google-chrome`, and `ollama pull qwen3-vl:8b-instruct`.
2. In Bitwarden, make a separate account for Dingo and share only what it may use. Each
   login needs the exact address of its sign-in page. Personal details go in one Identity
   item, with the date of birth in a hidden field `birthdate`, as 1990-01-31.
3. `cd vault && bun install && ./setup.sh`, and do what it says at the end.

After a restart, type the vault's master password when it asks. To update it, run
`./setup.sh` again. Dingo's own updates don't touch it.

### A user of its own

The sandbox holds the Claude that sees websites. Dingo's own Claude has full access to the
owner's account, so if something tricked that one, it could get at a broker in the same
account. Before real passwords, cards or an SSN go in, give the broker its own macOS user:

1. In System Settings, add a **Standard** user named `dingovault`, and log in as it once.
2. Remove the first one: `launchctl bootout gui/$(id -u)/com.dingo.vault`, then its folder
   in `~/Library/Application Support/DingoVault` and `~/.config/dingo-vault`.
3. `sudo ./setup.sh --own-user`. After a restart, log in as `dingovault` too.

## Use

`bin/dingo-web task "what to do"` in the installed folder starts that Claude and prints its answer. What was done is in `~/.config/dingo-vault/log.jsonl`
of the account it runs in, without any values.
