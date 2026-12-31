// What is on a page: its controls and its text, never what a field holds.
import type { ElementHandle, Frame, Page } from "playwright-core"

export interface Control {
  ref: string
  kind: "field" | "menu" | "check" | "button" | "link"
  type: string
  label: string
  name: string
  hint: string // placeholder or description
  autocomplete: string
  form: string
  max: number
  options: string[]
  submits: boolean
  filled: boolean
  invalid: boolean
  origin: string // of the frame it is in
  frame: Frame
  handle: ElementHandle<Element>
}

export const clean = (s: string, max = 80) => s.replace(/[\p{C}\s]+/gu, " ").replace(/["“”]/g, "'").trim().slice(0, max)

export function originOf(url: string): string {
  try {
    const u = new URL(url)
    return u.protocol === "https:" ? u.origin : ""
  } catch {
    return ""
  }
}

export async function controls(page: Page): Promise<Control[]> {
  const out: Control[] = []
  for (const [n, frame] of page.frames().entries()) {
    try {
      const list = await frame.evaluateHandle(() => {
        const found: Element[] = []
        const walk = (root: Document | ShadowRoot) => {
          for (const e of root.querySelectorAll("*")) {
            if (e.shadowRoot) walk(e.shadowRoot)
            if (!e.matches("input:not([type=hidden]), textarea, select, button, a[href], [role=button], [role=link], [role=checkbox], [contenteditable=true]")) continue
            const box = e.getBoundingClientRect()
            if (box.width < 3 || box.height < 3 || !e.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue
            if (box.right + scrollX < 0 || box.bottom + scrollY < 0 || (e as HTMLInputElement).disabled || (e as HTMLInputElement).readOnly) continue
            found.push(e)
          }
        }
        walk(document)
        return found.slice(0, 250)
      })
      const facts = await list.evaluate(found => found.map(e => {
        const i = e as HTMLInputElement
        const tag = e.tagName.toLowerCase(), type = (i.type || "").toLowerCase()
        const by = (e.getAttribute("aria-labelledby") ?? "").split(/\s+/).map(id => id && document.getElementById(id)?.textContent).filter(Boolean).join(" ")
        const labels = [...(i.labels ?? [])].map(l => {
          const only = l.cloneNode(true) as Element // without the menu or text box inside it
          for (const inner of only.querySelectorAll("select, textarea, button, script, style")) inner.remove()
          return only.textContent
        }).join(" ")
        const button = tag === "button" || e.getAttribute("role") === "button" || (tag === "input" && /^(submit|button|image|reset)$/.test(type))
        const link = tag === "a" || e.getAttribute("role") === "link"
        const check = type === "checkbox" || type === "radio" || e.getAttribute("role") === "checkbox"
        const own = button || link ? (e as HTMLElement).innerText || i.value || "" : ""
        return {
          kind: button ? "button" : link ? "link" : check ? "check" : tag === "select" ? "menu" : "field",
          type: tag === "textarea" ? "textarea" : type, label: own || labels || by || e.getAttribute("aria-label") || i.title || "",
          name: `${i.name || ""} ${e.id}`.trim(), hint: i.placeholder || "", autocomplete: (e.getAttribute("autocomplete") ?? "").toLowerCase(),
          form: i.form ? String([...document.forms].indexOf(i.form)) : "", max: i.maxLength > 0 ? i.maxLength : 0,
          options: tag === "select" ? [...(e as unknown as HTMLSelectElement).options].slice(0, 300).map(o => o.text) : [],
          submits: button && (type === "submit" || type === "image") && !!i.form, 
          filled: tag === "select" ? (e as unknown as HTMLSelectElement).selectedIndex > 0 : !button && !link && !check && !!i.value,
          invalid: e.getAttribute("aria-invalid") === "true" || (!!i.value && i.validity?.valid === false),
        }
      }))
      for (const [i, f] of facts.entries()) {
        const handle = (await list.evaluateHandle((found, at) => found[at]!, i)).asElement()
        if (!handle) continue
        out.push({
          ...f, kind: f.kind as Control["kind"], label: clean(f.label), name: clean(f.name), hint: clean(f.hint), options: f.options.map(o => clean(o, 40)),
          form: f.form && `${n}.${f.form}`, ref: `e${out.length + 1}`, origin: originOf(frame.url()), frame, handle,
        })
      }
    } catch { /* the frame went away */ }
  }
  return out
}

/** Whether the page shows a check that only a person should do. */
export async function humanCheck(page: Page): Promise<boolean> {
  for (const frame of page.frames()) {
    if (!/recaptcha|hcaptcha|challenges\.cloudflare|arkoselabs|funcaptcha/i.test(frame.url())) continue
    try {
      const box = await (await frame.frameElement()).boundingBox()
      if (box && box.width > 60 && box.height >= 63) return true // a badge in the corner is 60 high
    } catch { /* gone */ }
  }
  return false
}

export async function text(page: Page): Promise<string> {
  const parts = await Promise.all(page.frames().map(f => f.evaluate(() => document.body?.innerText ?? "").catch(() => "")))
  return parts.join("\n").replace(/[^\S\n]+/g, " ").replace(/\n\s*\n+/g, "\n").trim()
}

export function describe(c: Control): string {
  const bits = [c.ref, c.kind === "field" ? c.type || "text" : c.kind, JSON.stringify(c.label || c.hint || c.name)]
  if (c.kind === "menu") bits.push(`[${c.options.slice(0, 12).join(" | ")}${c.options.length > 12 ? " | …" : ""}]`)
  if (c.filled) bits.push("(filled)")
  if (c.invalid) bits.push("(not accepted)")
  return bits.join(" ")
}

/** Hides numbers that look secret, wherever they are, and values that were filled in on this site.
 *  It never looks for a particular secret: what gets hidden would then give it away. */
export function mask(s: string, known: Map<string, string>): string {
  for (const [name, value] of known) {
    if (value.length < 4) continue
    const loose = [...value.replace(/[^\p{L}\p{N}]+/gu, "")].map(c => c.replace(/[\\^$.*+?()[\]{}|]/g, "\\$&")).join("[^\\p{L}\\p{N}]*")
    s = s.replace(new RegExp(`(?<![\\p{L}\\p{N}])${loose}(?![\\p{L}\\p{N}])`, "giu"), `[${name}]`)
  }
  return s
    .replace(/(?<!\d)(?:\d[ -]?){13,19}(?!\d)/g, "[long number] ")
    .replace(/(?<!\d)\d{3}[ .–-]?\d{2}[ .–-]?\d{4}(?!\d)/g, "[number like an SSN]")
    .replace(/[*•●xX#]{2,}[ .–-]*(?:[*•●xX#]+[ .–-]*)?\d{2,4}(?!\d)/g, "[partly hidden number]")
}
