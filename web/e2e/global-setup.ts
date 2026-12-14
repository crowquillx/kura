import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync } from "node:fs";
import { dirname } from "node:path";
import { BIN, goCommand, REPO, WEB } from "./harness";

/**
 * Builds what the tests drive: the interface into web/dist, then the Go
 * binary that embeds it. Set KURA_E2E_BIN to test an existing binary (it
 * must already embed a current interface build); set KURA_E2E_SKIP_UI_BUILD
 * to reuse web/dist as it is.
 */
export default function globalSetup(): void {
  if (process.env.KURA_E2E_BIN) {
    if (!existsSync(BIN)) throw new Error(`KURA_E2E_BIN does not exist: ${BIN}`);
    return;
  }
  if (!process.env.KURA_E2E_SKIP_UI_BUILD) {
    execFileSync("pnpm", ["exec", "vite", "build"], { cwd: WEB, stdio: "inherit" });
  }
  mkdirSync(dirname(BIN), { recursive: true });
  const [cmd, args] = goCommand(["build", "-o", BIN, "./cmd/kura"]);
  execFileSync(cmd, args, { cwd: REPO, stdio: "inherit" });
}
