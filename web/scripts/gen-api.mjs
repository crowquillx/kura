// Generates src/api/schema.d.ts from ../api/openapi.yaml.
//
// The document is hand-written and is read by a lenient parser on the Go
// side. A strict YAML parser refuses a plain scalar that contains ": " (for
// example a description holding a JSON sample), so such single-line values
// are quoted in a temporary copy before openapi-typescript reads it. The
// source document is not changed.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const source = resolve(here, "../../api/openapi.yaml");
const out = resolve(here, "../src/api/schema.d.ts");

const fixed = readFileSync(source, "utf8")
  .split("\n")
  .map((line) => {
    const m = /^(\s*(?:description|summary): )(.*)$/.exec(line);
    if (!m) return line;
    const value = m[2];
    if (/^["'|>]/.test(value) || !/: |\s#/.test(value)) return line;
    return m[1] + JSON.stringify(value);
  })
  .join("\n");

const dir = mkdtempSync(join(tmpdir(), "kura-openapi-"));
try {
  const copy = join(dir, "openapi.yaml");
  writeFileSync(copy, fixed);
  execFileSync("openapi-typescript", [copy, "-o", out], { stdio: "inherit" });
} finally {
  rmSync(dir, { recursive: true, force: true });
}
