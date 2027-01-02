import PostalMime, { type Address } from "postal-mime";

// Keeps the mail that Cloudflare Email Routing sends here until Dingo has picked it up.
// Anyone can send some, so everything about it is limited.

interface Env {
  DB: D1Database;
  TOKEN?: string; // a secret, which setup.sh sets
}

const maxRead = 512 * 1024; // bytes of a mail; text comes before attachments
const maxHTML = 100_000;
const maxBody = 8000; // characters, like the ones below
const maxLine = 300;
const maxFiles = 20;
const maxKept = 200; // mails waiting for Dingo
const maxAge = 14 * 24 * 60 * 60 * 1000;
const maxListed = 50;

export default {
  async email(message, env) {
    const mail = JSON.stringify(await read(message));
    await dropOld(env);
    const { meta } = await env.DB.prepare(
      "INSERT INTO mail (id, received, mail) SELECT ?1, ?2, ?3 WHERE (SELECT COUNT(*) FROM mail) < ?4",
    )
      .bind(crypto.randomUUID(), Date.now(), mail, maxKept)
      .run();
    if (meta.changes === 0) message.setReject("This mailbox is full"); // so the sender knows
  },

  async fetch(request, env) {
    if (!(await allowed(request, env))) return new Response("Unauthorized", { status: 401 });
    const what = `${request.method} ${new URL(request.url).pathname}`;
    if (what === "GET /mail") {
      await dropOld(env);
      const { results } = await env.DB.prepare("SELECT id, received, mail FROM mail ORDER BY received, id LIMIT ?")
        .bind(maxListed)
        .all<{ id: string; received: number; mail: string }>();
      return Response.json({ mail: results.map((r) => ({ ...JSON.parse(r.mail), id: r.id, received: r.received })) });
    }
    if (what === "POST /done") {
      const body = await request.json<{ ids?: unknown }>().catch(() => null);
      if (!Array.isArray(body?.ids)) return new Response("Bad request", { status: 400 });
      await env.DB.prepare("DELETE FROM mail WHERE id IN (SELECT value FROM json_each(?))")
        .bind(JSON.stringify(body.ids))
        .run();
      return Response.json({});
    }
    return new Response("Not found", { status: 404 });
  },
} satisfies ExportedHandler<Env>;

// allowed compares hashes, which are always as long, in constant time.
async function allowed(request: Request, env: Env): Promise<boolean> {
  if (!env.TOKEN) return false;
  const hash = (s: string) => crypto.subtle.digest("SHA-256", new TextEncoder().encode(s));
  const given = await hash(request.headers.get("Authorization") ?? "");
  return crypto.subtle.timingSafeEqual(given, await hash(`Bearer ${env.TOKEN}`));
}

function dropOld(env: Env) {
  return env.DB.prepare("DELETE FROM mail WHERE received < ?")
    .bind(Date.now() - maxAge)
    .run();
}

async function read(message: ForwardableEmailMessage) {
  const mail = {
    sender: cut(message.from, maxLine), // as the sending server gave it
    to: cut(message.to, maxLine),
    from: cut(message.headers.get("From") ?? "", maxLine),
    subject: cut(message.headers.get("Subject") ?? "", maxLine),
    date: cut(message.headers.get("Date") ?? "", maxLine),
    body: "",
    files: [] as string[],
    cut: message.rawSize > maxRead, // the end is missing, maybe with files
  };
  try {
    const parsed = await PostalMime.parse(await start(message.raw));
    const body = (parsed.text?.trim() || textOf(parsed.html ?? "")).trim();
    mail.from = cut(parsed.from ? named(parsed.from) : mail.from, maxLine);
    mail.subject = cut(parsed.subject ?? mail.subject, maxLine);
    mail.date = cut(parsed.date ?? mail.date, maxLine);
    mail.body = cut(body, maxBody);
    mail.cut ||= body.length > maxBody;
    mail.files = parsed.attachments.slice(0, maxFiles).map((a) => cut(a.filename ?? a.mimeType, maxLine));
  } catch (err) {
    console.error("reading a mail:", err instanceof Error ? err.name : "unknown"); // the headers will do
  }
  return mail;
}

// start reads the first part of a mail.
async function start(raw: ReadableStream<Uint8Array>): Promise<Uint8Array> {
  const all = new Uint8Array(maxRead);
  const reader = raw.getReader();
  let size = 0;
  while (size < maxRead) {
    const { done, value } = await reader.read();
    if (done) break;
    const part = value.subarray(0, maxRead - size);
    all.set(part, size);
    size += part.length;
  }
  await reader.cancel();
  return all.subarray(0, size);
}

function named(from: Address): string {
  return from.address ? `${from.name} <${from.address}>`.trim() : from.name;
}

function cut(s: string, length: number): string {
  return s.length > length ? s.slice(0, length) + "…" : s;
}

// textOf takes the text out of a mail that only has HTML.
function textOf(html: string): string {
  let text = "";
  let last = 0;
  let hidden = ""; // the element whose text doesn't show
  html = html.slice(0, maxHTML);
  const add = (end: number) => {
    if (!hidden) text += html.slice(last, end).replace(/\s+/g, " ");
  };
  for (const tag of html.matchAll(/<(\/?)([a-z!][a-z0-9]*)[^<>]*>/gi)) {
    add(tag.index);
    last = tag.index + tag[0].length;
    const name = tag[2].toLowerCase();
    if (hidden) {
      if (tag[1] && name === hidden) hidden = "";
    } else if (!tag[1] && /^(style|script|title)$/.test(name)) {
      hidden = name;
    } else if (/^(br|p|div|tr|li|h[1-6]|table)$/.test(name)) {
      text += "\n";
    }
  }
  add(html.length);
  const marks: Record<string, string> = { nbsp: " ", amp: "&", lt: "<", gt: ">", quot: '"', apos: "'" };
  return text
    .replace(/&(?:#(\d{1,7})|#x([0-9a-f]{1,6})|([a-z]{2,8}));/gi, (all, dec, hex, name) => {
      if (name) return marks[name.toLowerCase()] ?? all;
      const code = dec ? Number(dec) : parseInt(hex, 16);
      return code <= 0x10ffff ? String.fromCodePoint(code) : all;
    })
    .split("\n")
    .map((line) => line.replace(/\s+/g, " ").trim())
    .filter(Boolean)
    .join("\n");
}
