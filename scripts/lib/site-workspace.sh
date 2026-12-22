# shellcheck shell=bash
# scripts/lib/site-workspace.sh — isolated Hugo workspaces (issue #251 / PUB-05).
#
# Sourced by scripts/site-test.sh (fixture verification) and
# scripts/site-build.sh (production build). Both build in a throwaway copy of
# the Hugo source tree instead of web/ itself, so:
#   - fixture tests never write web/data, web/content/stories or web/public;
#   - a production build sees exactly the selected snapshot, never data or
#     story pages left in web/ by an earlier export, restore or test run.
#
# site_workspace_prepare SRC DEST copies the hand-authored Hugo source (config,
# layouts, assets, static, archetypes, tracked content) from SRC into DEST and
# leaves DEST/data and DEST/content/stories empty except for the hand-authored
# stories/_index.md and the stories content adapter (stories/_content.gotmpl,
# issue #456: story pages are rendered from the snapshot projection, not from
# Markdown). Build outputs, caches, fixtures and prepared image
# variants (static/media, restored from the snapshot only) are not copied.
site_workspace_prepare() {
  local src="$1" dest="$2" f
  if [[ ! -f "$src/hugo.toml" ]]; then
    echo "ERROR: $src is not a Hugo source directory (no hugo.toml)" >&2
    return 1
  fi
  mkdir -p "$dest"
  tar -C "$src" \
    --exclude=./public \
    --exclude=./resources \
    --exclude=./data \
    --exclude=./fixtures \
    --exclude=./static/media \
    --exclude=./.site-test-tmp \
    --exclude=./.hugo_build.lock \
    --exclude=./hugo_stats.json \
    --exclude='./*.log' \
    -cf - . | tar -C "$dest" -xf -
  # Stray Markdown story pages are never part of the source tree; only the
  # hand-authored section page and the content adapter survive. Since issue
  # #456 story pages are rendered from the snapshot projection, any *.md left
  # here by an older export would duplicate adapter pages.
  if [[ -d "$dest/content/stories" ]]; then
    for f in "$dest/content/stories/"*.md; do
      [[ -f "$f" ]] || continue
      [[ "$(basename "$f")" == "_index.md" ]] && continue
      rm -f "$f"
    done
  fi
  mkdir -p "$dest/data" "$dest/content/stories"
}

# site_tree_digest DIR prints one digest line for every file under DIR (path
# and content hash, sorted), or nothing when DIR does not exist. Comparing two
# digests detects any file added, removed or changed under DIR.
site_tree_digest() {
  local dir="$1"
  [[ -d "$dir" ]] || return 0
  (cd "$dir" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 2>/dev/null) || true
}

# site_story_pages OUT prints the number of rendered story detail pages under
# OUT/stories: archive pagination (stories/page/N/), alias redirect pages
# (merged story slugs) and the undated stories' listing (/stories/undated/,
# issue #637 / HS-043) are not story pages.
site_story_pages() {
  local out="$1" page n=0
  if [[ -d "$out/stories" ]]; then
    while IFS= read -r page; do
      grep -q 'http-equiv="refresh"' "$page" && continue
      n=$((n + 1))
    done < <(find "$out/stories" -mindepth 2 -maxdepth 2 -name index.html -not -path "$out/stories/page/*" -not -path "$out/stories/undated/*")
  fi
  echo "$n"
}
