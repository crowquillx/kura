import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";

/**
 * A stand-in Torznab indexer for the journey and the screenshots, written
 * here because internal/testfakes is a Go test package with no command to
 * run it. It follows the same document (docs/research/acquisition-and-
 * storage.md, section 8): `t=caps`, `t=search` and `t=tvsearch` under /api,
 * an `<error>` document with HTTP 200 for a wrong key, and items that carry
 * an info hash. It is not a recording of a live indexer, and a test that
 * passes against it shows nothing about one.
 */
export interface FakeItem {
  title: string;
  /** 40 hex characters. */
  infoHash: string;
  size: number;
  files?: number;
  seeders: number;
  /** Days before now. */
  ageDays: number;
}

export const FAKE_KEY = "e2e-indexer-key";

const MIB = 1024 * 1024;
const hash = (n: number) => n.toString(16).padStart(40, "0");

/** Releases of the synthetic seed's show (AniDB 239), of its sequel (off target), and one the default profile rejects. */
export const FAKE_ITEMS: FakeItem[] = [
  { title: "[MTBB] Naruto - 005 [BD 1080p HEVC FLAC] [1A2B3C4D].mkv", infoHash: hash(0xa1), size: 1420 * MIB, seeders: 41, ageDays: 400 },
  { title: "[SubsPlease] Naruto - 005 (1080p) [8C5B2A1F].mkv", infoHash: hash(0xa2), size: 1380 * MIB, seeders: 212, ageDays: 3 },
  { title: "[Judas] Naruto - 005 [WEBRip 720p x265 AAC] [Dual-Audio].mkv", infoHash: hash(0xa3), size: 310 * MIB, seeders: 12, ageDays: 90 },
  { title: "[DeadFish] Naruto - 005 [BD][720p][AAC].mp4", infoHash: hash(0xa4), size: 250 * MIB, seeders: 3, ageDays: 2900 },
  { title: "[Erai-raws] Naruto - 005 [360p].mkv", infoHash: hash(0xa5), size: 95 * MIB, seeders: 7, ageDays: 30 },
  { title: "[SubsPlease] Naruto Shippuuden - 005 (1080p) [0F0F0F0F].mkv", infoHash: hash(0xa6), size: 1390 * MIB, seeders: 88, ageDays: 10 },
  { title: "[Kametsu] Naruto - 001-220 [DVD 480p Dual-Audio FLAC Hi10P] (Batch)", infoHash: hash(0xa7), size: 98_000 * MIB, files: 220, seeders: 25, ageDays: 1500 },
];

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

function matches(title: string, query: string): boolean {
  const t = title.toLowerCase();
  return query
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => t.includes(w));
}

function feed(items: FakeItem[], origin: string): string {
  const body = items
    .map((it, i) => {
      const link = `${origin}/dl/${i + 1}?apikey=${FAKE_KEY}`;
      const date = new Date(Date.now() - it.ageDays * 86_400_000).toUTCString();
      return (
        `<item><title>${esc(it.title)}</title><guid>${origin}/view/${it.infoHash}</guid><comments>${origin}/view/${it.infoHash}</comments>` +
        `<pubDate>${date}</pubDate><size>${it.size}</size><link>${esc(link)}</link><enclosure url="${esc(link)}" length="${it.size}" type="application/x-bittorrent"/>` +
        `<torznab:attr name="category" value="5070"/><torznab:attr name="files" value="${it.files ?? 1}"/>` +
        `<torznab:attr name="seeders" value="${it.seeders}"/><torznab:attr name="peers" value="${it.seeders + 1}"/>` +
        `<torznab:attr name="infohash" value="${it.infoHash}"/><torznab:attr name="magneturl" value="magnet:?xt=urn:btih:${it.infoHash}"/></item>`
      );
    })
    .join("");
  return `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>${body}</channel></rss>`;
}

export interface TorznabFake {
  url: string;
  /** Every request as "path?query", without the key. */
  requests: string[];
  stop: () => Promise<void>;
}

export async function startTorznabFake(items: FakeItem[] = FAKE_ITEMS): Promise<TorznabFake> {
  const requests: string[] = [];
  const server: Server = createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fake");
    const q = url.searchParams;
    const key = q.get("apikey");
    q.delete("apikey");
    requests.push(`${url.pathname}?${q.toString()}`);
    res.setHeader("Content-Type", "application/xml");
    if (url.pathname !== "/api") {
      res.statusCode = 404;
      res.end();
      return;
    }
    if (key !== FAKE_KEY) {
      // Many servers answer errors with HTTP 200.
      res.end(`<?xml version="1.0" encoding="UTF-8"?><error code="100" description="Incorrect user credentials"/>`);
      return;
    }
    const origin = `http://${req.headers.host ?? "fake"}`;
    switch (q.get("t")) {
      case "caps":
        res.end(
          `<?xml version="1.0" encoding="UTF-8"?><caps><limits max="100" default="50"/><searching><search available="yes" supportedParams="q"/>` +
            `<tv-search available="yes" supportedParams="q,season,ep"/></searching><categories><category id="5000" name="TV"><subcat id="5070" name="Anime"/></category></categories></caps>`,
        );
        return;
      case "search":
      case "tvsearch": {
        const text = q.get("q") ?? "";
        res.end(feed(text === "" ? items : items.filter((it) => matches(it.title, text)), origin));
        return;
      }
      default:
        res.end(`<?xml version="1.0" encoding="UTF-8"?><error code="202" description="No such function"/>`);
    }
  });
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok));
  const port = (server.address() as AddressInfo).port;
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    stop: () => new Promise<void>((ok) => server.close(() => ok())),
  };
}
