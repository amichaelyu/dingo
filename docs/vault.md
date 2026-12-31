# Signing in and filling in forms: design draft

Status: investigation, December 2026. Nothing here is built.

Goal: Dingo can use websites as its owner, with logins from Bitwarden, and no cloud
model ever gets a password. The same goes for personal details in forms, such as an
address or social security number (SSN). A local model helps when autofill can't find the fields.

## Recommendation

Add a small program, the **broker**, that owns both the browser and the vault. Claude
asks it to sign in to a site. The broker fetches the login, fills it in and answers
"signed in" or why not. No model gets the password, the local one included: it only
says which field is which, and ordinary code types the value. Personal details work the
same way: Claude says "put the SSN in this field" and never sees the number.

```
owner's text -> Dingo -> Claude --- open, click, sign_in, fill ---> broker -> browser
                  ^                                                  |  |
                  +------ "Sign in to example.com?" approval --------+  +-> bw (vault)
                                                                     +----> Ollama (which field?)
```

## What we found

### Claude Code's own options

| Option | Works from Dingo (`claude -p`)? | Passwords |
|---|---|---|
| Computer use | No, interactive sessions only. It is also view-only in browsers | Sees the screen |
| Claude in Chrome | Not confirmed for `-p`. Needs Chrome or another Chromium browser | Stops at login pages and CAPTCHAs, and asks a person |
| Playwright MCP | Yes, as an MCP server | `--secrets` swaps names for values, but its docs say it is not a security feature |
| Playwright behind our broker | Yes | Never leave the broker |

So Playwright is the way, but behind the broker. With plain Playwright MCP, Claude can
run JavaScript in the page and read a filled password field back.

### Bitwarden

- `bw` works without a screen. An API key only logs in: reading items still needs
  `bw unlock` with the master password, which gives a session key.
- Avoid `bw serve`. It is a local web server with no password of its own, so any
  program on the machine could read the unlocked vault.
- Agent Access (`aac`), Bitwarden's own tool for agents, hands over one login at a time.
  It fits well, but is an early preview with a changing protocol. Keep the vault behind
  a small interface so it can replace `bw` later.
- Bitwarden's MCP server passes vault values through the model. Not an option here.
- `bw` 2026.4.0 from npm was compromised in April 2026. Install from Homebrew.

### Local model

Compared in Ollama on an M4 with 16 GB, on the HTML of nine public sign-in pages and one
page without a sign-in. `autocomplete` and the input types were removed, because the model
is for pages where those don't help. No login was used.

| Model | Pages right | Average | Memory |
|---|---|---|---|
| `qwen3-vl:8b-instruct` | 10 of 10 | 3.6 s | 6.2 GB |
| `gemma4:e2b` | 10 of 10, but wrote "null" as text once | 0.9 s | 7.5 GB |
| `qwen3.5:4b` | 9 of 10, missed a username field | 2.3 s | 5.7 GB |
| `qwen3.5:2b` | 7 of 10 | 1.3 s | 3.8 GB |

- Use `qwen3-vl:8b-instruct`: no misses, less memory than Gemma, and it can also read a
  screenshot of the empty form when the HTML is no help. The seconds hardly matter in a fallback.
- Ten pages show that it is usable, not how reliable it is. In an earlier try with a
  looser prompt it named a submit button on a page without a sign-in form.
- Loading takes 3 to 8 seconds. Load it only when the rules fail and unload it right after.
- Its answer can be wrong, so code checks it before anything is typed.

## How a sign-in goes

1. Claude calls `sign_in(site)`. It can't pass a password or choose a vault item outside
   the allowed list.
2. The broker checks that the site is allowed. The page and the frame holding the form
   must both be HTTPS and match the item's saved address. Code decides this, never a model.
3. Dingo texts the owner to approve, naming the real domain. Approval is per sign-in at first.
4. The broker stops all other browser commands, then finds the fields:
   1. rules: `autocomplete`, `type=password`, skipping `new-password`;
   2. if they are unclear, the local model picks from a numbered list of controls;
   3. code checks the pick: visible, right type, same form, same allowed address;
   4. still unclear: stop and ask the owner.
5. It fetches that one login, types it, submits, and forgets it. Username-first pages
   repeat step 4 for the password.
6. For a second factor it asks the owner. Keep those codes out of the vault Dingo can
   open, so that one leak isn't enough.
7. Claude gets the browser back only after the password field is gone or emptied, and is
   told only the outcome. No page values, screenshots or traces are kept from steps 4 to 6.

After that the browser profile stays signed in, so most tasks need no password at all.

## How personal details get filled in

They live in Bitwarden as an **Identity** item, which has fields for the name, address,
email, phone, SSN, passport and licence number. Anything else, such as a date of
birth, goes in a hidden custom field. The owner enters them in Bitwarden, never by text:
texts to Dingo reach the cloud model and its saved conversations.

What differs from a password: an identity has no saved address, so nothing in the vault
says which site may have it. The owner's approval is the only check, and has to be exact.

1. Claude reads the empty form and calls `fill` with names, not values:
   `{"e4": "address.street", "e9": "ssn"}`. The names it may use are a fixed list.
2. Code checks each pair: HTTPS, the field is visible, and its label fits the kind of
   detail. If that is unclear, the local model gives a second opinion. If they disagree, ask.
3. Dingo texts the owner the real domain and every detail asked for: "example.com wants
   your **SSN** and address. OK?" This comes before typing, because a page can read a
   field as soon as it is filled, before anything is submitted.
4. The broker types the values. Code handles split boxes, state menus and date formats.
5. Submitting the form is a separate approval.

| Kind | Examples | Approval |
|---|---|---|
| Ordinary | name, address, email, phone | Can be remembered per site |
| Secret | SSN, passport, licence, date of birth, card, bank account | Every time, never remembered. Dingo asks for each by name |

Forms often show details again, on a review page or in an account. So from the first
fill, `read` replaces every known value with its name, `[ssn]` or `[address.street]`, also
when it is written with other spacing or dashes, or only the last four digits of an SSN.
On a page that had a secret detail filled in, screenshots are off until the owner's task ends.
This catches known values, not everything a site may show: documents and pictures can
still hold them. For a page like that, stop and hand over to the owner.

Keep the SSN in a second collection that the broker opens only for an approved request, or
leave it out until there is a form that needs it.

## Keeping it from Claude

In the owner's chat Claude has full access to the owner's account on the Mac. A broker
under the same account hides passwords from the conversation, but Claude could still
read its memory, files or session key if a web page tricked it into trying.

So the broker should run as **its own macOS user**, holding the vault session, browser
profile and logs. Dingo reaches it through a socket that offers only a few commands: `open`,
`read`, `click`, `type`, `sign_in`, `fill`. There is no JavaScript, cookie, network or DevTools access.
This only holds while agents can't use `sudo` without a password.

Further limits:

- A **separate Bitwarden account** for Dingo that sees one shared collection. A free
  organization allows two users and two collections. Leave out the main email, banks
  and Bitwarden itself: they can reset everything else.
- Only the owner's direct chat. Group agents never get the socket.
- `sign_in` and `fill` in the log with time, site, names of the details and outcome, never values.
- Signed-in pages can carry hostile text. Buying, sending, deleting and changing account
  settings need their own approval.

## Not getting accounts banned

Nothing guarantees this. Some sites forbid automation, and then the answer is not to
automate them. What keeps the risk low is behaving like what it is, one person's assistant:

- Use an API or OAuth where there is one, above all for Google, which refuses sign-ins
  from automated browsers.
- Check a site's terms before adding it to the allowed list.
- Use real Chrome with a window and one lasting profile, on the home connection. New
  devices and repeated sign-ins are what trigger checks. Chrome 136 and later need
  a profile folder of their own for remote control.
- Let the owner do the first sign-in by hand where a site is picky.
- One task at a time, at a modest pace, with no bulk work and no retry loops: one failed
  password stops the attempt.
- At a CAPTCHA or "unusual activity" page, stop and hand over to the owner.

We won't build fingerprint spoofing, CAPTCHA solving or rotating proxies. They break
sites' rules, break often, and turn a mild block into a ban. Web Bot Auth, which lets
agents identify themselves, is for registered operators, so it doesn't help one person yet.

## Steps

1. Broker with Chrome and `open`, `read`, `click`, `type`, under its own user. No vault.
   The owner signs in by hand. This may already cover most needs.
2. `sign_in` with `bw`, the rules and approval by text, on two or three low-risk sites.
3. `fill` with ordinary details, and the masking in `read`.
4. The local model as fallback. First measure it on the pages where the rules failed, and
   on address and SSN forms, which it hasn't been tried on.
5. Secret details, once masking has held up on real forms.
6. Look at `aac` again once it is stable.

## Open questions

- Which sites come first? That decides whether an API does the job better.
- Who unlocks the vault after a restart: the owner each time, or a master password in the
  broker user's Keychain? The first is safer, the second works unattended.
- A window needs the broker's user to be logged in on the Mac. Does fast user switching
  keep Chrome working in the background? To be tested in step 1.
- Which forms need the SSN? If it is one or two a year, typing it by hand is safer than
  storing it where a program can reach it.
- Go has no official Playwright, so the broker would be a small TypeScript program.

## Sources

- [Claude Code: computer use](https://code.claude.com/docs/en/computer-use), [Chrome](https://code.claude.com/docs/en/chrome)
- [Playwright MCP](https://github.com/microsoft/playwright-mcp), [Chrome's remote debugging change](https://developer.chrome.com/blog/remote-debugging-port)
- [Bitwarden CLI](https://bitwarden.com/help/cli/), [Agent Access](https://github.com/bitwarden/agent-access), [organizations](https://bitwarden.com/help/about-organizations/), [npm incident](https://community.bitwarden.com/t/bitwarden-statement-on-checkmarx-supply-chain-incident/96127)
- [Google sign-in and automated browsers](https://github.com/microsoft/playwright/issues/19420), [Web Bot Auth](https://developers.cloudflare.com/bots/reference/bot-verification/web-bot-auth/)
