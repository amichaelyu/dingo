# Dingo

An assistant you text. It runs Claude Code, Codex or Antigravity on GitHub repos
and answers with the result, and with a preview link if it changed something.

It works on any messaging platform that has a [connector](docs/connectors.md).

## Setup

Dingo runs on a Mac, from one folder:

```
bin/dingo         ./build.sh, then copy dist/dingo
bin/...           the connector
config.yaml
```

```yaml
connector: [bin/my-connector, run]
owner_name: Alex
owners: ["+15551234567"]        # may approve people and change settings
full_access: ["+15551234567"]   # their direct messages get an agent without limits
trigger: dingo                  # @dingo in groups
max_gb: 50
source: git@github.com:me/dingo.git   # its own code, to update itself from
repos:
  owner/name:
    base: main
    preview: https://{branch}.example.pages.dev   # optional
```

Start it with `bin/dingo run`. It needs `git` with access to the repos, and the
agents: `claude`, `codex`, `agy`.

## Use

- `@dingo fix the header` starts a session in a group, with its own thread. Reply
  there to go on, tag Dingo again within half an hour, or just answer its question.
- A direct chat is one session that carries on. `new` starts over, anywhere.
- `@dingo merge` puts the latest preview on the main branch. Anyone who may ask for
  changes may do that.
- Texts sent right after one another count as one request and get one answer.
- Dingo notes down key details of each chat for later sessions. `@dingo memory`
  shows them and `@dingo forget 3` removes one.
- Replying to any message of an older session goes back to it.
- 🐾 on a message means Dingo is on it, ✅ that it is done and ⚠️ that it failed.
- `@dingo codex fix the header` picks the agent for that session.
- `@dingo stop` ends the request that is running. There is no time limit otherwise.
- Owners: ask Dingo to update itself, in any words, in a direct message. It installs
  the latest version from `main`.
- Owners: `@dingo codex` sets the chat's agent, `default codex` everyone's, and
  `login codex` signs in. `allow <number> <name>`, `remove <number>` and `list`
  manage who may ask, `name <number> <name>` only says what to call someone; `auth owner/name` gives a group its own repo.

## Safety

Agents never stop to ask for permission. Outside the direct messages of someone
with full access, a macOS sandbox sets the limits instead: the chat's folder, a
temporary folder of its own, and the public internet. `src/agents/sandbox.sb` has the rules
for Claude and Antigravity. Codex applies the same ones in its own sandbox, see
`codexAsk` in `src/agents/agents.go`. Dingo does the git work itself, outside.
