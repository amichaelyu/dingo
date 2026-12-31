// Works out which control is which: by rules, or by the local model. No values go in here.
import { all, isSecret, type Detail } from "./details.ts"
import { describe, type Control } from "./page.ts"

/** Asks the local model. The answer fits the schema, but may still be wrong. */
export type Model = (question: string, schema: object) => Promise<unknown>

export function ollama(url: string, model: string): Model {
  return async (question, schema) => {
    const r = await fetch(`${url}/api/chat`, {
      method: "POST", signal: AbortSignal.timeout(90_000),
      body: JSON.stringify({
        model, stream: false, format: schema, keep_alive: "1m", think: false,
        options: { temperature: 0, num_ctx: 8192 }, messages: [{ role: "user", content: question }],
      }),
    })
    if (!r.ok) throw new Error(`the local model answered ${r.status}`)
    return JSON.parse(((await r.json()) as { message: { content: string } }).message.content)
  }
}

const auto: Record<string, Detail> = {
  name: "name.full", "given-name": "name.first", "additional-name": "name.middle", "family-name": "name.last",
  "street-address": "address.street", "address-line1": "address.street", "address-line2": "address.line2", "address-level2": "address.city",
  "address-level1": "address.state", "postal-code": "address.zip", country: "address.country", "country-name": "address.country",
  email: "email", tel: "phone", "tel-national": "phone", organization: "company", bday: "birthdate", "bday-month": "birthdate.month",
  "bday-day": "birthdate.day", "bday-year": "birthdate.year", "cc-name": "card.name", "cc-number": "card.number", "cc-exp": "card.expiry",
  "cc-exp-month": "card.month", "cc-exp-year": "card.year", "cc-csc": "card.code",
}

// The first that fits wins, so the narrower ones come first.
const words: [RegExp, Detail][] = [
  [/last (4|four).*(ssn|social)|(ssn|social).*last.?(4|four)/i, "ssn.last4"],
  [/\bssn\b|social.?security/i, "ssn"],
  [/passport.*(no\b|num|#)|^passport$/i, "passport"],
  [/driver.*licen[sc]e.*(no\b|num|#)|licen[sc]e number/i, "license"],
  [/(birth|dob).*month|month of birth/i, "birthdate.month"],
  [/(birth|dob).*\bday\b|day of birth/i, "birthdate.day"],
  [/(birth|dob).*year|year of birth/i, "birthdate.year"],
  [/date of birth|birth.?da(te|y)|\bdob\b|\bborn\b/i, "birthdate"],
  [/name (on|of) (the )?card|card.?holder/i, "card.name"],
  [/(card|cc).?(number|num|no)\b/i, "card.number"],
  [/security code|\b(cvv2?|cvc2?|csc)\b/i, "card.code"],
  [/(first|given).?name/i, "name.first"],
  [/middle.?(name|initial)/i, "name.middle"],
  [/(last|family).?name|surname/i, "name.last"],
  [/full.?name|legal name|^(your )?name$/i, "name.full"],
  [/address.*(line)?.?2\b|apartment|\bapt\b|\bsuite\b/i, "address.line2"],
  [/street|address.*(line)?.?1\b|^(home |mailing |residential )?address$/i, "address.street"],
  [/\bcity\b|\btown\b/i, "address.city"],
  [/\bstate\b|\bprovince\b/i, "address.state"],
  [/\bzip\b|postal|post.?code/i, "address.zip"],
  [/\bcountry\b/i, "address.country"],
  [/e-?mail/i, "email"],
  [/phone|\bmobile\b/i, "phone"],
  [/\b(company|employer|organi[sz]ation)\b/i, "company"],
]

const byWords = (c: Control): Detail | undefined => {
  for (const s of [c.label, c.hint, c.name.replace(/[_-]/g, " ")]) {
    const hit = s && words.find(([re]) => re.test(s))
    if (hit) return hit[1]
  }
}

export const fillable = (c: Control) =>
  c.kind === "menu" || (c.kind === "field" && !/^(search|file|range|color|button|submit|image|reset)$/.test(c.type))

export type Placed = Map<Detail, Control>

export function byRules(list: Control[], wanted: Detail[]): Placed {
  const out: Placed = new Map(), free = list.filter(c => fillable(c) && !/one-time-code|(new|current)-password/.test(c.autocomplete))
  const put = (d: Detail | undefined, c: Control) => { if (d && wanted.includes(d) && !out.has(d)) out.set(d, c) }
  for (const [i, c] of free.entries()) {
    const [a, b, last] = free.slice(i, i + 3)
    if (a?.max === 3 && b?.max === 2 && last?.max === 4 && a.form === last.form && wanted.includes("ssn.first3") && !out.has("ssn.first3")) {
      put("ssn.first3", a); put("ssn.middle2", b); put("ssn.last4", last)
    }
  }
  const taken = new Set(out.values())
  for (const c of free) {
    if (taken.has(c)) continue
    const tokens = c.autocomplete.split(/\s+/), d = auto[tokens.at(-1) ?? ""] ?? byWords(c)
    if (c.max === 4 && d === "ssn") put("ssn.last4", c)
    else if (d === "ssn" && (c.max === 3 || c.max === 2)) continue
    else put(d, c)
  }
  if (out.has("ssn")) for (const part of ["ssn.first3", "ssn.middle2", "ssn.last4"]) out.delete(part)
  return out
}

/** Whether a control could take this detail at all. */
export function fits(d: Detail, c: Control): boolean {
  if (!fillable(c)) return false
  if (c.type === "password") return /^(ssn|card\.code)/.test(d)
  if (c.type === "email") return d === "email"
  if (c.type === "date") return d === "birthdate"
  if (c.kind === "menu") return /^(address\.(state|country)|birthdate\.|card\.(month|year))/.test(d)
  const says = byWords(c)
  // A field that is plainly for something else gets nothing secret.
  return !isSecret(d) || !says || says.split(".")[0] === d.split(".")[0]
}

export async function byModel(ask: Model, list: Control[], wanted: Detail[]): Promise<Placed> {
  const free = list.filter(fillable).slice(0, 45), out: Placed = new Map()
  if (!free.length || !wanted.length) return out
  const answer = await ask(
    `These are the empty fields of a web form. For each detail, give the ref of the field where a person would write it, however the form words it, or null if no field asks for it. A detail that is part of another only counts if the form has a separate field for that part.\n\nDetails:\n${
      wanted.map(d => `${d}: ${all[d]}`).join("\n")}\n\nFields:\n${free.map(c => `${describe(c)} name=${JSON.stringify(c.name)} hint=${JSON.stringify(c.hint)}${c.max ? ` max=${c.max}` : ""}`).join("\n")}`,
    { type: "object", properties: Object.fromEntries(wanted.map(d => [d, { enum: [null, ...free.map(c => c.ref)] }])), required: wanted },
  ) as Record<string, unknown>
  for (const d of wanted) {
    const c = free.find(c => c.ref === answer?.[d]), rivals = wanted.filter(o => o !== d && answer?.[o] === answer?.[d])
    // A field named for a whole and also its parts gets the whole. Any other doubt gets nothing.
    if (c && rivals.every(o => o.startsWith(d + ".")) && fits(d, c)) out.set(d, c)
  }
  return out
}

export interface Login { username?: Control; password?: Control; submit?: Control }

const next = /^(log ?in|sign ?in|continue|next|submit|enter)\b/i
const other = /google|apple|facebook|github|microsoft|passkey|sso|with /i

export function loginByRules(list: Control[]): Login {
  const passwords = list.filter(c => c.type === "password" && c.autocomplete !== "new-password" && !/new|confirm|repeat|ssn|social/i.test(`${c.label} ${c.name}`))
  const password = passwords.find(c => c.autocomplete === "current-password") ?? (passwords.length === 1 ? passwords[0] : undefined)
  const fields = list.filter(c => c.kind === "field" && /^(text|email|tel|)$/.test(c.type) && (!password || c.form === password.form))
  const username = fields.find(c => /username|email/.test(c.autocomplete)) ??
    fields.find(c => /user.?name|e-?mail|\blogin\b|user.?id/i.test(`${c.label} ${c.hint} ${c.name}`) && !/search|newsletter|subscribe/i.test(`${c.label} ${c.hint} ${c.name}`))
  const near = list.filter(c => c.kind === "button" && c.form === (password ?? username)?.form && !other.test(c.label))
  return { username, password, submit: near.find(c => next.test(c.label)) ?? near.find(c => c.submits) }
}

export async function loginByModel(ask: Model, list: Control[]): Promise<Login> {
  const some = list.filter(c => c.kind === "field" || c.kind === "button").slice(0, 60)
  if (!some.length) return {}
  const ref = { enum: [null, ...some.map(c => c.ref)] }
  const answer = await ask(
    "These are the controls of a web page. Give the ref of the username or email field, the password field and the button for signing in to an existing account with that password. " +
      "Ignore sign-up, search and contact forms. If the page has no sign-in form, use null for all three.\n" + some.map(c => `${describe(c)} name=${JSON.stringify(c.name)} hint=${JSON.stringify(c.hint)}`).join("\n"),
    { type: "object", properties: { username: ref, password: ref, submit: ref }, required: ["username", "password", "submit"] },
  ) as Record<string, unknown>
  const pick = (k: string, ok: (c: Control) => boolean) => some.find(c => c.ref === answer?.[k] && ok(c))
  return {
    username: pick("username", c => c.kind === "field" && c.type !== "password"),
    password: pick("password", c => c.type === "password" && c.autocomplete !== "new-password"),
    submit: pick("submit", c => c.kind === "button"),
  }
}

/** The button that sends a form on. */
export function sendButton(list: Control[], near: Control[]): Control | undefined {
  const forms = new Set(near.map(c => c.form)), buttons = list.filter(c => c.kind === "button" && !/back|cancel|previous|clear|reset|close/i.test(c.label))
  const inForm = buttons.filter(c => forms.has(c.form))
  const good = /^(submit|continue|next|save|apply|send|confirm|finish|review|done|pay|place order)\b/i
  return inForm.find(c => c.submits && good.test(c.label)) ?? inForm.find(c => c.submits) ?? inForm.find(c => good.test(c.label)) ?? buttons.find(c => good.test(c.label))
}

export const codeField = (list: Control[]) => list.find(c => c.autocomplete === "one-time-code") ??
  list.find(c => c.kind === "field" && c.type !== "password" && /(verification|security|authentication|one.?time|6.digit|2fa|otp).*(code|token|pin)?/i.test(`${c.label} ${c.hint} ${c.name}`))
