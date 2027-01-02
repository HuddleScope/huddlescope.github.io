// Saved stories and local reading history (issue #567 / HS-RD-10):
// bookmark toggles on every story layout and the story detail page, the
// Saved entry in the masthead, and the /saved/ page.
//
// Progressive enhancement. The bookmark buttons are rendered hidden and
// this script reveals them; without it every listing, the rotator and the
// story detail page are the full experience and the /saved/ page keeps
// its server-rendered empty state. The stored values are STABLE IDs —
// the snapshot story IDs the cards already carry in data-story — kept on
// the device through the shared preference helper (assets/js/prefs.js,
// scopes "saved" and "history"): no account, no server writes, and never
// an article body. The /saved/ page resolves titles from the public
// search index (/search/index.json), fetched on first use only.
//
// Issue #638 (HS-044): story images on the saved cards. The shared
// search index stays image-free on purpose (the search dialog fetches it
// on every page), so the page resolves each saved story's own shell
// (/stories/<slug>/, the light stubs of issue #624) instead: at most one
// fetch per saved ID, a bounded concurrency, resolved on first render and
// cached for the rest of the page session, and the story-media figure the
// shell already renders (partials/story-media.html) is read back into an
// image projection through assets/js/story-cards.js. A shell that is
// missing, expired or image-free (a light stub) keeps the text-only card;
// the expired-stories reporting is unchanged. Decision recorded in
// web/README-site.md: the alternative (a compact media map for the newest
// N search-index entries) would tax every visitor of the site to solve a
// problem only bookmarkers have.
//
// Issue #670 (HS-069): the masthead badge counts viewable stories only.
// A story leaves the coverage window (~7 days in production, #622 /
// HS-038) together with its search-index entry, so a bookmark outlives
// its story: the /saved/ render records the saved IDs the index could
// not resolve under the "saved-expired" scope (the replace-not-append
// set converges as the window rolls) and every page subtracts that
// intersection, so the badge agrees with what /saved/ renders instead
// of counting expired bookmarks. The /saved/ page also carries a
// standing note about the window, and the expired note grows a sentence
// pointing at the same fact.
//
// The reading history stays a count line (issue #638 note): if it ever
// renders as cards, it resolves its images through this same shell path.
//
// Markup contract:
//   button[data-bookmark]           the toggle; data-story-id the stable
//                                   story ID. Rendered hidden until this
//                                   script reveals it; a bookmark never
//                                   navigates (it is a button, type=button)
//   [data-story]                    a story card/rotator slide carrying
//                                   its snapshot story ID; gets
//                                   data-read="true" once read
//   [data-story-page]               the story detail page; the attribute
//                                   is the story ID, recorded as read on
//                                   load
//   [data-saved-count]              the masthead count badge (hidden at 0)
//   [data-saved-page]               the /saved/ page;
//                                   data-saved-index the index URL,
//                                   data-stories-base the story pages'
//                                   baseURL-aware base path (#604)
//   [data-saved-status]             the status line (role="status")
//   [data-saved-list]               the saved stories list (the card
//                                   grid when assets/js/story-cards.js
//                                   loads with it, issue #606)
//   [data-saved-expired]            the expired-stories note
//   [data-saved-window]             the coverage-window note (static,
//                                   server-rendered, issue #670)
//   [data-history-count]            the reading-history count line
//   [data-history-clear]            the clear-history button
//
// Results are built with createElement/textContent, so a headline can
// never inject markup. Storage failures degrade to a per-page session
// (prefs.js keeps the values in memory). The pure helpers are exported
// for the Node unit tests.
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (typeof document !== 'undefined') {
    // Wait for DOMContentLoaded so the first render happens after every
    // deferred script of the page has run: issue #606 pages load the
    // story-card builder after this script, and the saved-page index
    // fetch could otherwise resolve before that script executes (the
    // render would fall back to the plain list by accident).
    // "complete" only happens for late execution, which initializes
    // right away.
    if (document.readyState === 'complete') {
      api.initAll(document);
    } else {
      document.addEventListener('DOMContentLoaded', function () { api.initAll(document); });
    }
  }
}(this, function () {
  'use strict';

  // Both lists are bounded: the overflow of a hand-edited value would be
  // dropped on the next write anyway, so it is dropped on read instead.
  var MAX_SAVED = 100;
  var MAX_HISTORY = 200;

  // Issue #638: the shell fetches stay bounded — this many in flight at
  // once, at most one request per saved story ID per page session.
  var SHELL_CONCURRENCY = 4;

  // ------------------------------------------------------------------
  // Pure helpers (the unit tests pin these).
  // ------------------------------------------------------------------

  // The stored preference is a JSON array of story IDs. Anything else
  // (empty storage, corrupt JSON, a hand edit, another build) reads as
  // an empty list: corrupt data migrates to the empty state instead of
  // crashing or bookmarking "undefined".
  function parseStored(raw, max) {
    var limit = max == null ? MAX_SAVED : max;
    var ids = [];
    if (typeof raw !== 'string' || raw === '') return ids;
    var parsed;
    try {
      parsed = JSON.parse(raw);
    } catch (err) {
      return ids;
    }
    if (!Array.isArray(parsed)) return ids;
    var seen = {};
    for (var i = 0; i < parsed.length && ids.length < limit; i++) {
      var id = parsed[i];
      if (typeof id !== 'string') continue;
      id = id.trim();
      if (id === '' || seen[id]) continue;
      seen[id] = true;
      ids.push(id);
    }
    return ids;
  }

  function serialize(ids) {
    return JSON.stringify(ids || []);
  }

  // The bookmark toggle: returns the new list and whether the story ends
  // up saved. A saved story is removed (unsave); the list stays bounded.
  function toggleId(ids, id, max) {
    var limit = max == null ? MAX_SAVED : max;
    var next = [];
    var saved = false;
    var found = false;
    for (var i = 0; i < (ids || []).length; i++) {
      if (ids[i] === id) {
        found = true;
      } else {
        next.push(ids[i]);
      }
    }
    if (!found && next.length < limit) {
      next.push(id);
      saved = true;
    }
    return { ids: next, saved: saved };
  }

  // Reading history: newest first, deduplicated, bounded. A story read
  // twice moves to the front instead of being stored twice.
  function addToHistory(ids, id, max) {
    var limit = max == null ? MAX_HISTORY : max;
    var next = [id];
    for (var i = 0; i < (ids || []).length && next.length < limit; i++) {
      if (ids[i] !== id) next.push(ids[i]);
    }
    return next;
  }

  // The saved stories against the public search index (entries carry the
  // story ID in "i", slug in "s"). Output:
  //   items       the saved stories still in the index, newest first
  //               (undated last, slug breaks ties)
  //   expired     saved IDs the index no longer knows (dropped from recent
  //               coverage): the page reports the count instead of dropping
  //               them silently
  //   expiredIds  the same expired IDs (issue #670): the /saved/ render
  //               stores them under the "saved-expired" scope so the
  //               masthead badge can subtract them on every page
  function buildSavedList(ids, index) {
    var entries = (index && index.entries) || [];
    var byId = {};
    for (var i = 0; i < entries.length; i++) {
      var e = entries[i];
      if (e && typeof e.i === 'string' && e.i !== '' && !byId[e.i]) byId[e.i] = e;
    }
    var items = [];
    var expired = 0;
    var expiredIds = [];
    for (i = 0; i < (ids || []).length; i++) {
      var hit = byId[ids[i]];
      if (hit) {
        // src rides along for the card's publisher attribution
        // (issue #606); the plain-list fallback ignores it.
        items.push({ i: ids[i], s: hit.s || '', t: hit.t || '', at: hit.at || '', lg: hit.lg || '', src: hit.src || '' });
      } else {
        expired += 1;
        expiredIds.push(ids[i]);
      }
    }
    items.sort(function (a, b) {
      if (!a.at) return b.at ? 1 : 0;
      if (!b.at) return -1;
      return a.at < b.at ? 1 : a.at > b.at ? -1 : (a.s || '') < (b.s || '') ? -1 : 1;
    });
    return { items: items, expired: expired, expiredIds: expiredIds };
  }

  // Issue #670 (HS-069): the honest badge count — the saved stories the
  // browser has not recorded as expired. The expired set is recomputed
  // from scratch on every /saved/ render (saved minus index-resolvable),
  // so subtracting its intersection keeps the masthead badge in step with
  // the page on every other page, with no index fetch just for a badge.
  // Junk in the expired list is ignored; the count never goes negative.
  function viewableCount(saved, expired) {
    // A null-prototype map: a hand-edited "__proto__" ID must stay an
    // ordinary key, never the prototype.
    var gone = Object.create(null);
    for (var i = 0; i < (expired || []).length; i++) {
      if (typeof expired[i] === 'string') gone[expired[i]] = true;
    }
    var n = 0;
    for (i = 0; i < (saved || []).length; i++) {
      if (!gone[saved[i]]) n += 1;
    }
    return n;
  }

  // The canonical story URL (issue #604 / HS-RD-15): base-path aware,
  // so a saved-story link resolves the same on /saved/ and anywhere
  // else the script runs. The base is the layout-provided
  // data-stories-base ("stories/" | relURL); a missing or empty base
  // falls back to the site-root "/stories/". The slug is percent-encoded
  // and the URL always ends in "/" (the pages are directories).
  function storyUrl(base, slug) {
    var prefix = base == null || base === '' ? '/stories/' : String(base);
    return prefix + encodeURIComponent(slug || '') + '/';
  }

  // Issue #638: the saved stories whose shell has not been resolved yet
  // (missing from the cache and not in flight), deduplicated by slug —
  // the fetch queue's work list. Pure: the DOM pass pins the cache.
  function pendingShells(items, resolved) {
    var out = [];
    for (var i = 0; i < (items || []).length; i++) {
      var slug = items[i] && items[i].s;
      if (!slug) continue;
      // A cached null (the shell resolved without an eligible figure)
      // counts as resolved: the key is present, the value is not.
      if (resolved && Object.prototype.hasOwnProperty.call(resolved, slug)) continue;
      if (out.indexOf(slug) === -1) out.push(slug);
    }
    return out;
  }

  // Relative age for the saved list's time chips ("2h ago"); blank when
  // the date is missing, invalid or from a badly skewed clock. (Shared
  // wording with the following feed, pinned in both test suites.)
  function ageLabel(at, now) {
    if (!at) return '';
    var then = Date.parse(at);
    if (isNaN(then)) return '';
    var when = now == null ? Date.now() : now;
    var seconds = Math.floor((when - then) / 1000);
    if (seconds < -60) return '';
    if (seconds < 60) return 'just now';
    var minutes = Math.floor(seconds / 60);
    if (minutes < 60) return minutes + 'm ago';
    var hours = Math.floor(minutes / 60);
    if (hours < 24) return hours + 'h ago';
    var days = Math.floor(hours / 24);
    return days + 'd ago';
  }

  // Wording (kept pure so the tests pin it). The accessible name of a
  // toggle always starts with its visible word, so speech input users
  // can say what they see (WCAG 2.5.3).
  function countText(n) {
    return n === 1 ? '1 story saved.' : n + ' stories saved.';
  }
  function emptyText() {
    return 'You have not saved any stories yet.';
  }
  function loadingText() {
    return 'Loading your saved stories\u2026';
  }
  function errorText() {
    return 'The saved stories could not be loaded. Check the connection and try again.';
  }
  // Issue #670 (HS-069): the expired note grows a second sentence — the
  // coverage window is the reason, and the /saved/ page carries the same
  // fact as a standing note (data-saved-window).
  function expiredText(count) {
    return (count === 1
      ? 'One saved story is no longer in recent coverage.'
      : count + ' saved stories are no longer in recent coverage.') +
      ' HuddleScope keeps roughly the last 7 days of coverage, so a saved story leaves the list when its story does.';
  }
  function historyText(n) {
    if (n === 0) return 'No stories read on this device yet.';
    return n === 1 ? '1 story read on this device.' : n + ' stories read on this device.';
  }
  function historyClearedText() {
    return 'Reading history cleared.';
  }
  function sessionText() {
    return 'This browser cannot save preferences, so your saved stories last for this session only.';
  }
  function bookmarkLabel(saved, title) {
    return (saved ? 'Saved: ' : 'Save: ') + (title || 'this story');
  }

  // ------------------------------------------------------------------
  // Storage (the only place HSPrefs is touched for this feature).
  // ------------------------------------------------------------------

  function prefs() {
    return typeof window !== 'undefined' && window.HSPrefs ? window.HSPrefs : null;
  }

  // ------------------------------------------------------------------
  // DOM behaviour.
  // ------------------------------------------------------------------

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text != null) node.textContent = text;
    return node;
  }

  // Reveal every bookmark and sync it (and its slot) with the saved set.
  // Repeated references to one story stay in sync: every toggle with the
  // same data-story-id lands in the same state.
  function setBookmarkStates(doc, ids) {
    var buttons = doc.querySelectorAll('button[data-bookmark]');
    for (var i = 0; i < buttons.length; i++) {
      var button = buttons[i];
      var id = button.getAttribute('data-story-id') || '';
      var title = button.getAttribute('data-story-title') || '';
      var saved = id !== '' && ids.indexOf(id) !== -1;
      var slot = button.closest ? button.closest('[data-story-bookmark]') : null;
      if (slot) slot.hidden = false;
      button.hidden = false;
      button.setAttribute('aria-pressed', saved ? 'true' : 'false');
      var mark = button.querySelector('[data-bookmark-mark]');
      if (mark) mark.textContent = saved ? '\u2713' : '+';
      // The /saved/ removal buttons carry their own wording ("Remove");
      // only the card toggles sync the label and the accessible name.
      var label = button.querySelector('[data-bookmark-label]');
      if (label) {
        label.textContent = saved ? 'Saved' : 'Save';
        button.setAttribute('aria-label', bookmarkLabel(saved, title));
      }
    }
  }

  // Read headlines: the card keeps its full-contrast text and gains a
  // marker (an underline in CSS plus a screen-reader note here).
  function applyReads(doc, history) {
    var read = {};
    for (var i = 0; i < (history || []).length; i++) read[history[i]] = true;
    var cards = doc.querySelectorAll('[data-story]');
    for (i = 0; i < cards.length; i++) {
      var card = cards[i];
      var id = card.getAttribute('data-story') || '';
      if (id === '' || !read[id] || card.hasAttribute('data-read')) continue;
      card.setAttribute('data-read', 'true');
      var note = el('span', 'visually-hidden', ' (read)');
      card.appendChild(note);
    }
  }

  // The masthead count badge: hidden at zero, the number otherwise.
  function updateCount(doc, n) {
    var badges = doc.querySelectorAll('[data-saved-count]');
    for (var i = 0; i < badges.length; i++) {
      badges[i].textContent = String(n);
      badges[i].hidden = n === 0;
    }
  }

  // ---- the /saved/ page --------------------------------------------

  function resetPage(doc, state) {
    state.index = null;
    state.failed = false;
    var list = doc.querySelector('[data-saved-list]');
    var status = doc.querySelector('[data-saved-status]');
    var expired = doc.querySelector('[data-saved-expired]');
    var empty = doc.querySelector('[data-saved-empty]');
    if (list) list.textContent = '';
    if (status) status.textContent = '';
    if (expired) {
      expired.textContent = '';
      expired.hidden = true;
    }
    if (empty) empty.hidden = false;
  }

  function renderPage(doc, state) {
    var list = doc.querySelector('[data-saved-list]');
    var status = doc.querySelector('[data-saved-status]');
    var expired = doc.querySelector('[data-saved-expired]');
    var empty = doc.querySelector('[data-saved-empty]');
    if (!list) return;
    if (state.saved.length === 0) {
      list.textContent = '';
      if (status) status.textContent = '';
      if (expired) expired.hidden = true;
      if (empty) empty.hidden = false;
      // Issue #670 (HS-069): nothing is saved, so nothing can be
      // expired — the badge subtraction converges to the empty set here
      // too, and a story saved again afterwards is counted at once.
      state.expired = [];
      var emptyStore = prefs();
      if (emptyStore) emptyStore.set('saved-expired', serialize(state.expired));
      return;
    }
    if (empty) empty.hidden = true;
    if (state.index === null && !state.failed) {
      if (status) status.textContent = loadingText();
      fetchIndex(doc.querySelector('[data-saved-page]').getAttribute('data-saved-index'), function (index) {
        if (index) {
          state.index = index;
          renderPage(doc, state);
        } else {
          state.failed = true;
          if (status) status.textContent = errorText();
        }
      });
      return;
    }
    if (state.failed) {
      if (status) status.textContent = errorText();
      return;
    }
    var result = buildSavedList(state.saved, state.index);
    // Issue #670 (HS-069): the expired set is recomputed from scratch on
    // every render — the saved IDs the index could not resolve — and
    // stored so the masthead badge can subtract it on every page.
    // A replace, not an append: the set converges as the window rolls.
    state.expired = result.expiredIds;
    var expiredStore = prefs();
    if (expiredStore) expiredStore.set('saved-expired', serialize(state.expired));
    if (status) status.textContent = '';
    list.textContent = '';
    // The story base path comes from the /saved/ page itself, so the
    // links stay canonical wherever the page lives (issue #604).
    var base = doc.querySelector('[data-saved-page]').getAttribute('data-stories-base');
    // Issue #606 (HS-RD-17): story cards when the shared builder loads
    // with this page; the plain list stays as the no-builder fallback.
    var cards = typeof window !== 'undefined' && window.HSStoryCards ? window.HSStoryCards : null;
    for (var i = 0; i < result.items.length; i++) {
      var item = result.items[i];
      if (cards) {
        list.appendChild(cards.buildCard(doc, {
          id: item.i,
          href: storyUrl(base, item.s),
          title: item.t || item.s,
          league: item.lg || '',
          chips: [],
          when: ageLabel(item.at),
          source: item.src || ''
        }));
        continue;
      }
      var li = el('li', 'saved-item');
      var link = el('a', 'saved-link', item.t || item.s);
      link.href = storyUrl(base, item.s);
      li.appendChild(link);
      var age = ageLabel(item.at);
      if (age) li.appendChild(el('span', 'saved-when', age));
      // Removal from Saved reuses the card toggle: same handler, same
      // storage, and the masthead count updates with it.
      var remove = el('button', 'bookmark-toggle bookmark-toggle-inline', '');
      remove.type = 'button';
      remove.setAttribute('data-bookmark', '');
      remove.setAttribute('data-story-id', item.i);
      remove.setAttribute('data-story-title', item.t || '');
      remove.setAttribute('aria-pressed', 'true');
      remove.appendChild(el('span', 'bookmark-mark', '\u2713'));
      remove.appendChild(document.createTextNode(' '));
      remove.appendChild(el('span', null, 'Remove'));
      li.appendChild(remove);
      list.appendChild(li);
    }
    if (expired) {
      expired.textContent = result.expired > 0 ? expiredText(result.expired) : '';
      expired.hidden = result.expired === 0;
    }
    setBookmarkStates(doc, state.saved);
    // Issue #638: resolve the story shells for the images after the
    // cards are on the page; the fetches attach their figures as they
    // land (bounded, one request per story, cached for the session).
    if (cards) resolveShells(doc, state, result.items, base);
  }

  function fetchIndex(url, done) {
    if (typeof fetch !== 'function') {
      done(null);
      return;
    }
    fetch(url, { credentials: 'omit' }).then(function (response) {
      if (!response.ok) throw new Error('status ' + response.status);
      return response.json();
    }).then(function (index) {
      done(index && typeof index === 'object' ? index : null);
    }, function () {
      done(null);
    });
  }

  // ---- issue #638: the story shells behind the saved images --------

  function storyCards() {
    return typeof window !== 'undefined' && window.HSStoryCards ? window.HSStoryCards : null;
  }

  // Fetch one story shell and read its story-media figure back into an
  // image projection (plus the caption's source nodes to clone per card),
  // both through assets/js/story-cards.js. Null when the shell carries no
  // eligible figure — the light stubs of issue #624 render none — or when
  // the fetch or the parse fails: the card stays text-only, and the
  // failure is never reported (an image is optional everywhere on the
  // site, docs/image-policy.md).
  function fetchShell(doc, url, done) {
    var cards = storyCards();
    if (!cards || typeof fetch !== 'function' || typeof DOMParser === 'undefined') {
      done(null);
      return;
    }
    fetch(url, { credentials: 'omit' }).then(function (response) {
      if (!response.ok) throw new Error('status ' + response.status);
      return response.text();
    }).then(function (html) {
      var parsed = new DOMParser().parseFromString(html, 'text/html');
      var figure = parsed.querySelector('figure.story-media[data-story-media]');
      var image = cards.mediaFromFigure(figure);
      if (!image) {
        done(null);
        return;
      }
      done({ image: image, figcaption: figure.querySelector('figcaption') || null });
    }, function () {
      done(null);
    });
  }

  // Attach a resolved figure to the cards still in the list for that
  // story (a re-render replaced the nodes; a removed card is simply
  // gone). The caption is cloned per card so repeated references never
  // share one node.
  function attachShell(doc, state, slug) {
    var hit = state.shells[slug];
    var cards = storyCards();
    var list = doc.querySelector('[data-saved-list]');
    if (!hit || !cards || !list) return;
    var ids = state.shellIds[slug] || [];
    var articles = list.querySelectorAll('article[data-story]');
    for (var i = 0; i < articles.length; i++) {
      if (ids.indexOf(articles[i].getAttribute('data-story')) === -1) continue;
      cards.applyMedia(doc, articles[i], hit.image, cards.cloneCaption(doc, hit.figcaption));
    }
  }

  // The work list and the bounded pump (SHELL_CONCURRENCY fetches in
  // flight, one request per slug per page session: the shells cache is
  // the fetch-on-first-use cache the issue asks for).
  function resolveShells(doc, state, items, base) {
    state.items = items || [];
    if (!storyCards() || !doc.querySelector('[data-saved-list]')) return;
    // A slug can name more than one saved story (rare); the cards carry
    // the story ID, so remember which IDs to look for.
    for (var j = 0; j < state.items.length; j++) {
      var item = state.items[j];
      if (!item.s || !item.i) continue;
      var ids = state.shellIds[item.s] || (state.shellIds[item.s] = []);
      if (ids.indexOf(item.i) === -1) ids.push(item.i);
    }
    var pending = pendingShells(items, state.shells);
    for (var i = 0; i < pending.length; i++) {
      var slug = pending[i];
      if (state.shellInflight[slug] || state.shellQueue.indexOf(slug) !== -1) continue;
      state.shellQueue.push(slug);
    }
    pumpShells(doc, state, base);
  }

  function pumpShells(doc, state, base) {
    while (state.shellActive < SHELL_CONCURRENCY && state.shellQueue.length) {
      var slug = state.shellQueue.shift();
      if (Object.prototype.hasOwnProperty.call(state.shells, slug) || state.shellInflight[slug]) continue;
      state.shellInflight[slug] = true;
      state.shellActive += 1;
      (function (s) {
        fetchShell(doc, storyUrl(base, s), function (hit) {
          state.shellActive -= 1;
          delete state.shellInflight[s];
          state.shells[s] = hit;
          attachShell(doc, state, s);
          pumpShells(doc, state, base);
        });
      })(slug);
    }
  }

  function renderHistory(doc, state) {
    var line = doc.querySelector('[data-history-count]');
    if (line) line.textContent = historyText(state.history.length);
    var clear = doc.querySelector('[data-history-clear]');
    if (clear) clear.hidden = state.history.length === 0;
    var status = doc.querySelector('[data-history-status]');
    if (status && status.getAttribute('data-cleared') === 'true') {
      status.textContent = historyClearedText();
    }
  }

  function initSavedPage(doc, state) {
    resetPage(doc, state);
    renderPage(doc, state);
    renderHistory(doc, state);
    var store = prefs();
    if (store && !store.persistent) {
      var note = doc.querySelector('[data-saved-session]');
      if (note) note.hidden = false;
    }
    doc.addEventListener('click', function (event) {
      var clear = event.target && event.target.closest ? event.target.closest('[data-history-clear]') : null;
      if (clear) {
        state.history = [];
        var store2 = prefs();
        if (store2) store2.set('history', serialize([]));
        applyReads(doc, []);
        renderHistory(doc, state);
        var status = doc.querySelector('[data-history-status]');
        if (status) {
          status.setAttribute('data-cleared', 'true');
          status.textContent = historyClearedText();
        }
      }
    });
  }

  // ------------------------------------------------------------------
  // Wiring.
  // ------------------------------------------------------------------

  function initAll(doc) {
    if (!doc || !doc.querySelectorAll) return null;
    var store = prefs();
    if (!store) return null;
    var state = {
      saved: parseStored(store.get('saved'), MAX_SAVED),
      history: parseStored(store.get('history'), MAX_HISTORY),
      // Issue #670 (HS-069): the saved IDs the last /saved/ render could
      // not resolve against the index (the honest-badge subtraction).
      expired: parseStored(store.get('saved-expired'), MAX_SAVED),
      index: null,
      failed: false,
      // Issue #638: the shell cache (slug -> figure data, null when the
      // shell carries no eligible image), the in-flight set, the queue
      // and the last rendered items the late figures attach to.
      shells: {},
      shellInflight: {},
      shellQueue: [],
      shellActive: 0,
      shellIds: {},
      items: []
    };

    // Reading history starts on the story detail page: visiting it is
    // the read. Any headline click (including a direct click through to
    // a publisher) marks its story read too.
    var page = doc.querySelector('[data-story-page]');
    if (page) {
      var pageId = page.getAttribute('data-story-page') || '';
      if (pageId !== '') {
        state.history = addToHistory(state.history, pageId, MAX_HISTORY);
        store.set('history', serialize(state.history));
      }
    }
    doc.addEventListener('click', function (event) {
      var link = event.target && event.target.closest ? event.target.closest('[data-story] a[href]') : null;
      if (!link) return;
      var card = link.closest('[data-story]');
      var id = card ? card.getAttribute('data-story') || '' : '';
      if (id === '') return;
      state.history = addToHistory(state.history, id, MAX_HISTORY);
      store.set('history', serialize(state.history));
      applyReads(doc, state.history);
    });

    // Bookmarks: a toggle is a button, never a link — clicking one must
    // never navigate, wherever it sits (card, rotator, detail, /saved/).
    doc.addEventListener('click', function (event) {
      var button = event.target && event.target.closest ? event.target.closest('button[data-bookmark]') : null;
      if (!button) return;
      event.preventDefault();
      var id = button.getAttribute('data-story-id') || '';
      if (id === '') return;
      var result = toggleId(state.saved, id, MAX_SAVED);
      state.saved = result.ids;
      store.set('saved', serialize(state.saved));
      setBookmarkStates(doc, state.saved);
      updateCount(doc, viewableCount(state.saved, state.expired));
      if (doc.querySelector('[data-saved-page]')) renderPage(doc, state);
    });

    setBookmarkStates(doc, state.saved);
    applyReads(doc, state.history);
    updateCount(doc, viewableCount(state.saved, state.expired));
    if (doc.querySelector('[data-saved-page]')) initSavedPage(doc, state);
    return state;
  }

  return {
    MAX_SAVED: MAX_SAVED,
    MAX_HISTORY: MAX_HISTORY,
    SHELL_CONCURRENCY: SHELL_CONCURRENCY,
    parseStored: parseStored,
    serialize: serialize,
    toggleId: toggleId,
    addToHistory: addToHistory,
    buildSavedList: buildSavedList,
    viewableCount: viewableCount,
    pendingShells: pendingShells,
    storyUrl: storyUrl,
    ageLabel: ageLabel,
    countText: countText,
    emptyText: emptyText,
    loadingText: loadingText,
    errorText: errorText,
    expiredText: expiredText,
    historyText: historyText,
    historyClearedText: historyClearedText,
    sessionText: sessionText,
    bookmarkLabel: bookmarkLabel,
    initAll: initAll
  };
}));