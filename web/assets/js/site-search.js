// Client-side search of the story archive (issue #33 / HS-033).
//
// Progressive enhancement for /stories/. The paginated archive (and
// /stories/undated/) and the topic pages are the complete, no-JavaScript
// experience; this script only adds a headline search on top. The form
// (form[data-site-search]) is rendered hidden and revealed by a one-line
// inline script right after it (so the reveal never shifts the story cards,
// CLS); without this script — or without JavaScript — the form stays hidden.
//
// The search reads a precomputed, public index (data-search-index, built at
// publication time from the storyPages projection): story titles, slugs and
// months only. Nothing is fetched from the database, no credential is ever
// involved, and matching happens in the browser: a query matches when its
// normalized text occurs in a story title, prefix and word-start matches
// rank first, and at most LIMIT results are shown (newest stories first —
// the index order). Results are built with createElement/textContent, so a
// headline can never inject markup.
//
// Markup contract (web/layouts/partials/site-search.html):
//   form[data-site-search]          the form; data-search-index the index
//                                   URL, data-stories-base the story pages'
//                                   base path (links are base + slug + "/")
//   input[type="search"]            the query input inside the form
//   [data-site-search-status]       the status line (role="status")
//   [data-site-search-results]      the results list (ul)
//
// No dependencies, no tracking. The pure helpers are exported for the
// Node unit tests (tests/js/site-search.test.mjs).
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (typeof document !== 'undefined') {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', function () { api.initAll(document); });
    } else {
      api.initAll(document);
    }
  }
}(this, function () {
  'use strict';

  // At most this many results are rendered, newest first (the index order).
  var LIMIT = 20;
  // Keystrokes wait this long before a query runs (ms).
  var DEBOUNCE_MS = 120;

  var MONTHS = [
    'January', 'February', 'March', 'April', 'May', 'June',
    'July', 'August', 'September', 'October', 'November', 'December',
  ];

  // The same normalization idea as the publisher directory
  // (source-directory.js): case, accents and quote styles never matter,
  // but search keeps it to a substring match (no word splitting of the
  // query), so "law" still finds "Lawrence".
  var MARKS = /\p{M}/gu;
  var QUOTES = /['‘’ʻʼ`´]/g;
  var SPACES = /\s+/g;

  function normalize(value) {
    return String(value == null ? '' : value)
      .normalize('NFKD')
      .replace(MARKS, '')
      .replace(QUOTES, "'")
      .toLowerCase()
      .replace(SPACES, ' ')
      .trim();
  }

  // "2026-12" -> "December 2026"; anything else is returned as-is.
  function monthLabel(month) {
    var text = String(month == null ? '' : month);
    var match = /^(\d{4})-(\d{2})$/.exec(text);
    if (!match) return text;
    var index = parseInt(match[2], 10) - 1;
    if (index < 0 || index > 11) return text;
    return MONTHS[index] + ' ' + match[1];
  }

  // Rank of a normalized title against a normalized query:
  //   0 prefix or exact, 1 a word starts with the query, 2 contains it,
  //   -1 no match.
  function rank(title, query) {
    if (!query) return -1;
    if (title.indexOf(query) === 0) return 0;
    var words = title.split(' ');
    for (var i = 0; i < words.length; i += 1) {
      if (words[i] && words[i].indexOf(query) === 0) return 1;
    }
    if (title.indexOf(query) > -1) return 2;
    return -1;
  }

  // The matching entries of an index, best rank first; the index order
  // (newest first) breaks ties, so the result is deterministic. `entries`
  // carry the index fields t (title), s (slug), m (month).
  function search(entries, query, limit) {
    var q = normalize(query);
    var found = [];
    if (!q) return { matches: [], shown: 0, total: 0 };
    var max = limit == null ? LIMIT : limit;
    var list = entries || [];
    for (var i = 0; i < list.length; i += 1) {
      var entry = list[i] || {};
      var r = rank(normalize(entry.t), q);
      if (r > -1) found.push({ entry: entry, rank: r, order: i });
    }
    found.sort(function (a, b) {
      if (a.rank !== b.rank) return a.rank - b.rank;
      return a.order - b.order;
    });
    var shown = found.slice(0, max);
    return { matches: shown, shown: shown.length, total: found.length };
  }

  // Status-line texts (kept pure so the tests pin the wording).
  function searchingText() {
    return 'Searching\u2026';
  }

  function matchesText(result, query, index) {
    var text = result.total === 1
      ? '1 match for \u201c' + query + '\u201d'
      : result.total + ' matches for \u201c' + query + '\u201d';
    if (result.shown < result.total) text += ' \u2014 showing the first ' + result.shown;
    if (index && index.count > 0 && index.maxEntries > 0 && index.count >= index.maxEntries) {
      text += ' \u00b7 searching the ' + index.count + ' most recent stories';
    }
    return text;
  }

  function noMatchesText(query) {
    return 'No matches for \u201c' + query + '\u201d.';
  }

  function errorText() {
    return 'Search is unavailable right now. Every story is listed in the archive below.';
  }

  // Build the result list with createElement/textContent only: a headline
  // can never inject markup. `base` is the story pages' base path (the
  // site's baseURL-aware "/stories/"), so a result link never depends on
  // the page the form sits on.
  function renderResults(doc, list, result, base) {
    if (!list) return;
    while (list.firstChild) list.removeChild(list.firstChild);
    var prefix = base == null ? '/stories/' : String(base);
    var matches = result.matches || [];
    for (var i = 0; i < matches.length; i += 1) {
      var entry = matches[i].entry || {};
      var item = doc.createElement('li');
      item.className = 'site-search-result';
      var link = doc.createElement('a');
      link.className = 'site-search-result-link';
      link.href = prefix + encodeURIComponent(String(entry.s == null ? '' : entry.s)) + '/';
      link.textContent = String(entry.t == null ? '' : entry.t);
      item.appendChild(link);
      // Undated stories carry no month (m ""): no month chip, just the link.
      // The month itself is display data only since the date archive was
      // retired (issue #637).
      var monthText = monthLabel(entry.m);
      if (monthText) {
        var month = doc.createElement('span');
        month.className = 'site-search-result-month';
        month.textContent = monthText;
        item.appendChild(month);
      }
      list.appendChild(item);
    }
  }

  function init(form) {
    var doc = form.ownerDocument;
    var input = form.querySelector('input[type="search"]');
    var status = form.querySelector('[data-site-search-status]');
    var list = form.querySelector('[data-site-search-results]');
    var url = form.getAttribute('data-search-index');
    var base = form.getAttribute('data-stories-base') || '/stories/';
    if (!input || !status || !list || !url) return;

    var cache = null; // promise of the parsed index, fetched on first query
    var token = 0; // the latest query wins when fetches overlap
    var timer = null;

    function load() {
      if (!cache) {
        cache = fetch(url, { credentials: 'same-origin' })
          .then(function (response) {
            if (!response.ok) throw new Error('search index ' + response.status);
            return response.json();
          })
          .then(function (data) {
            return data && data.entries ? data : null;
          })
          .catch(function () {
            // Do not cache a failure: the next query retries.
            cache = null;
            return null;
          });
      }
      return cache;
    }

    function clear() {
      renderResults(doc, list, { matches: [] }, base);
    }

    function run() {
      var query = input.value;
      var q = normalize(query);
      var mine = (token += 1);
      if (!q) {
        clear();
        if (status) status.textContent = '';
        return;
      }
      if (status) status.textContent = searchingText();
      load().then(function (data) {
        if (mine !== token) return; // a newer query has taken over
        if (!data) {
          clear();
          if (status) status.textContent = errorText();
          return;
        }
        var result = search(data.entries, q, LIMIT);
        renderResults(doc, list, result, base);
        if (status) {
          status.textContent = result.total === 0
            ? noMatchesText(query.trim())
            : matchesText(result, query.trim(), data);
        }
      });
    }

    input.addEventListener('input', function () {
      if (timer) clearTimeout(timer);
      timer = setTimeout(run, DEBOUNCE_MS);
    });
    form.addEventListener('submit', function (event) {
      event.preventDefault();
      if (timer) clearTimeout(timer);
      run();
    });
  }

  function initAll(doc) {
    var forms = doc.querySelectorAll('form[data-site-search]');
    Array.prototype.forEach.call(forms, init);
  }

  return {
    LIMIT: LIMIT,
    DEBOUNCE_MS: DEBOUNCE_MS,
    normalize: normalize,
    monthLabel: monthLabel,
    rank: rank,
    search: search,
    searchingText: searchingText,
    matchesText: matchesText,
    noMatchesText: noMatchesText,
    errorText: errorText,
    renderResults: renderResults,
    initAll: initAll
  };
}));