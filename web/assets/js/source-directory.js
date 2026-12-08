// Publisher directory search and filters (issue #409 / UX-08).
//
// Progressive enhancement for /sources/. Every publisher card and every one
// of its feeds stays in the HTML, with its RSS link, without this script;
// the controls (form[data-source-filter]) are rendered hidden and only shown
// once it runs. Nothing is fetched: the search index is read from the
// rendered entries, and filtering only toggles `hidden` (and opens the feed
// lists of matching publishers).
//
// Markup contract (web/layouts/sources/list.html, partials/source.html and
// partials/source-feed.html):
//   [data-source-directory]   the directory the form filters
//   [data-source-publisher]   one publisher card; data-terms "name"
//   [data-source-feed]        one feed inside its card; data-terms
//                             "name|id", data-leagues (space-separated
//                             league IDs: a mixed feed lists each),
//                             data-enabled ("true"/"false"), data-status
//                             (healthy, no_updates, failed, not_checked,
//                             disabled)
//   details[data-source-more] a publisher's collapsed feed list
//   select[data-source-filter-league]  options carry data-leagues (a parent
//                                      league lists its child leagues)
//   select[data-source-filter-status]  "", "enabled", "paused" or a status
//   [data-source-filter-count], [data-source-filter-empty]
//
// No dependencies, no tracking. The pure helpers are exported for the
// Node unit tests (tests/js/source-directory.test.mjs).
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

  // The same normalization as the team directory (team-directory.js):
  // case, accents and joining punctuation never matter ("Yahoo! Sports",
  // "CBSSports.com", "Montréal").
  var JOINERS = /['‘’ʻʼ`´.&!]/g;
  var SEPARATORS = /[^\p{L}\p{N}]+/gu;
  var MARKS = /\p{M}/gu;

  function words(value) {
    return String(value == null ? '' : value)
      .normalize('NFKD')
      .replace(MARKS, '')
      .toLowerCase()
      .replace(JOINERS, '')
      .replace(SEPARATORS, ' ')
      .trim();
  }

  // buildIndex returns the searchable forms of a feed's terms (its
  // publisher's name, its own name and ID): the words of each and the same
  // without spaces, so "cbssports" finds "CBS Sports". Terms are separated
  // by "|" so a compact match never spans two of them.
  function buildIndex(terms) {
    var forms = [];
    (terms || []).forEach(function (term) {
      var form = words(term);
      if (form && forms.indexOf(form) === -1) forms.push(form);
    });
    return {
      words: '|' + forms.join('|') + '|',
      compact: '|' + forms.map(function (form) { return form.replace(/ /g, ''); }).join('|') + '|'
    };
  }

  function parseQuery(value) {
    var w = words(value);
    return { tokens: w ? w.split(' ') : [], compact: w.replace(/ /g, '') };
  }

  // matchesQuery: an empty query matches everything; otherwise the whole
  // query without spaces is part of one term, or every query word is.
  function matchesQuery(index, query) {
    if (!query.tokens.length) return true;
    if (index.compact.indexOf(query.compact) !== -1) return true;
    return query.tokens.every(function (token) { return index.words.indexOf(token) !== -1; });
  }

  // matchesStatus: "" any feed, "enabled" / "paused" the configured state,
  // anything else one health status.
  function matchesStatus(feed, status) {
    if (!status) return true;
    if (status === 'enabled') return feed.enabled;
    if (status === 'paused') return !feed.enabled;
    return feed.status === status;
  }

  // matchesLeagues: a feed matches when any of its leagues is selected, so
  // a mixed feed is found under every league it covers and a parent league
  // (its child leagues selected) finds the feeds of each child.
  function matchesLeagues(feed, leagues) {
    if (!leagues) return true;
    return feed.leagues.some(function (id) { return leagues.indexOf(id) !== -1; });
  }

  // matches combines the search with the league and status filters.
  // state: { query: parseQuery(...), leagues: [league IDs] or null (any),
  // status: "" (any) | "enabled" | "paused" | a health status }.
  function matches(feed, state) {
    return matchesLeagues(feed, state.leagues) && matchesStatus(feed, state.status) &&
      matchesQuery(feed.index, state.query);
  }

  function isActive(state) {
    return !!(state.query.tokens.length || state.leagues || state.status);
  }

  function plural(n, one, many) {
    return n + ' ' + (n === 1 ? one : many);
  }

  // summary is the count line: totals, or what the filters leave of them.
  function summary(shown, total, active) {
    if (!active) return plural(total.publishers, 'publisher', 'publishers') + ' · ' + plural(total.feeds, 'feed', 'feeds');
    return 'Showing ' + shown.publishers + ' of ' + plural(total.publishers, 'publisher', 'publishers') +
      ' · ' + shown.feeds + ' of ' + plural(total.feeds, 'feed', 'feeds');
  }

  function attr(el, name) {
    var value = el.getAttribute(name);
    return value == null ? '' : value;
  }

  // openTarget opens the collapsed feed list holding the element a
  // #source-<feed> link points at, so a stable feed anchor always lands on
  // a visible feed.
  function openTarget(doc) {
    var id = (doc.location && doc.location.hash || '').slice(1);
    if (!id) return;
    var target = doc.getElementById(decodeURIComponent(id));
    var details = target && target.closest('details[data-source-more]');
    if (details && !details.open) {
      details.open = true;
      target.scrollIntoView();
    }
  }

  function init(form) {
    var scope = form.closest('[data-source-directory]');
    if (!scope || form.getAttribute('data-source-filter-ready') === 'true') return;
    var search = form.querySelector('[data-source-filter-search]');
    var league = form.querySelector('[data-source-filter-league]');
    var status = form.querySelector('[data-source-filter-status]');
    var count = form.querySelector('[data-source-filter-count]');
    var empty = scope.querySelector('[data-source-filter-empty]');

    var feedTotal = 0;
    var publishers = Array.prototype.map.call(scope.querySelectorAll('[data-source-publisher]'), function (el) {
      var name = attr(el, 'data-terms');
      var details = el.querySelector('details[data-source-more]');
      var feeds = Array.prototype.map.call(el.querySelectorAll('[data-source-feed]'), function (feedEl) {
        return {
          el: feedEl,
          leagues: attr(feedEl, 'data-leagues').split(' ').filter(Boolean),
          enabled: attr(feedEl, 'data-enabled') === 'true',
          status: attr(feedEl, 'data-status'),
          index: buildIndex([name].concat(attr(feedEl, 'data-terms').split('|')))
        };
      });
      feedTotal += feeds.length;
      return { el: el, feeds: feeds, details: details, open: details ? details.open : false };
    });
    var total = { publishers: publishers.length, feeds: feedTotal };

    function apply() {
      var leagueOption = league && league.value ? league.options[league.selectedIndex] : null;
      var state = {
        query: parseQuery(search ? search.value : ''),
        leagues: leagueOption ? attr(leagueOption, 'data-leagues').split(' ').filter(Boolean) : null,
        status: status ? status.value : ''
      };
      var active = isActive(state);
      var shown = { publishers: 0, feeds: 0 };
      publishers.forEach(function (pub) {
        var visible = 0;
        pub.feeds.forEach(function (feed) {
          var match = !active || matches(feed, state);
          feed.el.hidden = !match;
          if (match) visible++;
        });
        pub.el.hidden = visible === 0;
        // While filtering, a publisher's matching feeds are shown, not
        // folded away; clearing the filters restores the collapsed list.
        if (pub.details) pub.details.open = active ? visible > 0 : pub.open;
        if (visible) shown.publishers++;
        shown.feeds += visible;
      });
      if (count) count.textContent = summary(shown, total, active);
      if (empty) empty.hidden = !(active && shown.publishers === 0);
    }

    form.addEventListener('submit', function (event) { event.preventDefault(); });
    if (search) search.addEventListener('input', apply);
    if (league) league.addEventListener('change', apply);
    if (status) status.addEventListener('change', apply);
    // Reset restores the default control values after the event; refilter
    // once they are in place, so every publisher shows again.
    form.addEventListener('reset', function () { setTimeout(apply, 0); });

    form.setAttribute('data-source-filter-ready', 'true');
    form.hidden = false;
    apply();
  }

  function initAll(doc) {
    Array.prototype.forEach.call(doc.querySelectorAll('form[data-source-filter]'), init);
    openTarget(doc);
    if (doc.defaultView) {
      doc.defaultView.addEventListener('hashchange', function () { openTarget(doc); });
    }
  }

  return {
    words: words,
    buildIndex: buildIndex,
    parseQuery: parseQuery,
    matchesQuery: matchesQuery,
    matchesStatus: matchesStatus,
    matchesLeagues: matchesLeagues,
    matches: matches,
    isActive: isActive,
    summary: summary,
    initAll: initAll
  };
}));
