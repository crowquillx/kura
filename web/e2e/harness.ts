import { type ChildProcess, execFileSync, spawn, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

export const WEB = resolve(import.meta.dirname, "..");
export const REPO = resolve(WEB, "..");
/** Private inputs and screenshots. KURA_E2E_LOCAL points elsewhere; a directory without the manifest skips the real seed. */
export const LOCAL = process.env.KURA_E2E_LOCAL ? resolve(process.env.KURA_E2E_LOCAL) : join(REPO, "local");
export const SCREENSHOTS = join(LOCAL, "screenshots");

/** The binary under test. Built by global-setup unless KURA_E2E_BIN names one. */
export const BIN = process.env.KURA_E2E_BIN ? resolve(process.env.KURA_E2E_BIN) : join(WEB, ".e2e", "kura");

export const ADMIN = { username: "admin", password: "correct-horse-battery-staple" };

export type SeedName = "synthetic" | "real";

const REAL_FILES = {
  links: join(LOCAL, "library-links.tsv"),
  sizes: join(LOCAL, "library-sizes.tsv"),
  animeLists: join(LOCAL, "anime-list-master.xml"),
  animap: join(LOCAL, "animap.json"),
};

/** The private real-library manifest is optional: local/ is not in Git. */
export function realSeedAvailable(): boolean {
  return Object.values(REAL_FILES).every((f) => existsSync(f));
}

/** Runs `go` from PATH, or through `nix shell` when it is not installed. */
export function goCommand(args: string[]): [string, string[]] {
  const have = spawnSync("go", ["version"], { stdio: "ignore" });
  if (have.status === 0) return ["go", args];
  return ["nix", ["shell", "nixpkgs#go", "-c", "go", ...args]];
}

export interface Report {
  anime: number;
  episodes: number;
  source_links: number;
  assets_by_state: Record<string, number>;
  identifications: { status: string; tier: string; n: number }[];
  review_reasons: { reason: string; n: number }[] | null;
  io_total: { metadata_calls: number; content_opens: number; content_bytes_read: number };
}

export interface Seeded {
  name: SeedName;
  dir: string;
  dataDir: string;
  /** An empty directory for a presentation root. */
  presentationDir: string;
  globalArgs: string[];
  report: Report;
  reviewCount: number;
  assetTotal: number;
}

function kura(args: string[]): string {
  return execFileSync(BIN, args, { cwd: REPO, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], maxBuffer: 64 << 20 });
}

/**
 * The always-available seed: a few links of one show, written here, against
 * the hand-written dataset fixtures of internal/mapping/testdata. Two files
 * are linked under an episode their release name contradicts (review items)
 * and one link dangles.
 */
function syntheticManifest(dir: string): { links: string; sizes: string; animeLists: string; animap: string; mount: string } {
  const mount = "/mnt/remote/debrid";
  const rel = `${mount}/__all__/Naruto.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE/`;
  const show = "anime/Naruto (2002) [tvdbid-78857]/";
  const file = (n: string) => `${rel}Naruto.${n}.v4.480p.DVD.Dual-Audio.FLAC2.0.Hi10P.x264-JySzE.mkv`;
  // 001 agrees with its link. 103 and 104 are each linked as an early
  // episode only, against the number in their release name: review items.
  const links = [
    `${show}Season 01/Naruto (2002) - S01E01 - 001 - Enter Naruto Uzumaki! [DVD v4]-JySzE.mkv\t${file("001")}`,
    `${show}Season 01/Naruto (2002) - S01E03 - 003 - Sasuke and Sakura Friends or Foes [DVD v4]-JySzE.mkv\t${file("103")}`,
    `${show}Season 01/Naruto (2002) - S01E04 - 004 - Pass or Fail Survival Test [DVD v4]-JySzE.mkv\t${file("104")}`,
    `${show}Season 01/Naruto (2002) - S01E09 - 009 - Dangling.mkv\t${file("009")}`,
  ];
  const sizes = [`734003200\t${file("001")}`, `734003203\t${file("103")}`, `734003204\t${file("104")}`];
  const linksFile = join(dir, "links.tsv");
  const sizesFile = join(dir, "sizes.tsv");
  writeFileSync(linksFile, links.join("\n") + "\n");
  writeFileSync(sizesFile, sizes.join("\n") + "\n");
  const fixtures = join(REPO, "internal", "mapping", "testdata");
  return { links: linksFile, sizes: sizesFile, animeLists: join(fixtures, "anime-lists.xml"), animap: join(fixtures, "animap.json"), mount };
}

/** Seeds a fresh data directory with the command line, the way an operator would. */
export function seed(name: SeedName): Seeded {
  const dir = mkdtempSync(join(tmpdir(), `kura-e2e-${name}-`));
  const dataDir = join(dir, "data");
  const presentationDir = join(dir, "published");
  mkdirSync(presentationDir);
  const m = name === "real" ? { ...REAL_FILES, mount: "/mnt/remote/decypharr" } : syntheticManifest(dir);
  kura(["--data-dir", dataDir, "datasets", "import-file", "anime-lists", m.animeLists]);
  kura(["--data-dir", dataDir, "datasets", "import-file", "animap", m.animap]);
  const globalArgs = ["--data-dir", dataDir, "--manifest", m.links, "--sizes", m.sizes];
  kura([...globalArgs, "import", "--root", "reference", "--library-path", "/library", "--mount-path", m.mount, "--mount-sentinel", "__all__"]);
  const report = JSON.parse(kura([...globalArgs, "report", "--json"])) as Report;
  return {
    name,
    dir,
    dataDir,
    presentationDir,
    globalArgs,
    report,
    reviewCount: report.identifications.filter((i) => i.status === "review").reduce((n, i) => n + i.n, 0),
    assetTotal: Object.values(report.assets_by_state).reduce((n, v) => n + v, 0),
  };
}

function freePort(): Promise<number> {
  return new Promise((ok, fail) => {
    const s = createServer();
    s.once("error", fail);
    s.listen(0, "127.0.0.1", () => {
      const a = s.address();
      const port = typeof a === "object" && a ? a.port : 0;
      s.close(() => ok(port));
    });
  });
}

export interface Running {
  baseURL: string;
  seeded: Seeded;
  stop: () => Promise<void>;
}

/** Starts `kura serve --no-scheduler` on a free loopback port and waits for /health. */
export async function start(seeded: Seeded): Promise<Running> {
  const port = await freePort();
  const baseURL = `http://127.0.0.1:${port}`;
  let log = "";
  const child: ChildProcess = spawn(BIN, [...seeded.globalArgs, "serve", "--no-scheduler", "--listen", `127.0.0.1:${port}`], {
    cwd: REPO,
    // No test may contact AniList, ani.zip or an image host: the server
    // starts with every metadata service switched off.
    env: { ...process.env, KURA_OFFLINE: "1" },
    stdio: ["ignore", "pipe", "pipe"],
  });
  child.stdout?.on("data", (b: Buffer) => (log += b.toString()));
  child.stderr?.on("data", (b: Buffer) => (log += b.toString()));
  const deadline = Date.now() + 30_000;
  for (;;) {
    if (child.exitCode !== null) throw new Error(`kura serve exited with ${child.exitCode}:\n${log}`);
    try {
      const res = await fetch(`${baseURL}/api/v1/health`);
      if (res.ok) break;
    } catch {
      // Not listening yet.
    }
    if (Date.now() > deadline) {
      child.kill("SIGKILL");
      throw new Error(`kura serve did not answer /health in 30 s:\n${log}`);
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  return {
    baseURL,
    seeded,
    stop: async () => {
      if (child.exitCode === null) {
        const exited = new Promise((r) => child.once("exit", r));
        child.kill("SIGTERM");
        await Promise.race([exited, new Promise((r) => setTimeout(r, 8000))]);
        if (child.exitCode === null) child.kill("SIGKILL");
      }
      rmSync(seeded.dir, { recursive: true, force: true });
    },
  };
}
