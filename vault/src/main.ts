// dingo-web: "serve" runs as the broker's user. "mcp" runs as the owner's, and passes
// what Claude asks for on to the broker.
import { chmodSync, existsSync, mkdirSync, appendFileSync, rmSync } from "node:fs"
import { createConnection, createServer } from "node:net"
import { homedir } from "node:os"
import { join } from "node:path"
import { chromium } from "playwright-core"
import { claudeAudit } from "./audit.ts"
import { bitwarden } from "./bitwarden.ts"
import { Broker, Refusal } from "./broker.ts"
import { ollama } from "./fields.ts"
import { Texts } from "./owner.ts"
import { run } from "./run.ts"
import { serveTools, type Ask } from "./tools.ts"

// With a user of its own the broker is in /Library, and otherwise in the owner's folder.
const root = process.env.DINGO_VAULT_ROOT ?? ["/Library/DingoVault", join(homedir(), "Library/Application Support/DingoVault")].find(p => existsSync(p)) ?? "/Library/DingoVault"
const socket = join(root, "run", "web.sock")
const home = join(homedir(), ".config", "dingo-vault")

const usage = `dingo-web: use websites as the owner, without Claude seeing passwords or private details

  serve   run the broker
  mcp     its commands as tools, for Dingo's Claude`

const ask: Ask = args => new Promise(done => {
  let out = ""
  const s = createConnection(socket, () => s.write(JSON.stringify(args) + "\n"))
  s.setEncoding("utf8").on("data", d => (out += d))
  s.on("error", () => done({ error: "The broker isn't running. The owner has to log in its user on the Mac and open the vault." }))
  s.on("end", () => done(JSON.parse(out || '{"error":"The broker stopped."}')))
})

/** Chrome updates itself and the owner's account can change it, so check that it is still Google's. */
async function signedBy(path: string, team: string): Promise<string> {
  await run("/usr/bin/codesign", ["--verify", `-R=anchor apple generic and certificate leaf[subject.OU] = "${team}"`, path])
  return path
}

async function dialog(question: string): Promise<string> {
  return (await run("/usr/bin/osascript", ["-e", `text returned of (display dialog "${question}" default answer "" with hidden answer with title "Dingo's vault")`], { limit: 24 * 3600_000 })).replace(/\n$/, "")
}

async function serve(): Promise<void> {
  mkdirSync(home, { recursive: true, mode: 0o700 })
  const claude = join(root, "bin", "claude"), chrome = "/Applications/Google Chrome.app"
  await signedBy(claude, "Q6L2SF6YDW")
  await signedBy(chrome, "EQHXZ8M8AV")
  const vault = await bitwarden(join(root, "bin", "bw"), await dialog("Bitwarden master password of Dingo's own account:"))
  const browser = await chromium.launchPersistentContext(join(home, "chrome"), {
    executablePath: join(chrome, "Contents/MacOS/Google Chrome"), headless: false, viewport: null, acceptDownloads: false,
  })
  browser.on("close", () => process.exit(1)) // launchd starts it again
  const log = (entry: Record<string, unknown>) => appendFileSync(join(home, "log.jsonl"), JSON.stringify({ at: new Date().toISOString(), ...entry }) + "\n", { mode: 0o600 })
  const broker = new Broker({ browser, vault, owner: new Texts(join(root, "run", "owner.sock")), audit: claudeAudit(claude), model: ollama("http://127.0.0.1:11434", "qwen3-vl:8b-instruct"), log })
  listen(broker, socket)
}

export function listen(broker: Broker, path: string): void {
  rmSync(path, { force: true })
  createServer({ allowHalfOpen: true }, s => {
    let got = "", busy = false
    const gone = new AbortController()
    s.setEncoding("utf8").on("error", () => {}).on("end", () => gone.abort()).on("data", async d => {
      got += d
      if (busy) return
      if (got.length > 100_000) return void s.destroy()
      if (!got.includes("\n")) return
      busy = true
      let answer: object
      try {
        const args = JSON.parse(got) as unknown
        if (!Array.isArray(args) || !args.every(a => typeof a === "string")) throw new Refusal("unreadable")
        answer = { text: await broker.run(args[0] ?? "", args.slice(1), gone.signal) }
      } catch (e) {
        if (!(e instanceof Refusal)) console.error(e instanceof Error ? e.name : "error")
        answer = { error: e instanceof Refusal ? e.message : "Something went wrong in the broker. Its log says more." }
      }
      s.end(JSON.stringify(answer))
    })
  }).listen(path, () => chmodSync(path, 0o660))
}

if (import.meta.main) {
  process.umask(0o077)
  const args = process.argv.slice(2)
  if (args[0] === "serve") await serve().catch(e => { console.error(e instanceof Error ? e.message : e); process.exit(1) })
  else if (args[0] === "mcp") serveTools(ask)
  else console.log(usage)
}
