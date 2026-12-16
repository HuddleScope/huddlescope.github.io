// Global search dialog (issue #565 / HS-RD-08): teams and recent
// headlines in one box, opened from the masthead's Search control and
// the Cmd/Ctrl+K shortcut on any page.
//
// Progressive enhancement. Without this script the Search control is a
// plain link to the story archive (which carries its own headline
// search), the team and story directories are the full experience, and
// nothing here is required for the site to work.
//
// The dialog reads the same precomputed public index as the archive
// search (/search/index.json, built at publication time from the same
// snapshot the pages come from) and fetches it on FIRST USE only —
// opening the dialog with an empty query costs nothing, a query
// triggers the fetch once and later queries reuse it. The index is
// public data (story titles/slugs/months/league/source and team
// names/abbreviations/aliases/league/URL): never article bodies, never
// credentials or publisher-internal state.
//
// Markup contract (web/layouts/partials/search-dialog.html):
//   [data-search-dialog]            the hidden dialog; data-search-index
//                                   the index URL, data-stories-base the
//                                   story pages' base path
//   [data-search-input]             the query input
//   [data-search-status]            the status line (role="status")
//   [data-search-results]           the results container
//   [data-search-close]             the close button
//   [data-search-backdrop]          the backdrop (click closes)
//   a[data-search-open]             the masthead's Search control; the
//                                   click is intercepted while the
//                                   dialog script is present
//
// Keyboard: Cmd/Ctrl+K opens; ArrowDown/ArrowUp move through the results
// (aria-activedescendant), Enter follows the active one, Escape closes
// and returns focus to the control that opened the dialog. Results are
// built with createElement/textContent, so a headline (any feed text)
// can never inject markup. No dependencies, no tracking. The pure
// helpers are exported for the Node unit tests.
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

  // At most this many teams and this many stories are rendered.
  var LIMIT_TEAMS = 8;
  var LIMIT_STORIES = 12;
  // Keystrokes wait this long before a query runs (ms).
  var DEBOUNCE_MS = 120;

  var MARKS = /[\u0300-\u036f]/g;
  var QUOTES = /['\u2018\u2019\u02bb\u02bc`\u00b4]/g;
  var SPACES = /\s+/g;

  // The same normalization as site-search.js and team-directory.js: case,
  // accents and quote styles never matter for a match.
  function normalize(value) {
    return String(value == null ? '' : value)
      .normalize('NFKD')
      .replace(MARKS, '')
      .replace(QUOTES, "'")
      .toLowerCase()
      .replace(SPACES, ' ')
      .trim();
  }

  // Rank of a text against a normalized query:
  //   0 prefix or exact, 1 a word starts with the query, 2 contains it,
  //   -1 no match.
  function rank(text, query) {
    if (!query) return -1;
    if (text.indexOf(query) === 0) return 0;
    var words = text.split(' ');
    for (var i = 0; i < words.length; i += 1) {
      if (words[i] && words[i].indexOf(query) === 0) return 1;
    }
    if (text.indexOf(query) > -1) return 2;
    return -1;
  }

  // The searchable texts of a team entry: name, abbreviation and the
  // conf/teams/ aliases (index field al, a list).
  function teamTexts(team) {
    var texts = [];
    if (team.n) texts.push(String(team.n));
    if (team.a) texts.push(String(team.a));
    if (team.al && team.al.length) {
      for (var i = 0; i < team.al.length; i += 1) {
        if (team.al[i]) texts.push(String(team.al[i]));
      }
    }
    return texts;
  }

  // Match the index's teams against a query. The best rank wins; ties
  // keep the index order (name), so the result is deterministic.
  function searchTeams(teams, query, limit) {
    var q = normalize(query);
    var found = [];
    if (!q) return [];
    var max = limit == null ? LIMIT_TEAMS : limit;
    var list = teams || [];
    for (var i = 0; i < list.length; i += 1) {
      var team = list[i] || {};
      var texts = teamTexts(team);
      var best = -1;
      for (var j = 0; j < texts.length; j += 1) {
        var r = rank(normalize(texts[j]), q);
        if (r > -1 && (best === -1 || r < best)) best = r;
      }
      if (best > -1) found.push({ team: team, rank: best, order: i });
    }
    found.sort(function (a, b) {
      if (a.rank !== b.rank) return a.rank - b.rank;
      return a.order - b.order;
    });
    return found.slice(0, max).map(function (hit) { return hit.team; });
  }

  // Match the index's stories against a query (title only). The index is
  // ordered newest first, so ties keep the newest story first.
  function searchStories(entries, query, limit) {
    var q = normalize(query);
    var found = [];
    if (!q) return [];
    var max = limit == null ? LIMIT_STORIES : limit;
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
    return found.slice(0, max).map(function (hit) { return hit.entry; });
  }

  // "just now" / "35m ago" / "4h ago" / "3d ago" for an RFC3339
  // timestamp against `now` (ms). Invalid or missing timestamps (and
  // timestamps in the future beyond a minute of clock skew) yield "" so
  // no chip is rendered — never a negative or absurd age.
  function ageLabel(at, now) {
    if (!at) return '';
    var then = Date.parse(at);
    if (isNaN(then)) return '';
    var when = now == null ? Date.now() : now;
    var seconds = Math.floor((when - then) / 1000);
    if (seconds < -60) return '';
    if (seconds < 0) return 'just now';
    if (seconds < 60) return 'just now';
    var minutes = Math.floor(seconds / 60);
    if (minutes < 60) return minutes + 'm ago';
    var hours = Math.floor(minutes / 60);
    if (hours < 24) return hours + 'h ago';
    var days = Math.floor(hours / 24);
    return days + 'd ago';
  }

  // Status-line texts (kept pure so the tests pin the wording).
  function loadingText() {
    return 'Loading the search index\u2026';
  }

  function searchingText() {
    return 'Searching\u2026';
  }

  function matchesText(teamCount, storyCount) {
    var total = teamCount + storyCount;
    if (total === 1) return '1 match';
    return total + ' matches';
  }

  function noMatchesText(query) {
    return 'No matches for \u201c' + query + '\u201d.';
  }

  function errorText() {
    return 'Search is unavailable right now.';
  }

  // Build one result group: a heading plus its links. Everything is
  // created with createElement/textContent — feed text can never inject
  // markup. `items` are {text, href, meta} shaped by the caller.
  function renderGroup(doc, container, heading, items) {
    var section = doc.createElement('div');
    section.className = 'search-dialog-group';
    var title = doc.createElement('p');
    title.className = 'search-dialog-group-heading';
    title.textContent = heading;
    section.appendChild(title);
    var list = doc.createElement('ul');
    list.className = 'search-dialog-list';
    for (var i = 0; i < items.length; i += 1) {
      var item = items[i];
      var li = doc.createElement('li');
      var link = doc.createElement('a');
      link.className = 'search-dialog-result';
      link.href = item.href;
      link.id = 'search-dialog-result-' + (container.__nextId = (container.__nextId || 0) + 1);
      var name = doc.createElement('span');
      name.className = 'search-dialog-result-name';
      name.textContent = item.text;
      link.appendChild(name);
      if (item.meta) {
        var meta = doc.createElement('span');
        meta.className = 'search-dialog-result-meta';
        meta.textContent = item.meta;
        link.appendChild(meta);
      }
      li.appendChild(link);
      list.appendChild(li);
    }
    section.appendChild(list);
    container.appendChild(section);
    return list;
  }

  // Shape the search results of an index into the group model (pure, so
  // the tests pin it): [{heading, items: [{text, href, meta}]}]. The
  // story links are storiesBase + slug + "/"; team links carry their
  // canonical URL from the index. The meta chip shows the league, then
  // the source and the age of a story, and the league of a team.
  function shapeResults(index, query, now) {
    var groups = [];
    var teams = searchTeams(index.teams, query);
    if (teams.length) {
      groups.push({
        heading: 'Teams',
        items: teams.map(function (team) {
          return { text: String(team.n == null ? '' : team.n), href: String(team.u == null ? '' : team.u), meta: team.l ? String(team.l) : '' };
        })
      });
    }
    var stories = searchStories(index.entries, query);
    if (stories.length) {
      var base = index.storiesBase || '/stories/';
      groups.push({
        heading: 'Recent headlines',
        items: stories.map(function (story) {
          var chips = [];
          if (story.lg) chips.push(String(story.lg));
          if (story.src) chips.push(String(story.src));
          var age = ageLabel(story.at, now);
          if (age) chips.push(age);
          return {
            text: String(story.t == null ? '' : story.t),
            href: base + encodeURIComponent(String(story.s == null ? '' : story.s)) + '/',
            meta: chips.join(' \u00b7 ')
          };
        })
      });
    }
    return groups;
  }

  function init(dialog) {
    var doc = dialog.ownerDocument;
    var input = dialog.querySelector('[data-search-input]');
    var status = dialog.querySelector('[data-search-status]');
    var results = dialog.querySelector('[data-search-results]');
    var closeBtn = dialog.querySelector('[data-search-close]');
    var backdrop = dialog.querySelector('[data-search-backdrop]');
    var url = dialog.getAttribute('data-search-index');
    if (!input || !status || !results || !url) return;

    var cache = null; // promise of the parsed index, fetched on first use
    var token = 0; // the latest query wins when queries overlap
    var timer = null;
    var opener = null; // the element that opened the dialog (focus return)
    var activeIndex = -1; // the highlighted result (aria-activedescendant)
    var loaded = false;

    function links() {
      return Array.prototype.slice.call(results.querySelectorAll('a.search-dialog-result'));
    }

    function setActive(next) {
      var list = links();
      activeIndex = next;
      for (var i = 0; i < list.length; i += 1) {
        if (i === activeIndex) {
          list[i].setAttribute('aria-current', 'true');
          input.setAttribute('aria-activedescendant', list[i].id);
        } else {
          list[i].removeAttribute('aria-current');
        }
      }
      if (activeIndex < 0) input.removeAttribute('aria-activedescendant');
      if (activeIndex > -1 && list[activeIndex]) list[activeIndex].scrollIntoView({ block: 'nearest' });
    }

    function clearResults() {
      while (results.firstChild) results.removeChild(results.firstChild);
      activeIndex = -1;
      input.removeAttribute('aria-activedescendant');
    }

    function load() {
      if (!cache) {
        if (status.textContent !== loadingText()) status.textContent = loadingText();
        cache = fetch(url, { credentials: 'same-origin' })
          .then(function (response) {
            if (!response.ok) throw new Error('search index ' + response.status);
            return response.json();
          })
          .then(function (data) {
            if (!data || !data.entries || !data.teams) throw new Error('search index shape');
            data.storiesBase = dialog.getAttribute('data-stories-base') || '/stories/';
            loaded = true;
            return data;
          })
          .catch(function () {
            // Do not cache a failure: the next query retries.
            cache = null;
            return null;
          });
      }
      return cache;
    }

    function run() {
      var query = input.value;
      var q = normalize(query);
      var mine = (token += 1);
      if (!q) {
        clearResults();
        status.textContent = loaded ? '' : loadingText();
        return;
      }
      status.textContent = loaded ? searchingText() : loadingText();
      load().then(function (data) {
        if (mine !== token) return; // a newer query has taken over
        clearResults();
        if (!data) {
          status.textContent = errorText();
          return;
        }
        var groups = shapeResults(data, q, Date.now());
        var teamCount = 0;
        var storyCount = 0;
        groups.forEach(function (group) {
          renderGroup(doc, results, group.heading, group.items);
          if (group.heading === 'Teams') teamCount = group.items.length;
          else storyCount = group.items.length;
        });
        status.textContent = teamCount + storyCount === 0
          ? noMatchesText(query.trim())
          : matchesText(teamCount, storyCount);
      });
    }

    function open() {
      if (!dialog.hidden) return;
      opener = doc.activeElement;
      dialog.hidden = false;
      doc.documentElement.classList.add('search-dialog-open');
      input.value = '';
      clearResults();
      status.textContent = '';
      input.focus();
    }

    function close() {
      if (dialog.hidden) return;
      dialog.hidden = true;
      doc.documentElement.classList.remove('search-dialog-open');
      clearResults();
      status.textContent = '';
      if (opener && typeof opener.focus === 'function') opener.focus();
      opener = null;
    }

    input.addEventListener('input', function () {
      if (timer) clearTimeout(timer);
      timer = setTimeout(run, DEBOUNCE_MS);
    });
    input.addEventListener('keydown', function (event) {
      var list = links();
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        if (!list.length) return;
        event.preventDefault();
        var delta = event.key === 'ArrowDown' ? 1 : -1;
        var next = activeIndex + delta;
        if (next < 0) next = list.length - 1;
        if (next >= list.length) next = 0;
        setActive(next);
        return;
      }
      if (event.key === 'Enter' && list.length) {
        event.preventDefault();
        var target = list[activeIndex < 0 ? 0 : activeIndex];
        if (target) target.click();
      }
    });

    dialog.addEventListener('keydown', function (event) {
      if (event.key === 'Escape') {
        event.preventDefault();
        close();
        return;
      }
      if (event.key !== 'Tab') return;
      // Keep the focus inside the dialog while it is open.
      var focusable = Array.prototype.slice.call(
        dialog.querySelectorAll('input, button, a[href]')
      ).filter(function (el) { return !el.disabled && el.offsetParent !== null; });
      if (!focusable.length) return;
      var first = focusable[0];
      var last = focusable[focusable.length - 1];
      if (event.shiftKey && doc.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && doc.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    });

    if (closeBtn) closeBtn.addEventListener('click', close);
    if (backdrop) backdrop.addEventListener('click', close);

    return { open: open, close: close, run: run };
  }

  function initAll(doc) {
    var dialog = doc.querySelector('[data-search-dialog]');
    if (!dialog) return null;
    var controller = init(dialog);
    if (!controller) return null;

    // The masthead's Search control opens the dialog instead of navigating
    // away; without this script the same link goes to the story archive.
    Array.prototype.forEach.call(doc.querySelectorAll('a[data-search-open]'), function (link) {
      link.addEventListener('click', function (event) {
        event.preventDefault();
        controller.open();
      });
    });

    // Cmd/Ctrl+K opens the search from anywhere on the site.
    doc.addEventListener('keydown', function (event) {
      if ((event.metaKey || event.ctrlKey) && String(event.key).toLowerCase() === 'k') {
        event.preventDefault();
        controller.open();
      }
    });

    return controller;
  }

  return {
    LIMIT_TEAMS: LIMIT_TEAMS,
    LIMIT_STORIES: LIMIT_STORIES,
    DEBOUNCE_MS: DEBOUNCE_MS,
    normalize: normalize,
    rank: rank,
    teamTexts: teamTexts,
    searchTeams: searchTeams,
    searchStories: searchStories,
    ageLabel: ageLabel,
    loadingText: loadingText,
    searchingText: searchingText,
    matchesText: matchesText,
    noMatchesText: noMatchesText,
    errorText: errorText,
    shapeResults: shapeResults,
    renderGroup: renderGroup,
    initAll: initAll
  };
}));