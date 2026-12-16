// Team directory search and filters (issue #406 / UX-05).
//
// Progressive enhancement for the rendered team directories (/teams/,
// /<league>/teams/). Every team stays in the HTML and links to its page
// without this script; the controls (form[data-team-filter]) are rendered
// hidden and only shown once it runs. Nothing is fetched: the search index
// is read from the rendered entries, and filtering only toggles `hidden`.
//
// Markup contract (web/layouts/partials/league/team-filter.html,
// team-list.html and team-groups.html):
//   [data-team-directory]   the directory the form filters
//   [data-team]             one team entry; data-terms "name|abbr|alias"
//                           (the conf/teams/ aliases since issue #564),
//                           data-league (league ID) and data-conference
//                           ("<league>/<conference>", scoped by league, so
//                           conferences sharing an ID across subdivisions
//                           never mix)
//   [data-team-group]       a subdivision, conference or division block,
//                           hidden while filtering when none of its teams
//                           match
//   select[data-team-filter-league]      options carry data-leagues
//                                        (space-separated league IDs)
//   select[data-team-filter-conference]  options carry data-league
//   [data-team-filter-count], [data-team-filter-empty]
//
// No dependencies, no tracking. The pure helpers are exported for the
// Node unit tests (tests/js/team-directory.test.mjs).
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

  // Characters that join a word rather than separate it: "St. John's",
  // "Hawaiʻi", "Texas A&M" ("A&M" also reads "am").
  var JOINERS = /['‘’ʻʼ`´.&]/g;
  var SEPARATORS = /[^\p{L}\p{N}]+/gu;
  var MARKS = /\p{M}/gu;

  // words folds case and accents, drops joiners and collapses everything
  // else that is not a letter or digit into single spaces.
  function words(value) {
    return String(value == null ? '' : value)
      .normalize('NFKD')
      .replace(MARKS, '')
      .toLowerCase()
      .replace(JOINERS, '')
      .replace(SEPARATORS, ' ')
      .trim();
  }

  // buildIndex returns the searchable forms of a team's terms (name,
  // abbreviation, aliases): the words of each, also with "&" read as
  // "and" ("William & Mary"), and the same without spaces, so "texasam"
  // or "texas am" both find "Texas A&M". Terms are separated by "|" so a
  // match never spans two of them.
  function buildIndex(terms) {
    var forms = [];
    (terms || []).forEach(function (term) {
      if (term == null || term === '') return;
      [words(term), words(String(term).replace(/&/g, ' and '))].forEach(function (form) {
        if (form && forms.indexOf(form) === -1) forms.push(form);
      });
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

  // matches combines the search with the league and conference filters.
  // state: { query: parseQuery(...), leagues: [league IDs] or null (any),
  // conference: "<league>/<conference>" or "" (any) }.
  function matches(entry, state) {
    if (state.leagues && state.leagues.indexOf(entry.league) === -1) return false;
    if (state.conference && entry.conference !== state.conference) return false;
    return matchesQuery(entry.index, state.query);
  }

  function isActive(state) {
    return !!(state.query.tokens.length || state.leagues || state.conference);
  }

  function attr(el, name) {
    var value = el.getAttribute(name);
    return value == null ? '' : value;
  }

  function plural(n, one, many) {
    return n + ' ' + (n === 1 ? one : many);
  }

  function init(form) {
    var scope = form.closest('[data-team-directory]');
    if (!scope || form.getAttribute('data-team-filter-ready') === 'true') return;
    var search = form.querySelector('[data-team-filter-search]');
    var league = form.querySelector('[data-team-filter-league]');
    var conference = form.querySelector('[data-team-filter-conference]');
    var count = form.querySelector('[data-team-filter-count]');
    var empty = scope.querySelector('[data-team-filter-empty]');

    var entries = Array.prototype.map.call(scope.querySelectorAll('[data-team]'), function (el) {
      return {
        el: el,
        league: attr(el, 'data-league'),
        conference: attr(el, 'data-conference'),
        index: buildIndex(attr(el, 'data-terms').split('|'))
      };
    });
    var groups = Array.prototype.map.call(scope.querySelectorAll('[data-team-group]'), function (el) {
      return { el: el, hidden: el.hidden };
    });
    var jumps = Array.prototype.filter.call(scope.querySelectorAll('.subdivision-nav a[href^="#"]'), function (a) {
      return a.parentElement && document.getElementById(a.getAttribute('href').slice(1));
    });
    // The conference options of every league, kept to rebuild the list
    // for the selected league (dependent options).
    var conferenceOptions = conference ? Array.prototype.slice.call(conference.children) : [];

    function selectedLeagues() {
      if (!league || !league.value) return null;
      var option = league.options[league.selectedIndex];
      return attr(option, 'data-leagues').split(' ').filter(Boolean);
    }

    function rebuildConferences(leagues) {
      if (!conference) return;
      var current = conference.value;
      var keep = function (el) { return !leagues || leagues.indexOf(attr(el, 'data-league')) !== -1; };
      while (conference.firstChild) conference.removeChild(conference.firstChild);
      var available = 0;
      conferenceOptions.forEach(function (el) {
        if (!el.hasAttribute('data-league')) {
          conference.appendChild(el); // "All conferences"
        } else if (keep(el)) {
          conference.appendChild(el);
          available += el.tagName === 'OPTGROUP' ? el.children.length : 1;
        }
      });
      var stillThere = Array.prototype.some.call(conference.options, function (o) { return o.value === current; });
      conference.value = stillThere ? current : '';
      conference.disabled = available === 0;
    }

    function apply() {
      var state = {
        query: parseQuery(search ? search.value : ''),
        leagues: selectedLeagues(),
        conference: conference && !conference.disabled ? conference.value : ''
      };
      var active = isActive(state);
      var shown = 0;
      // Issue #564 (keyboard traversal): a filter can hide the entry a
      // keyboard user is standing on, and the browser then drops focus to
      // <body>. Remember it here so apply() can return focus to the search
      // input once the entry is hidden.
      var doc = scope.ownerDocument;
      var focused = doc && doc.activeElement;
      var focusedEntry = focused && focused.closest ? focused.closest('[data-team]') : null;
      entries.forEach(function (entry) {
        var visible = !active || matches(entry, state);
        entry.el.hidden = !visible;
        if (visible) shown++;
      });
      groups.forEach(function (group) {
        group.el.hidden = active ? !group.el.querySelector('[data-team]:not([hidden])') : group.hidden;
      });
      jumps.forEach(function (a) {
        var target = document.getElementById(a.getAttribute('href').slice(1));
        a.parentElement.hidden = active && !!target && target.hidden;
      });
      if (focusedEntry && focusedEntry.hidden && search) {
        search.focus();
      }
      if (count) {
        count.textContent = active
          ? 'Showing ' + shown + ' of ' + plural(entries.length, 'team', 'teams')
          : plural(entries.length, 'team', 'teams');
      }
      if (empty) empty.hidden = !(active && shown === 0);
    }

    form.addEventListener('submit', function (event) { event.preventDefault(); });
    if (search) search.addEventListener('input', apply);
    if (league) {
      league.addEventListener('change', function () {
        rebuildConferences(selectedLeagues());
        apply();
      });
    }
    if (conference) conference.addEventListener('change', apply);
    // Reset restores the default control values after the event; rebuild
    // and refilter once they are in place, so every team shows again.
    form.addEventListener('reset', function () {
      setTimeout(function () {
        rebuildConferences(null);
        if (conference) conference.value = '';
        apply();
      }, 0);
    });

    form.setAttribute('data-team-filter-ready', 'true');
    form.hidden = false;
    rebuildConferences(selectedLeagues());
    apply();
  }

  function initAll(doc) {
    Array.prototype.forEach.call(doc.querySelectorAll('form[data-team-filter]'), init);
  }

  return {
    words: words,
    buildIndex: buildIndex,
    parseQuery: parseQuery,
    matchesQuery: matchesQuery,
    matches: matches,
    isActive: isActive,
    initAll: initAll
  };
}));
