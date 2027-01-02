// The owner's side of the broker. Dingo connects here, texts them the questions over iMessage,
// and passes on their answers without any agent in between, see ../../src/vault.go.
import { chmodSync, rmSync } from "node:fs"
import { createServer, type Socket } from "node:net"
import { createInterface } from "node:readline"
import { Refusal } from "./broker.ts"

export interface Owner {
  /** Both give up when whoever wanted to know is gone. */
  approve(question: string, gone: AbortSignal): Promise<boolean>
  /** Asks for something to type in, such as a sign-in code. */
  ask(question: string, gone: AbortSignal): Promise<string | undefined>
  tell(text: string): Promise<void>
}

const wait = 5 * 60_000

export class Texts implements Owner {
  #dingo?: Socket
  #count = 0
  #waiting = new Map<number, (answer?: string) => void>()

  constructor(path: string) {
    rmSync(path, { force: true })
    createServer(s => {
      this.#dingo?.destroy()
      this.#dingo = s
      s.on("error", () => {}).on("close", () => {
        if (this.#dingo !== s) return
        this.#dingo = undefined
        for (const done of this.#waiting.values()) done()
      })
      createInterface({ input: s }).on("line", line => {
        try {
          const { id, answer } = JSON.parse(line) as { id: number; answer?: string }
          this.#waiting.get(id)?.(answer)
        } catch { s.destroy() }
      }).on("error", () => {})
    }).listen(path, () => chmodSync(path, 0o660))
  }

  #send(kind: string, id: number, text = ""): void {
    if (!this.#dingo) throw new Refusal("Dingo isn't connected to the broker, so the owner can't be asked. Try again in ten seconds, once.")
    this.#dingo.write(JSON.stringify({ kind, id, text }) + "\n")
  }

  async #question(kind: string, text: string, gone: AbortSignal): Promise<string | undefined> {
    if (gone.aborted) return
    const id = ++this.#count
    this.#send(kind, id, text)
    return new Promise<string | undefined>(resolve => {
      const giveUp = () => { done(); if (this.#dingo) this.#send("cancel", id) }
      const timer = setTimeout(giveUp, wait)
      const done = (answer?: string) => {
        clearTimeout(timer)
        gone.removeEventListener("abort", giveUp)
        this.#waiting.delete(id)
        resolve(answer)
      }
      this.#waiting.set(id, done)
      gone.addEventListener("abort", giveUp)
    })
  }

  async approve(question: string, gone: AbortSignal): Promise<boolean> {
    return (await this.#question("approve", question, gone)) === "yes" && !gone.aborted
  }

  async ask(question: string, gone: AbortSignal): Promise<string | undefined> {
    return (await this.#question("ask", question, gone)) || undefined
  }

  async tell(text: string): Promise<void> {
    this.#send("tell", 0, text)
  }
}
