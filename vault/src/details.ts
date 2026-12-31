// The personal details that can go into forms, and how each is written there.

export type Detail = string

export const ordinary: Record<Detail, string> = {
  "name.first": "first or given name", "name.middle": "middle name", "name.last": "last or family name", "name.full": "full name",
  "address.street": "street address, line 1", "address.line2": "address line 2, apartment or unit", "address.city": "city",
  "address.state": "state or province", "address.zip": "ZIP or postal code", "address.country": "country",
  email: "email address", phone: "phone number", company: "company or employer",
}

export const secret: Record<Detail, string> = {
  ssn: "social security number, whole", "ssn.first3": "first 3 digits of the social security number",
  "ssn.middle2": "middle 2 digits of the social security number", "ssn.last4": "last 4 digits of the social security number",
  birthdate: "date of birth, whole", "birthdate.month": "month of birth", "birthdate.day": "day of birth", "birthdate.year": "year of birth",
  passport: "passport number", license: "driver's license number",
  "card.name": "name on the card", "card.number": "card number", "card.expiry": "card expiry, month and year",
  "card.month": "card expiry month", "card.year": "card expiry year", "card.code": "card security code",
}

export const all: Record<Detail, string> = { ...ordinary, ...secret }
export const isSecret = (d: Detail) => d in secret

// A group stands for whichever of its details the form has. In each list a form needs one.
const groups: Record<string, Detail[][]> = {
  name: [["name.full", "name.first"]],
  address: [["address.street"]],
  ssn: [["ssn", "ssn.first3", "ssn.last4"]],
  birthdate: [["birthdate", "birthdate.month", "birthdate.year"]],
  card: [["card.number"], ["card.expiry", "card.month"], ["card.code"]],
}

export interface Wanted { names: Detail[]; needed: Detail[][] }

export function expand(asked: string[]): Wanted {
  const names = new Set<Detail>(), needed: Detail[][] = []
  for (const a of asked) {
    const group = groups[a]
    if (!group && !(a in all)) throw new Error(`"${a}" isn't a detail. There are: ${[...Object.keys(groups), ...Object.keys(all)].join(", ")}`)
    if (group) for (const d of Object.keys(all)) if (d === a || d.startsWith(a + ".")) names.add(d)
    if (!group) names.add(a)
    needed.push(...(group ?? [[a]]))
  }
  return { names: [...names], needed }
}

export type Values = Partial<Record<Detail, string>>

/** Adds what follows from the whole values, such as the parts of a date. */
export function complete(v: Values): Values {
  const out: Values = { ...v }
  const ssn = v.ssn?.replace(/\D/g, "")
  if (ssn?.length === 9) Object.assign(out, { ssn, "ssn.first3": ssn.slice(0, 3), "ssn.middle2": ssn.slice(3, 5), "ssn.last4": ssn.slice(5) })
  else delete out.ssn
  const born = v.birthdate?.match(/^(\d{4})-(\d\d)-(\d\d)$/)
  if (born) Object.assign(out, { "birthdate.year": born[1], "birthdate.month": born[2], "birthdate.day": born[3] })
  else delete out.birthdate
  if (v["card.month"] && v["card.year"]) {
    out["card.month"] = v["card.month"].padStart(2, "0")
    out["card.expiry"] = `${out["card.month"]}/${v["card.year"].slice(-2)}`
  }
  if (!out["name.full"]) out["name.full"] = [v["name.first"], v["name.middle"], v["name.last"]].filter(Boolean).join(" ")
  for (const k of Object.keys(out)) if (!out[k]) delete out[k]
  return out
}

const states: Record<string, string> = Object.fromEntries(
  ("AL Alabama,AK Alaska,AZ Arizona,AR Arkansas,CA California,CO Colorado,CT Connecticut,DE Delaware,DC District of Columbia,FL Florida,GA Georgia," +
    "HI Hawaii,ID Idaho,IL Illinois,IN Indiana,IA Iowa,KS Kansas,KY Kentucky,LA Louisiana,ME Maine,MD Maryland,MA Massachusetts,MI Michigan," +
    "MN Minnesota,MS Mississippi,MO Missouri,MT Montana,NE Nebraska,NV Nevada,NH New Hampshire,NJ New Jersey,NM New Mexico,NY New York," +
    "NC North Carolina,ND North Dakota,OH Ohio,OK Oklahoma,OR Oregon,PA Pennsylvania,PR Puerto Rico,RI Rhode Island,SC South Carolina," +
    "SD South Dakota,TN Tennessee,TX Texas,UT Utah,VT Vermont,VA Virginia,WA Washington,WV West Virginia,WI Wisconsin,WY Wyoming")
    .split(",").map(s => [s.slice(0, 2), s.slice(3)]))

const same = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase()

/** Other ways a menu may put a value, best first. */
export function spellings(d: Detail, value: string): string[] {
  const out = [value]
  if (d === "address.state") for (const [short, long] of Object.entries(states)) if (same(value, short) || same(value, long)) out.push(short, long)
  if (d === "address.country") {
    const long = /^[a-z]{2}$/i.test(value) ? new Intl.DisplayNames("en", { type: "region" }).of(value.toUpperCase()) : undefined
    if (long) out.push(long)
    if (/^(us|usa|united states( of america)?)$/i.test(value)) out.push("US", "USA", "United States", "United States of America")
  }
  if (d.endsWith(".month")) {
    const at = new Date(2000, Number(value) - 1, 1)
    for (const month of ["long", "short"] as const) out.push(at.toLocaleString("en-US", { month }))
  }
  if (/\.(month|day)$/.test(d)) out.push(String(Number(value)))
  if (d === "card.year") out.push(value.slice(-2))
  return out
}

/** How to type a value into a field with this input type, hint and length. */
export function written(d: Detail, value: string, f: { type: string; hint: string; max: number }): string {
  if (d === "birthdate") {
    if (f.type === "date") return value
    const [y = "", m = "", day = ""] = value.split("-")
    if (/yyyy.?mm.?dd/i.test(f.hint)) return value
    if (/dd.?mm.?yyyy/i.test(f.hint)) return `${day}/${m}/${y}`
    return f.max === 8 ? m + day + y : `${m}/${day}/${y}`
  }
  if (d === "ssn" && /\d{3}-\d\d-\d{4}|[x#_*]{3}-[x#_*]{2}-[x#_*]{4}/i.test(f.hint)) return `${value.slice(0, 3)}-${value.slice(3, 5)}-${value.slice(5)}`
  if (d === "address.state" && f.max === 2) return spellings(d, value).find(s => s.length === 2) ?? value
  if (d === "card.year" && f.max === 2) return value.slice(-2)
  return value
}
