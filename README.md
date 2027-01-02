# Dingo

Your coding agent, your setup.\
You text, your group chat texts.\
Full computer tool access and sandboxing for group chats.\
No more weird dependency errors from cloud envs or missing tools.\
It's your setup, it's gonna work.\
The harness breaks, well it can fix itself too and auto update.\
Model agnostic, harness agnostic, add whatever you want.\
Works with Claude Code, Codex, and Antigravity.\
Claude answers as Sonnet, and Opus 5.6 writes the code at high effort.

It works on any messaging platform that has a [connector](docs/connectors.md).\
If you're curious about a free, high performance iMessage connector reach out: hello@yumichael.com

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

- `@dingo fix the header` starts a session in a group, which everyone there shares.
  Tag Dingo again within two hours to go on, reply in a thread, or just answer its
  question.
- A direct chat is one session that carries on. Ask for a new session to start over, anywhere.
  Claude and Codex use medium effort there.
- Changes in a chat stay on one branch, with one preview link, until they are merged, someone
  asks for a new session or the chat is quiet for a week.
- `@dingo merge` puts the latest preview on the main branch. Anyone who may ask for
  changes may do that.
- Texts sent right after one another count as one request and get one answer. In a
  group only the first needs a tag.
- Dingo notes down key details of each chat for later sessions, in `chats/<chat>/memory.md`
  and, by topic, in the `memory/` folder next to it. Ask what it
  remembers to see them, and tell it what to forget.
  The files link to each other with `[[launch]]`, so the chat's folder opens as an Obsidian vault.
- Replying to any message of an older session goes back to it.
- 🐾 on a message means Dingo is on it, ✅ that it is done and ⚠️ that it failed. Of
  texts sent right after one another, only the first gets one.
- `@dingo codex fix the header` picks the agent for that session.
- `@dingo stop` ends the request that is running. There is no time limit otherwise.
- Owners: ask Dingo to update itself, in any words, in a direct message. It installs
  the latest version from `main`.
- Owners: `@dingo codex` sets the chat's agent, `default codex` everyone's, and
  `auth owner/name` gives a group its own repo.
- Owners: `login codex` signs in, or adds another Codex account once this Mac's own login
  works, and calls it after the domain of its email. `login codex work` calls it work. `account codex work` uses it in the chat, `default account codex work` in every chat, and
  `accounts` lists them with their emails. The same works with `claude` and `agy`. Ask Dingo to
  rename one.
- Owners: `login wrangler` signs in to Cloudflare, and `login mcp figma` to one of Claude's MCP servers or
  claude.ai connectors. `login mcp` lists those that need it, and `login mcp all` sends all the links.
  Only chats with `full_access` can use these.
- Other people never get your accounts in a direct chat, and in a group only the one for the
  group's usual agent. For the rest they use their own subscription: they text Dingo
  `login claude`, `login codex` or `login agy`, in the group (with a tag) or directly,
  and get the link in their direct chat. `logout claude` deletes that login, and
  `accounts` shows theirs. Their number or address has to be the one they use in the group.
- Someone who uses their own account can also set up their agents, by asking Dingo in their
  direct chat: instructions in an `AGENTS.md` of their own, skills, and command line tools from
  npm, bun or uv. Those are used for what they ask in every chat, and can't be changed from a
  group. They are in `data/setups/`, stay when they log out, and go when you remove the person.
- These, `stop` and `ping` are the only commands. The agent does everything else.
- Owners with `full_access` can also ask for any of these in their own words in a direct
  message, for that chat, another chat by name, or every chat, and for the rest of the settings: who may
  ask, what to call someone, and whether answers end with the agent's name. "Turn the signature off in
  Family", "let Sam on +15551234567 ask you things". "What are my settings?" shows the defaults and what chats have set for themselves.
- They can also ask there for reminders and tasks: "remind me at 5 to call Sam", "every
  morning at 8 send me my day". See below.

## Reminders and tasks

These work only in the direct messages of an owner with `full_access`, never in groups or for
agents in the sandbox.

- **A reminder** is a text that Dingo sends by itself, which uses nothing of your plan.
- **A task** has an agent do something at that time and texts you the answer. It gets a new
  session, so your conversation carries on as it was; reply to its text to go on with it. If
  the chat is busy, it waits its turn.
- Both can come once, at a time or after a while, or repeat: daily, on weekdays, on some days
  of the week, monthly, yearly or every few hours. Times are in the Mac's time zone, and stay
  the same on the clock when summer time starts or ends.
- Ask what is set to see them, and say which to cancel or change.
- If the Mac was asleep or Dingo wasn't running, what was missed comes once, as soon as it is
  back, and says that it is late.
- There can be 30 at most. A reminder can repeat every 30 minutes and a task every hour, but
  not more often. A task skips a time if it is still busy with the one before.
- Dingo ignores lines in a task's answer that set reminders or tasks, change settings or update
  Dingo. The agent that does it still has full access to your Mac, as in the rest of that chat.

## Mail

Dingo can read the mail sent to an address of yours on Cloudflare, and text you what matters.
It is off until you set it up, and needs an owner with `full_access`:

1. In `email/`, run `bun install` and `bunx wrangler login`, then `./setup.sh`. It puts a small
   Worker and its database on your Cloudflare account, and tells Dingo where they are. Set
   `DINGO_DATA` if it can't find Dingo's `data/` folder.
2. In Cloudflare, under Email Routing, send the address you want to the Worker `dingo-mail`.
   `./setup.sh me@example.com` does this too, if no rule has that address yet.
3. Text Dingo anything, so it knows your chat.

Dingo looks for mail every minute. Good to know:

- **Use an address for just this.** The mail goes nowhere else, and is deleted once Dingo has
  the text for you. Until then the Worker keeps up to 200 mails for two weeks, with the first 8000
  characters of each and only the names of attached files. When it is full, it refuses new ones.
- **Anyone can write to it**, so the Claude that reads it has no tools, files, internet, memory
  or settings, and runs in the sandbox below. All it can do is write you a text, and nothing
  in that text does anything in Dingo. The mail can still lie to you, as any mail can.
- The agent in your chat sees neither the mail nor those texts.
- Claude reads at most 6 times an hour and 30 times a day, up to 10 mails each time. Past that,
  or if Claude can't, you get a list of senders and subjects, at most once an hour.
- It skips obvious junk without telling you.
- To stop it, delete `data/email.json` and the rule in Cloudflare.

## Sandboxing

Agents never stop to ask for permission. Instead, macOS limits what they and the
commands they run can do:

| | In the sandbox |
|---|---|
| Files | Only the chat's own folder and a temporary one, plus the chat's memory, system files and Homebrew programs to read |
| Internet | Public sites, through a proxy inside Dingo |
| Local network, VPNs and this Mac's own services | Blocked |
| Keychain, home folder and other chats | Blocked |
| Git and GitHub | Dingo does these itself, and only for the chat's repos |

- **Direct messages from `full_access` have no sandbox**, except for Codex on some
  work accounts. An agent there can do anything you can, so only list yourself.
- **Codex uses its own sandbox**, set to the same limits. With `full_access`, Dingo
  turns it off if the ChatGPT account allows that. Some workspaces don't, and then
  Codex can only change files in that chat's folder. There's nothing to set up.
- **More accounts** are kept in `data/accounts/`. Claude in the sandbox gets the part
  of its chat's account that works for a few hours, as with this Mac's own login. In a
  `full_access` chat a named account has its own claude.ai connectors, and one request can't
  run longer than the login lasts, which is at least four hours if Claude gives it that
  long. Claude Code's settings, MCP servers and conversations stay the same.
  Each Codex and Antigravity account is a home folder of its own, which shares your settings
  but not your conversations, so a session starts over when its account changes.
- **Each chat in the sandbox has its own folder for agents** in `data/logins/chats/`, as their own
  tools can read all of it. The login in it is denied to them.
- **People's own logins** are in `data/accounts/` too, so you and agents in `full_access` chats
  could use them. Dingo tells people that they are stored on your Mac when they sign in. It only
  uses them for what that person asks in the sandbox, and deletes them when you remove the person.
- **It isn't a guarantee.** A malicious page or package could still get an agent to
  send out the files of that chat, so keep secrets out of its repos.

The rules are in `src/agents/sandbox.sb`, and Codex's in `codexAsk` in
`src/agents/agents.go`.
