import { complete, type Values } from "./details.ts"
import { originOf } from "./page.ts"
import { run } from "./run.ts"

export interface Vault {
  /** The logins saved for exactly this origin, without what is in them. */
  logins(origin: string): Promise<{ id: string; name: string }[]>
  login(id: string): Promise<{ username: string; password: string }>
  details(): Promise<Values>
}

interface Item {
  id: string; name: string; type: number
  login?: { username?: string; password?: string; uris?: { uri: string }[] }
  identity?: Record<string, string | null>
  card?: Record<string, string | null>
  fields?: { name: string; value: string }[]
}

/** Opens the vault with bw. The session stays in this process, and goes to bw by environment. */
export async function bitwarden(bw: string, password: string): Promise<Vault> {
  const call = (args: string[], env: Record<string, string>) => run(bw, [...args, "--nointeraction"], { env })
  const session = (await call(["unlock", "--passwordenv", "DINGO_VAULT_PASSWORD", "--raw"], { DINGO_VAULT_PASSWORD: password })).trim()
  if (!session) throw new Error("the vault didn't open")
  const get = async <T>(...args: string[]) => JSON.parse(await call(args, { BW_SESSION: session })) as T
  const sync = () => call(["sync"], { BW_SESSION: session }).catch(() => console.error("syncing the vault failed, using what is here"))
  await sync()
  return {
    async logins(origin) {
      await sync() // the owner may have just added or changed it
      const items = await get<Item[]>("list", "items", "--url", origin)
      return items.filter(i => i.login?.password && i.login.uris?.some(u => originOf(u.uri.includes("://") ? u.uri : `https://${u.uri}`) === origin))
        .map(i => ({ id: i.id, name: i.name }))
    },
    async login(id) {
      const { login } = await get<Item>("get", "item", id)
      return { username: login?.username ?? "", password: login?.password ?? "" }
    },
    async details() {
      await sync()
      const items = await get<Item[]>("list", "items")
      const people = items.filter(i => i.type === 4), cards = items.filter(i => i.type === 3)
      if (people.length > 1 || cards.length > 1) throw new Error("the vault has more than one identity or card, and Dingo should only see one of each")
      const p = people[0]?.identity ?? {}, c = cards[0]?.card ?? {}
      const own = (name: RegExp) => people[0]?.fields?.find(f => name.test(f.name))?.value
      const v: Record<string, string | null | undefined> = {
        "name.first": p.firstName, "name.middle": p.middleName, "name.last": p.lastName, "address.street": p.address1, "address.line2": p.address2,
        "address.city": p.city, "address.state": p.state, "address.zip": p.postalCode, "address.country": p.country, email: p.email, phone: p.phone,
        company: p.company, ssn: p.ssn, passport: p.passportNumber, license: p.licenseNumber, birthdate: own(/birth|dob/i),
        "card.name": c.cardholderName, "card.number": c.number, "card.month": c.expMonth, "card.year": c.expYear, "card.code": c.code,
      }
      return complete(Object.fromEntries(Object.entries(v).filter((e): e is [string, string] => !!e[1])))
    },
  }
}
