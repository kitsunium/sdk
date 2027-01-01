// docs/site/scripts/lib/search-index.mjs — the testable half of
// index-search.mjs: which directories of a built site are releases, and how
// many pages a Pagefind bundle holds. Unit-tested in search-index.test.mjs.

import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

//: the bundle's directory inside its release, as Search.astro asks for it.
export const INDEX_DIR = "_pagefind";

const MAJOR = /^v\d+$/;

const directories = (dir) =>
  readdirSync(dir, { withFileTypes: true })
    .filter((e) => e.isDirectory())
    .map((e) => e.name);

/**
 * The releases of a built site, by name: the directories of `dist` holding a
 * major (`<release>/v1/`), as the site's URLs are laid out. `_astro/` and
 * `_search/` hold none.
 *
 * @param {string} dist
 * @returns {string[]}
 */
export function builtReleases(dist) {
  return directories(dist)
    .filter((release) => directories(join(dist, release)).some((d) => MAJOR.test(d)))
    .sort();
}

/**
 * The pages a Pagefind bundle indexes, every language counted; 0 when the
 * bundle is absent.
 *
 * @param {string} bundle   the directory holding pagefind-entry.json
 * @returns {number}
 */
export function indexedPages(bundle) {
  const entry = join(bundle, "pagefind-entry.json");
  if (!existsSync(entry)) return 0;
  const { languages = {} } = JSON.parse(readFileSync(entry, "utf8"));
  return Object.values(languages).reduce((n, l) => n + (l.page_count ?? 0), 0);
}
