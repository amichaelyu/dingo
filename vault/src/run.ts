import { spawn } from "node:child_process"

/** Runs a program and returns what it printed. Errors never include that. */
export function run(cmd: string, args: string[], o: { input?: string; env?: Record<string, string>; cwd?: string; limit?: number } = {}): Promise<string> {
  return new Promise((done, fail) => {
    const p = spawn(cmd, args, { cwd: o.cwd, env: { ...process.env, ...o.env }, stdio: ["pipe", "pipe", "ignore"], timeout: o.limit ?? 60_000 })
    let out = ""
    p.stdout.setEncoding("utf8").on("data", d => (out += d))
    p.on("error", () => fail(new Error(`${cmd} couldn't start`)))
    p.on("close", code => (code === 0 ? done(out) : fail(new Error(`${cmd} ${args[0]} failed (${code ?? "stopped"})`))))
    p.stdin.on("error", () => {})
    p.stdin.end(o.input ?? "")
  })
}
