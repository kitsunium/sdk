// Unit tests for the per-release full-text index (lib/search-index.mjs). Run
// via `npm test`.

import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { builtReleases, indexedPages } from "./search-index.mjs";

function tree(t) {
  const dir = mkdtempSync(join(tmpdir(), "search-index-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test("a release is a directory holding a major; assets and files are none", (t) => {
  const dist = tree(t);
  for (const d of ["0.2.0/v1/adr", "0.10.0/v2", "local/v1", "_astro/chunks", "_search", "0.1.0/_pagefind"]) {
    mkdirSync(join(dist, d), { recursive: true });
  }
  writeFileSync(join(dist, "index.html"), "");
  assert.deepEqual(builtReleases(dist), ["0.10.0", "0.2.0", "local"]);
});

test("a bundle's pages are counted over its languages, and an absent bundle has none", (t) => {
  const bundle = tree(t);
  assert.equal(indexedPages(bundle), 0);
  writeFileSync(
    join(bundle, "pagefind-entry.json"),
    JSON.stringify({ version: "1.5.2", languages: { en: { page_count: 260 }, fr: { page_count: 2 } } }),
  );
  assert.equal(indexedPages(bundle), 262);
  writeFileSync(join(bundle, "pagefind-entry.json"), JSON.stringify({ version: "1.5.2", languages: {} }));
  assert.equal(indexedPages(bundle), 0);
});
