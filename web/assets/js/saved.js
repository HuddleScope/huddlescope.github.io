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
  //   items    the saved stories still in the index, newest first
  //            (undated last, slug breaks ties)
  //   expired  saved IDs the index no longer knows (dropped from recent
  //            coverage): the page reports the count instead of dropping
  //            them silently
  function buildSavedList(ids, index) {
    var entries = (index && index.entries) || [];
    var byId = {};
    for (var i = 0; i < entries.length; i++) {
      var e = entries[i];
      if (e && typeof e.i === 'string' && e.i !== '' && !byId[e.i]) byId[e.i] = e;
    }
    var items = [];
    var expired = 0;
    for (i = 0; i < (ids || []).length; i++) {
      var hit = byId[ids[i]];
      if (hit) {
        // src rides along for the card's publisher attribution
        // (issue #606); the plain-list fallback ignores it.
        items.push({ i: ids[i], s: hit.s || '', t: hit.t || '', at: hit.at || '', lg: hit.lg || '', src: hit.src || '' });
      } else {
        expired += 1;
      }
    }
    items.sort(function (a, b) {
      if (!a.at) return b.at ? 1 : 0;
      if (!b.at) return -1;
      return a.at < b.at ? 1 : a.at > b.at ? -1 : (a.s || '') < (b.s || '') ? -1 : 1;
    });
    return { items: items, expired: expired };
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
  function expiredText(count) {
    return count === 1
      ? 'One saved story is no longer in recent coverage.'
      : count + ' saved stories are no longer in recent coverage.';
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
      index: null,
      failed: false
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
      updateCount(doc, state.saved.length);
      if (doc.querySelector('[data-saved-page]')) renderPage(doc, state);
    });

    setBookmarkStates(doc, state.saved);
    applyReads(doc, state.history);
    updateCount(doc, state.saved.length);
    if (doc.querySelector('[data-saved-page]')) initSavedPage(doc, state);
    return state;
  }

  return {
    MAX_SAVED: MAX_SAVED,
    MAX_HISTORY: MAX_HISTORY,
    parseStored: parseStored,
    serialize: serialize,
    toggleId: toggleId,
    addToHistory: addToHistory,
    buildSavedList: buildSavedList,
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