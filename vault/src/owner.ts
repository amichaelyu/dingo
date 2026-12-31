// The owner's own line to the broker: a Telegram bot whose token only the broker has. Texts to
// Dingo won't do, as whatever steers Claude could answer those itself.
import { randomBytes } from "node:crypto"

export interface Owner {
  approve(question: string): Promise<boolean>
  /** Asks for something to type in, such as a sign-in code. */
  ask(question: string): Promise<string | undefined>
  tell(text: string): Promise<void>
}

interface Update {
  update_id: number
  message?: { from?: { id: number }; chat: { id: number; type: string }; date: number; text?: string }
  callback_query?: { id: string; from: { id: number }; data?: string; message?: { message_id: number } }
}

const wait = 5 * 60_000

export class Telegram implements Owner {
  #waiting = new Map<string, (yes: boolean) => void>()
  #answer?: (text: string) => void
  #offset = 0

  constructor(private token: string, private owner: number) {}

  async #call<T>(method: string, body: object, limit = 20_000): Promise<T> {
    // Failures must not carry the address, which has the token in it.
    const r = await fetch(`https://api.telegram.org/bot${this.token}/${method}`, {
      method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body), signal: AbortSignal.timeout(limit),
    }).catch(() => { throw new Error("Telegram can't be reached") })
    const got = await r.json() as { ok: boolean; result: T; description?: string }
    if (!got.ok) throw new Error(`Telegram: ${got.description}`)
    return got.result
  }

  async #updates(): Promise<Update[]> {
    const got = await this.#call<Update[]>("getUpdates", { offset: this.#offset, timeout: 50, allowed_updates: ["message", "callback_query"] }, 70_000)
    for (const u of got) this.#offset = Math.max(this.#offset, u.update_id + 1)
    return got
  }

  async listen(): Promise<never> {
    for (;;) {
      try {
        for (const u of await this.#updates()) {
          const q = u.callback_query, m = u.message
          if (q?.from.id === this.owner && q.data) {
            const [id = "", said] = q.data.split(":"), answer = this.#waiting.get(id)
            this.#waiting.delete(id)
            answer?.(said === "yes")
            await this.#call("answerCallbackQuery", { callback_query_id: q.id, text: answer ? (said === "yes" ? "Approved" : "Refused") : "That one has expired" })
            if (q.message) await this.#call("editMessageReplyMarkup", { chat_id: this.owner, message_id: q.message.message_id })
          } else if (m?.from?.id === this.owner && m.chat.type === "private" && m.text) this.#answer?.(m.text.trim())
        }
      } catch (e) {
        console.error(e instanceof Error ? e.message : e)
        await new Promise(r => setTimeout(r, 5000))
      }
    }
  }

  async approve(question: string): Promise<boolean> {
    const id = randomBytes(12).toString("hex")
    const answer = new Promise<boolean>(done => {
      this.#waiting.set(id, done)
      setTimeout(() => { this.#waiting.delete(id); done(false) }, wait).unref()
    })
    await this.#call("sendMessage", {
      chat_id: this.owner, text: question, link_preview_options: { is_disabled: true },
      reply_markup: { inline_keyboard: [[{ text: "Approve", callback_data: `${id}:yes` }, { text: "Refuse", callback_data: `${id}:no` }]] },
    })
    return answer
  }

  async ask(question: string): Promise<string | undefined> {
    const answer = new Promise<string | undefined>(done => {
      this.#answer = done
      setTimeout(() => done(undefined), wait).unref()
    })
    await this.tell(question)
    return answer.finally(() => (this.#answer = undefined))
  }

  async tell(text: string): Promise<void> {
    await this.#call("sendMessage", { chat_id: this.owner, text, link_preview_options: { is_disabled: true } })
  }

  /** Finds out who the owner is: whoever sends the bot this code, which only shows on the broker's screen. */
  static async pair(token: string, show: (code: string) => void): Promise<number> {
    const bot = new Telegram(token, 0), code = String(100000 + randomBytes(4).readUInt32BE() % 900000)
    show(code)
    for (let tries = 0; tries < 20;) {
      for (const u of await bot.#updates()) {
        if (u.message?.chat.type !== "private" || !u.message.from) continue
        if (u.message.text?.trim() === code) return u.message.from.id
        tries++
      }
    }
    throw new Error("too many wrong codes")
  }
}
