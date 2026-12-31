// dingo-web: "serve" and "setup" run as the broker's own user. Everything else is the client,
// which passes a command to it and prints the answer.
import { chmodSync, existsSync, mkdirSync, readFileSync, appendFileSync, rmSync, writeFileSync } from "node:fs"
import { createConnection, createServer } from "node:net"
import { homedir } from "node:os"
import { join } from "node:path"
import { createInterface } from "node:readline/promises"
import { chromium } from "playwright-core"
import { claudeAudit } from "./audit.ts"
import { bitwarden } from "./bitwarden.ts"
import { Broker, Refusal } from "./broker.ts"
import { ollama } from "./fields.ts"
import { Telegram } from "./owner.ts"
import { run } from "./run.ts"

const root = process.env.DINGO_VAULT_ROOT ?? "/Library/DingoVault"
const socket = join(root, "run", "web.sock")
const home = join(homedir(), ".config", "dingo-vault"), config = join(home, "config.json")

interface Config { telegram: string; owner: number; model: string; ollama: string }

const usage = `dingo-web: use websites as the owner, without seeing passwords or private details

  open <https address>            open a page in a new tab
  read <tab>                      its text and controls (e1, e2, ...)
  click <tab> <ref>               press or follow something
  type <tab> <ref> <text>         type ordinary text, pick from a menu, or tick with on and off
  sign-in <tab> [login name]      sign in with the vault's login for this site
  fill <tab> <detail>...          fill in the owner's details: name, address, email, phone,
                                  ssn, birthdate, passport, license, card. A field that isn't
                                  found can be named: fill t1 name e7=address.street
  send <tab> [ref]                send the form
  tabs                            list open tabs
  close <tab>                     close one

sign-in, fill and send wait up to 5 minutes for the owner's approval.`

async function client(args: string[]): Promise<number> {
  return new Promise(done => {
    let out = ""
    const s = createConnection(socket, () => s.write(JSON.stringify(args) + "\n"))
    s.setEncoding("utf8").on("data", d => (out += d))
    s.on("error", () => { console.error("The broker isn't running. The owner has to log in its user on the Mac and open the vault."); done(1) })
    s.on("end", () => {
      const got = JSON.parse(out || '{"error":"The broker stopped."}') as { text?: string; error?: string }
      if (got.error) console.error(got.error)
      else console.log(got.text)
      done(got.error ? 1 : 0)
    })
  })
}

/** Chrome updates itself and the owner's account can change it, so check that it is still Google's. */
async function signedBy(path: string, team: string): Promise<string> {
  await run("/usr/bin/codesign", ["--verify", `-R=anchor apple generic and certificate leaf[subject.OU] = "${team}"`, path])
  return path
}

async function dialog(question: string): Promise<string> {
  return (await run("/usr/bin/osascript", ["-e", `text returned of (display dialog "${question}" default answer "" with hidden answer with title "Dingo's vault")`], { limit: 24 * 3600_000 })).replace(/\n$/, "")
}

async function serve(): Promise<void> {
  const c = JSON.parse(readFileSync(config, "utf8")) as Config
  const claude = join(root, "bin", "claude"), chrome = "/Applications/Google Chrome.app"
  await signedBy(claude, "Q6L2SF6YDW")
  await signedBy(chrome, "EQHXZ8M8AV")
  const owner = new Telegram(c.telegram, c.owner)
  void owner.listen()
  const vault = await bitwarden(join(root, "bin", "bw"), await dialog("Bitwarden master password of Dingo's own account:"))
  const browser = await chromium.launchPersistentContext(join(home, "chrome"), {
    executablePath: join(chrome, "Contents/MacOS/Google Chrome"), headless: false, viewport: null, acceptDownloads: false,
  })
  browser.on("close", () => process.exit(1)) // launchd starts it again
  const log = (entry: Record<string, unknown>) => appendFileSync(join(home, "log.jsonl"), JSON.stringify({ at: new Date().toISOString(), ...entry }) + "\n", { mode: 0o600 })
  const broker = new Broker({ browser, vault, owner, audit: claudeAudit(claude), model: ollama(c.ollama, c.model), log })
  listen(broker, socket)
  await owner.tell("Dingo's vault is open.")
}

export function listen(broker: Broker, path: string): void {
  rmSync(path, { force: true })
  createServer({ allowHalfOpen: true }, s => {
    let got = "", busy = false
    s.setEncoding("utf8").on("error", () => {}).on("data", async d => {
      got += d
      if (busy) return
      if (got.length > 100_000) return void s.destroy()
      if (!got.includes("\n")) return
      busy = true
      let answer: object
      try {
        const args = JSON.parse(got) as unknown
        if (!Array.isArray(args) || !args.every(a => typeof a === "string")) throw new Refusal("unreadable")
        answer = { text: await broker.run(args[0] ?? "", args.slice(1)) }
      } catch (e) {
        if (!(e instanceof Refusal)) console.error(e instanceof Error ? e.name : "error")
        answer = { error: e instanceof Refusal ? e.message : "Something went wrong in the broker. Its log says more." }
      }
      s.end(JSON.stringify(answer))
    })
  }).listen(path, () => chmodSync(path, 0o660))
}

async function setup(): Promise<void> {
  const rl = createInterface({ input: process.stdin, output: process.stdout })
  mkdirSync(home, { recursive: true, mode: 0o700 })
  console.log("Make a bot with @BotFather in Telegram and paste its token here. Nobody else may have it.")
  const telegram = (await rl.question("Token: ")).trim()
  console.log("Now open a chat with your bot in Telegram.")
  const owner = await Telegram.pair(telegram, code => console.log(`Send it this code: ${code}`))
  const c: Config = { telegram, owner, model: "qwen3-vl:8b-instruct", ollama: "http://127.0.0.1:11434" }
  writeFileSync(config, JSON.stringify(c, null, 2), { mode: 0o600 })
  await new Telegram(telegram, owner).tell("This is where you'll approve what Dingo does on websites.")
  rl.close()
  console.log("Done.")
}

if (import.meta.main) {
  process.umask(0o077)
  const args = process.argv.slice(2)
  if (args[0] === "serve" && !existsSync(config)) { console.error("Run `dingo-web setup` first."); process.exit(1) }
  if (args[0] === "serve") await serve().catch(e => { console.error(e instanceof Error ? e.message : e); process.exit(1) })
  else if (args[0] === "setup") { await setup(); process.exit(0) }
  else if (!args[0] || /^(-h|--help|help)$/.test(args[0])) console.log(usage)
  else process.exit(await client(args))
}
