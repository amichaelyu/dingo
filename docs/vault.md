# Signing in and filling in forms: design draft

Status: December 2026. The broker in [vault/](../vault/README.md) is built and was tried on made-up
pages with made-up details. It hasn't run as its own user, with a real vault or on real sites.
Where this page and the code differ, "What was built" below says why.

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
                                                                     |  |
owner's phone <--- "Sign in to example.com?", texted by Dingo --------+  +-> bw (vault)
                                                                     +----> Ollama (which field?)
```

## What was built

- Approvals and sign-in codes are texts from Dingo, over its iMessage connection. Dingo's code
  catches the answers, so no agent sees them. Nothing is remembered: every
  sign-in, fill and send is approved, ordinary details too.
- The second Claude checks each address first. "Bad" stops it, anything else is shown
  with the approval.
- The commands are tools of Dingo's Claude in the owner's chat, which isn't sandboxed: the owner
  chose one agent with one setup. A page that tricks it could have it go around the tools, so
  real passwords, cards and an SSN call for the broker's own user. For less than that, `setup.sh`
  can run the broker in the owner's own account.
- The site list is the vault itself: a login only goes to exactly an address saved with it.
- Claude helps when the broker is stuck: it gets the empty fields and says which is which. Code
  checks that, and the approval shows each detail next to the field's own label.
- `read` hides anything that looks like an SSN or card number, whatever the number is, so
  what is hidden gives nothing away. Ordinary details are hidden only on the site they went to.
- From a tab with a secret in it Claude only learns whether the form was sent, whether
  something wasn't accepted, and which kinds of details a next form asks for.
- Fields in another site's frame, as many card forms have, are left to the owner.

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
   must both be HTTPS and have exactly the origin on the broker's own site list. Bitwarden's
   usual match, by base domain, also lets in other subdomains. Code decides this, never a
   model, and checks again right before typing.
3. The broker asks the owner to approve, naming the real domain, see "Approval" below.
4. The broker stops all other browser commands, then finds the fields:
   1. rules: `autocomplete`, `type=password`, skipping `new-password`;
   2. if they are unclear, the local model picks from a numbered list of controls;
   3. code checks the pick: visible, right type, same form, same allowed address;
   4. still unclear: stop and ask the owner.
5. It fetches that one login, types it, submits, and forgets it. Username-first pages
   repeat step 4 for the password.
6. For a second factor it asks the owner, on the same channel. Keep those codes out of the vault Dingo can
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
3. The broker asks the owner, with the real domain and every detail: "example.com wants
   your **SSN** and address. OK?" This comes before typing, because a page can read a
   field as soon as it is filled, before anything is submitted.
4. The broker types the values. Code handles split boxes, state menus and date formats.
5. Submitting the form is a separate approval.

| Kind | Examples | Approval |
|---|---|---|
| Ordinary | name, address, email, phone | Can be remembered per site |
| Secret | SSN, passport, licence, date of birth, card, bank account | Every time, never remembered. Dingo asks for each by name |

Forms often show details again, on a review page or in an account. For ordinary details,
`read` puts names such as `[address.street]` in their place. That is tidiness, not
protection: a page can show a value reversed, in pieces or as a picture.

After a **secret** detail is filled in, Claude gets no page content at all, only the outcome,
until the owner has finished and that tab is closed. Masking an SSN would even give it
away: on a page listing 0000 to 9999, the one that gets masked is its last four digits.

Leave the SSN out of this vault until there is a form that really needs it. A second
collection doesn't protect it, as unlocking the account most likely opens both.

## Keeping it from Claude

In the owner's chat Claude has full access to the owner's account on the Mac. A broker
under the same account hides passwords from the conversation, but Claude could still
read its memory, files or session key if a web page tricked it into trying.

So the broker should run as **its own macOS user**, holding the vault session, browser
profile and logs. Dingo reaches it through a socket that offers only a few commands: `open`,
`read`, `click`, `type`, `sign_in`, `fill`. There is no JavaScript, cookie, network or DevTools access.
This only holds if Claude can't change what the broker runs:

- Homebrew's programs belong to the owner's account, so Claude could replace `bw` or `node`.
  The broker needs its own copies of its runtime, `bw` and Chrome, owned by root, and
  Dingo's updater never touches them. The site list stays with the broker too.
- Agents can't use `sudo` without a password now, but could plant a fake one that records
  it. A daily account without admin rights avoids that.

### Approval

The questions go out through Dingo's iMessage connection, which the owner chose over a second
app. Dingo's code catches the answers before any agent sees them, second-factor codes included.
An answer counts only if it was sent after the question, in the owner's direct chat, and each
one works once, for one origin and list of details, for 5 minutes.

The weak spot: Claude runs as the same user as Dingo, so if a page tricked it, it could answer
the broker itself. That stays true when the broker has its own user. What still holds then is
that values can't be read from the vault, that a login only goes to its saved address, and the
address check. If that isn't enough, the broker needs a messaging login that only its own user
can read, for example its own copy of imconnect. That hasn't been tried.

### A second Claude as a checker

A separate Claude, given only the address and the names of the details, can warn about
lookalike names or point out that the official site is elsewhere. It gets no tools that
reach the broker. Its warning goes into the approval message. It never replaces the
exact match or the owner's approval, and it can't tell that a real site was hacked.

Further limits:

- A **separate Bitwarden account** for Dingo that sees one shared collection. A free
  organization allows two users and two collections. Leave out the main email, banks
  and Bitwarden itself: they can reset everything else.
- Only the owner's direct chat. Group agents never get the socket.
- `sign_in` and `fill` in the log with time, site, names of the details and outcome, never values.
- Signed-in pages can carry hostile text, and the broker only sees clicks, so it can't
  reliably stop Claude from buying, sending or deleting. Signing in means trusting Claude
  with that whole account. Leave out sites where that isn't acceptable.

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

1. The broker's own user and root-owned programs, with Chrome and `open`, `read`, `click`,
   `type`. No vault. The owner signs in by hand on two or three low-risk sites. This may
   already cover most needs.
2. The approval channel, then `sign_in` with `bw` and the rules.
3. `fill` with ordinary details.
4. Only if needed: the local model as fallback, tried first on pages where the rules
   failed and on address forms.
5. Secret details last, if at all. Until then the owner types them.

Look at `aac` again once it is stable.

## Open questions

- Which sites come first? That decides whether an API does the job better.
- Who unlocks the vault after a restart: the owner each time, or a master password in the
  broker user's Keychain? The first is safer, the second works unattended.
- A window needs the broker's user to be logged in on the Mac. With FileVault on there is no
  automatic login, so someone has to log it in after each restart. Whether Chrome keeps
  working while another user is on screen is to be tested in step 1.
- How does the owner get to that window from elsewhere, to sign in by hand? Screen Sharing?
- Which forms need the SSN? If it is one or two a year, typing it by hand is safer than
  storing it where a program can reach it.
- Go has no official Playwright, so the broker would be a small TypeScript program.

## Sources

- [Claude Code: computer use](https://code.claude.com/docs/en/computer-use), [Chrome](https://code.claude.com/docs/en/chrome)
- [Playwright MCP](https://github.com/microsoft/playwright-mcp), [Chrome's remote debugging change](https://developer.chrome.com/blog/remote-debugging-port)
- [Bitwarden CLI](https://bitwarden.com/help/cli/), [Agent Access](https://github.com/bitwarden/agent-access), [organizations](https://bitwarden.com/help/about-organizations/), [npm incident](https://community.bitwarden.com/t/bitwarden-statement-on-checkmarx-supply-chain-incident/96127)
- [Google sign-in and automated browsers](https://github.com/microsoft/playwright/issues/19420), [Web Bot Auth](https://developers.cloudflare.com/bots/reference/bot-verification/web-bot-auth/)
