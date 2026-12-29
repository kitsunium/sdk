#!/usr/bin/env node
// docs/site/scripts/index-search.mjs — the full-text index of the built site,
// one release at a time.
//
// Pagefind holds every page it indexes in memory until it writes the bundle.
// One run over the whole dist/ grew with the history: it indexed 23,706 pages
// on 25 October 2026, and at 40,280 (29 December 2026) the deploy's 16 GB
// runner died while it ran (#1062). Each release now has a bundle of its own,
// dist/<release>/_pagefind/, written by a process of its own: the memory is
// bounded by one release, not by their number.
//
// Search.astro loads the bundle of the release the page belongs to. Pagefind
// puts the parent of its bundle's directory in front of every result's URL, so
// indexing dist/<release>/ gives /<base>/<release>/<major>/… without an option.
//
// A release with no page indexed fails the build: its search would be empty
// and nothing else would say so.

import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { builtReleases, INDEX_DIR, indexedPages } from "./lib/search-index.mjs";

const SITE_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const DIST = join(SITE_ROOT, "dist");
const PAGEFIND = join(SITE_ROOT, "node_modules", "pagefind", "lib", "runner", "bin.cjs");

function indexRelease(release) {
  const site = join(DIST, release);
  const r = spawnSync(
    process.execPath,
    [PAGEFIND, "--site", site, "--output-subdir", INDEX_DIR, "--quiet"],
    { cwd: SITE_ROOT, stdio: "inherit" },
  );
  if (r.status !== 0) {
    throw new Error(`${release}: pagefind failed (exit ${r.status ?? r.signal ?? r.error?.message})`);
  }
  const pages = indexedPages(join(site, INDEX_DIR));
  if (pages === 0) throw new Error(`${release}: pagefind indexed no page`);
  return pages;
}

function main() {
  const releases = existsSync(DIST) ? builtReleases(DIST) : [];
  if (releases.length === 0) {
    throw new Error(`no release in ${relative(SITE_ROOT, DIST)}/ — run build-site.mjs first`);
  }
  let total = 0;
  releases.forEach((release, i) => {
    const pages = indexRelease(release);
    total += pages;
    console.log(`[index-search] ${i + 1}/${releases.length} ${release}: ${pages} pages`);
  });
  console.log(`[index-search] ${total} pages indexed, one bundle per release`);
}

try {
  main();
} catch (err) {
  console.error(`[index-search] ${err.message ?? err}`);
  process.exit(1);
}
