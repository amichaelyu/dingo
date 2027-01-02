# Connectors

Dingo doesn't know any messaging platform. It starts a connector, a program
that does, and the two trade messages. To put Dingo on another platform, write
a connector for it; nothing in Dingo has to change.

```yaml
# config.yaml: the program and its arguments. A path is relative to Dingo's folder.
connector: [bin/my-connector, run]
```

## Rules

- Each message is one JSON object on one line: events on the connector's stdout,
  requests on its stdin. Anything on stderr goes to Dingo's log.
- `DINGO_DATA`, also the working directory, is a folder for the connector's own
  files, such as its login. Dingo uses `state.json`, `reminders.json`, `email.json`,
  `email-state.json`, `jobs/`, `git/` and `logins/` in it.
- Signing in is the connector's business, for example with a command of its own.
- When stdin closes, exit. When the connection is lost for good, exit with an
  error: Dingo stops too, and whatever runs Dingo starts both again.
- Ignore requests and fields you don't know.

## Events

First, once connected:

```json
{"type":"ready","protocol":1,"name":"My platform","features":["threads","typing","contacts","formatting","reactions","receipts","edits","locations","tracking","nearby","direct"]}
```

`features` lists what the platform can do. Dingo does without the rest.

For each message a person sends, but not Dingo's own, reactions or edits:

```json
{"type":"message","message":{
  "id":"m1", "sender":"+15551234567", "text":"@Dingo fix the header", "sent":1767225600000,
  "chat":{"id":"c1","title":"Website","group":true,"members":["+15551234567","+15557654321"],"address":{}},
  "mention":"@Dingo", "thread":"m1", "in_thread":false, "reply":{}, "self":{},
  "files":[{"name":"logo.png","ref":{}}]
}}
```

| Field | Meaning |
|---|---|
| `id` | Unique, and the same if the message is delivered again |
| `sender`, `members` | A phone number with `+` and country code, a lowercase email address, or the platform's own id as `platform:id`. `members` leaves Dingo out |
| `sent` | Milliseconds since 1970 |
| `chat.id` | Never changes. In a direct message it stands for the conversation with that person |
| `chat.title` | The group's name, if it has one |
| `mention` | If the message tags Dingo, how the text spells it |
| `thread` | With `threads`: the id of the message its thread hangs from, or its own id |
| `in_thread` | It was sent as a reply in that thread |
| `address`, `reply`, `self`, `ref` | Anything the connector needs to send to the chat, answer in the thread, react to the message, mark it as read or fetch the file. Dingo keeps them, also across restarts, and hands them back unread |

When a group gets a new name:

```json
{"type":"renamed","chat":{"id":"c1","title":"New website"}}
```

With `tracking`, for each new location of the person that Dingo asked to `track`, with the same fields as the answer to `locations`:

```json
{"type":"location","locations":[{"known":true,"latitude":52.1,"longitude":4.3,"seen":1767225600000}]}
```

## Requests

Each has a number in `call`. Answer every one, in any order:

```json
{"type":"result","call":7}
{"type":"result","call":7,"error":"what went wrong"}
```

| `type` | Fields | What to do |
|---|---|---|
| `send` | `chat`, `text`, maybe `html`, `reply`, `again` | Send the text. With `formatting`, `html` is the same text with `<b>`, `<i>`, `<s>` and `<br>`. With `reply`, in that thread. Answer with the new message's `id`, so people can reply to it |
| `edit` | `chat`, `id`, `text`, maybe `html` | Replace the text of the message that `send` gave this `id`. Only with `edits`; without it Dingo sends what it wants to add as a new text |
| `typing` | `chat` | Show that Dingo is typing, for about a minute. Only with `typing` |
| `react` | `chat`, `self`, `emoji` | Put the emoji on the message, in place of the one before. Only with `reactions`; without it Dingo sends short remarks instead |
| `read` | `chat`, `self` | Show the sender that Dingo read the message. Only with `receipts` |
| `fetch` | `ref`, `path` | Save the file at `path` |
| `contact` | `contact`, `name` | Add the person to the address book, and answer with `"added":true` if they weren't in it. Only with `contacts` |
| `direct` | `contact` | Answer with the direct chat with that person, as `"chat":{"id":"c2","members":["+15551234567"],"address":{}}`, also if they never wrote to Dingo. Its `id` is the one their messages there have. Only with `direct` |
| `locations` | `contact` | Say where that person was last seen, if they share it with Dingo's account. Answer with the last known location right away, and only wait for their phone, for up to two minutes, if there is none or they were moving. If it doesn't answer, the last known location will do. Answer with `"locations":[{"known":true,"latitude":52.1,"longitude":4.3,"accuracy":12,"seen":1767225600000,"address":"1 Main St, Springfield"}]`, `seen` being when they were there; `address` can be left out. If known, add what they were doing as `motion` (`stationary`, `walking`, `running`, `cycling` or `automotive`) and their `speed` in meters per second, with `"speed_rough":true` if that was worked out from two locations. Without `known` they share it, but it can't be read; an empty list means they don't. Only with `locations` |
| `track` | `contact` | From now on send a `location` event for each new location of that person, as their phone reports it in the background, in place of anybody tracked before. Don't ask their phone for more than that. Without `contact`, stop. Answer like `locations`, where `known` can be left out. Only with `tracking` |
| `nearby` | `latitude`, `longitude` | The shops, restaurants and the like within some 100 meters, by a map, as `"nearby":[{"name":"Corner Cafe","kind":"cafe","address":"1 Main St","latitude":52.1,"longitude":4.3}]`. `address` is the number and street as in the addresses of `locations`, and it and `kind` can be left out. Asked once for each place where the tracked person stays. Only with `nearby` |

If `send` fails because nobody in the chat can be reached and trying again right
away is no use, add `"code":"unreachable"`. Dingo then waits longer between
attempts, and sets `again` on them so the connector can drop what it remembers.
