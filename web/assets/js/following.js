// Following and My teams (issue #566 / HS-RD-09): follow/unfollow teams
// with a labeled star and merge their recent stories into one feed —
// the sidebar's My teams panel and the /following/ page.
//
// Progressive enhancement. The stars are rendered hidden and this script
// reveals them; without it nothing here exists and every team page, the
// team directory and the story archive are the full experience. The
// /following/ page renders its empty state server-side, so the no-JS
// path reads "You are not following any teams yet" with a link to the
// team directory — the one state a fresh browser is always in.
//
// The followed teams are STABLE IDs (team slugs, the same strings the
// snapshot and the conf/teams/ registry use) stored on the device
// through the shared preference helper (assets/js/prefs.js, scope
// "following"): no account, no server writes, nothing leaves the
// browser. The feed merges recent stories across the followed teams from
// a bounded public index (/following/index.json, built at publication
// time from the same snapshot the pages come from), fetched on FIRST
// USE only and only on the page that needs it — the sidebar panel needs
// no fetch at all. Story IDs deduplicate the merge (a story about two
// followed teams appears once) and the league filter narrows the result.
//
// Markup contract:
//   button[data-follow-star]        the star; data-team-slug the stable
//                                   ID, data-team-name the label. Rendered
//                                   hidden until this script reveals it.
//   [data-my-teams-panel]           the reserved sidebar panel (home);
//                                   revealed while at least one team is
//                                   followed
//   [data-following-page]           the /following/ page;
//                                   data-following-index the index URL,
//                                   data-stories-base the story pages'
//                                   baseURL-aware base path (#605)
//   [data-my-teams-panel]           the sidebar panel; data-teams-base
//                                   and data-following-base the
//                                   baseURL-aware section paths (#605)
//   [data-following-status]         the status line (role="status")
//   [data-following-feed]           the merged feed list (the card grid
//                                  when assets/js/story-cards.js loads
//                                  with it, issue #606)
//   [data-following-controls]       the league filter + clear row
//   [data-following-league]         the league filter select
//   [data-following-clear]          the clear-preferences button
//
// Results are built with createElement/textContent, so headline text
// (any feed text) can never inject markup. No dependencies, no tracking.
// The pure helpers are exported for the Node unit tests.
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (typeof document !== 'undefined') {
    // Wait for DOMContentLoaded so the first render happens after every
    // deferred script of the page has run: issue #606 pages load the
    // story-card builder after this script, and an index fetch started
    // mid-parse could otherwise resolve before that script executes
    // (rendered the plain-list fallback by accident). "complete" only
    // happens for late execution (e.g. an injected script), which
    // initializes right away.
    if (document.readyState === 'complete') {
      api.initAll(document);
    } else {
      document.addEventListener('DOMContentLoaded', function () { api.initAll(document); });
    }
  }
}(this, function () {
  'use strict';

  // The stored list is bounded: more than MAX_FOLLOWED entries is a
  // hand-edited value, and the feed would only drop the overflow anyway.
  var MAX_FOLLOWED = 50;

  // ------------------------------------------------------------------
  // Pure helpers (the unit tests pin these).
  // ------------------------------------------------------------------

  // The stored preference is a JSON array of team slugs. Anything else
  // (empty storage, hand edits, another build) reads as an empty list:
  // the user starts fresh rather than crashing or following "undefined".
  function parseStored(raw) {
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
    for (var i = 0; i < parsed.length && ids.length < MAX_FOLLOWED; i++) {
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

  // The star toggle: returns the new list and whether the team ends up
  // followed. A team already followed is removed (unfollow).
  function toggleId(ids, slug) {
    var next = [];
    var following = false;
    var found = false;
    for (var i = 0; i < (ids || []).length; i++) {
      if (ids[i] === slug) {
        found = true;
      } else {
        next.push(ids[i]);
      }
    }
    if (!found && next.length < MAX_FOLLOWED) {
      next.push(slug);
      following = true;
    }
    return { ids: next, following: following };
  }

  // Merge the index into one feed. Input: the parsed /following/index.json
  // ({stories:[{i,s,t,at,lg,ts}], teams:[{s,n,l}]}) plus the followed
  // slugs and a league filter ("All" or a league short name). Output:
  //   items         the merged stories, newest first (undated last),
  //                 deduplicated by story ID, narrowed by the filter
  //   teams         the followed teams still in the index, by name
  //   removed       followed IDs the index no longer knows (removed
  //                 or disabled teams): the feed cannot show their
  //                 stories, and the page says so instead of pretending
  function mergeStories(index, ids, league) {
    var stories = (index && index.stories) || [];
    var teams = (index && index.teams) || [];
    var followed = {};
    var known = {};
    var teamMeta = {};
    var items = [];
    var seenStory = {};
    var outTeams = [];
    var removed = [];
    var i;

    for (i = 0; i < teams.length; i++) {
      if (teams[i] && typeof teams[i].s === 'string') {
        known[teams[i].s] = true;
        teamMeta[teams[i].s] = teams[i];
      }
    }
    for (i = 0; i < (ids || []).length; i++) {
      if (known[ids[i]]) {
        followed[ids[i]] = true;
        outTeams.push(teamMeta[ids[i]]);
      } else {
        removed.push(ids[i]);
      }
    }
    outTeams.sort(function (a, b) {
      return (a.n || '') < (b.n || '') ? -1 : (a.n || '') > (b.n || '') ? 1 : 0;
    });

    var want = league || 'All';
    for (i = 0; i < stories.length; i++) {
      var story = stories[i];
      if (!story || typeof story.i !== 'string' || seenStory[story.i]) continue;
      var hits = false;
      var teamIds = story.ts || [];
      for (var j = 0; j < teamIds.length; j++) {
        if (followed[teamIds[j]]) {
          hits = true;
          break;
        }
      }
      if (!hits) continue;
      if (want !== 'All' && story.lg !== want) continue;
      seenStory[story.i] = true;
      // ts rides along for the card's team chips (issue #606); the
      // plain-list fallback ignores it. The compact image projection
      // (issue #636) rides along only when the story carries one, so the
      // text-only entries stay as small as they were.
      var item = { i: story.i, s: story.s, t: story.t, at: story.at || '', lg: story.lg || '', ts: story.ts || [] };
      if (story.im) item.im = story.im;
      items.push(item);
    }
    items.sort(function (a, b) {
      if (!a.at) return b.at ? 1 : 0;
      if (!b.at) return -1;
      return a.at < b.at ? 1 : a.at > b.at ? -1 : (a.s || '') < (b.s || '') ? -1 : 1;
    });
    return { items: items, teams: outTeams, removed: removed };
  }

  // The league options the merged stories actually carry, for the filter.
  function leagueOptions(items) {
    var leagues = [];
    var seen = {};
    for (var i = 0; i < (items || []).length; i++) {
      var lg = items[i].lg;
      if (lg && !seen[lg]) {
        seen[lg] = true;
        leagues.push(lg);
      }
    }
    leagues.sort();
    return leagues;
  }

  // Base-path-aware URLs (issue #605 / HS-RD-16): every link the script
  // builds resolves the same on any page it runs on, so the feed on
  // /following/ never links to /following/stories/... (a 404) and the
  // home sidebar never depends on where it is rendered. A missing or
  // empty base falls back to the site-root path. The slug is
  // percent-encoded and story URLs always end in "/" (the pages are
  // directories).
  function storyUrl(base, slug) {
    var prefix = base == null || base === '' ? '/stories/' : String(base);
    return prefix + encodeURIComponent(slug || '') + '/';
  }

  // A section index path ("/teams/", "/following/") from its layout-
  // provided base, with the site-root fallback when absent.
  function sectionUrl(base, fallback) {
    return base == null || base === '' ? fallback : String(base);
  }

  // Relative age for the feed's time chips ("2h ago"); blank when the
  // date is missing, invalid or from a badly skewed clock.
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

  // Status-line texts (kept pure so the tests pin the wording).
  function loadingText() {
    return 'Loading your feed\u2026';
  }
  function emptyText() {
    return 'You are not following any teams yet.';
  }
  function errorText() {
    return 'The feed could not be loaded. Check the connection and try again.';
  }
  function removedText(count) {
    return count === 1
      ? 'One followed team no longer publishes coverage here.'
      : count + ' followed teams no longer publish coverage here.';
  }
  function sessionText() {
    return 'This browser cannot save preferences, so your teams last for this session only.';
  }
  function starLabel(following, name) {
    return (following ? 'Following ' : 'Follow ') + name;
  }

  // ------------------------------------------------------------------
  // Storage (the only place HSPrefs is touched for this feature).
  // ------------------------------------------------------------------

  function prefs() {
    return typeof window !== 'undefined' && window.HSPrefs ? window.HSPrefs : null;
  }

  function readIds() {
    var store = prefs();
    return parseStored(store ? store.get('following') : null);
  }

  function writeIds(ids) {
    var store = prefs();
    if (store) store.set('following', serialize(ids));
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

  // Reveal and label every star, then mark the followed ones.
  function setStarStates(doc, ids) {
    var stars = doc.querySelectorAll('button[data-follow-star]');
    for (var i = 0; i < stars.length; i++) {
      var star = stars[i];
      var slug = star.getAttribute('data-team-slug') || '';
      var name = star.getAttribute('data-team-name') || 'this team';
      var following = ids.indexOf(slug) !== -1;
      star.hidden = false;
      star.setAttribute('aria-pressed', following ? 'true' : 'false');
      star.setAttribute('aria-label', starLabel(following, name));
      var label = star.querySelector('[data-follow-star-label]');
      if (label) label.textContent = following ? 'Following' : 'Follow';
    }
  }

  // The reserved sidebar panel (home): shown while at least one team is
  // followed. No fetch — the panel links out; the feed page does the work.
  function renderPanel(doc, ids) {
    var panel = doc.querySelector('[data-my-teams-panel]');
    if (!panel) return;
    var body = panel.querySelector('[data-my-teams-body]');
    if (ids.length === 0) {
      panel.hidden = true;
      if (body) body.textContent = '';
      return;
    }
    panel.hidden = false;
    if (!body) {
      body = el('div', 'my-teams-body');
      body.setAttribute('data-my-teams-body', '');
      var summary = el('p', 'my-teams-summary', 'You follow ' + ids.length + (ids.length === 1 ? ' team.' : ' teams.'));
      var links = el('p', 'my-teams-links');
      var manage = el('a', 'my-teams-link', 'Manage');
      // Section bases come from the panel's own attributes, so the
      // links stay canonical wherever the panel renders (issue #605).
      manage.href = sectionUrl(panel.getAttribute('data-teams-base'), '/teams/');
      var feed = el('a', 'my-teams-link', 'View my feed');
      feed.href = sectionUrl(panel.getAttribute('data-following-base'), '/following/');
      links.appendChild(manage);
      links.appendChild(document.createTextNode(' \u00b7 '));
      links.appendChild(feed);
      var clear = el('button', 'my-teams-clear', 'Clear');
      clear.type = 'button';
      clear.setAttribute('data-following-clear', '');
      links.appendChild(document.createTextNode(' \u00b7 '));
      links.appendChild(clear);
      body.appendChild(summary);
      body.appendChild(links);
      var store = prefs();
      if (store && !store.persistent) {
        body.appendChild(el('p', 'my-teams-session', sessionText()));
      }
      panel.appendChild(body);
    } else {
      var summaryNode = body.querySelector('.my-teams-summary');
      if (summaryNode) {
        summaryNode.textContent = 'You follow ' + ids.length + (ids.length === 1 ? ' team.' : ' teams.');
      }
    }
  }

  // Shared clear handler (the panel and the feed page both carry one).
  function clearAll(doc, state) {
    state.ids = [];
    writeIds([]);
    setStarStates(doc, []);
    renderPanel(doc, []);
    if (state.page) resetPage(doc, state);
  }

  // ---- the /following/ page ----------------------------------------

  function resetPage(doc, state) {
    state.index = null;
    state.failed = false;
    var feed = doc.querySelector('[data-following-feed]');
    var status = doc.querySelector('[data-following-status]');
    var controls = doc.querySelector('[data-following-controls]');
    var empty = doc.querySelector('[data-following-empty]');
    if (feed) feed.textContent = '';
    if (status) status.textContent = '';
    if (controls) controls.hidden = true;
    if (empty) empty.hidden = false;
  }

  function renderFeed(doc, state) {
    var feed = doc.querySelector('[data-following-feed]');
    var status = doc.querySelector('[data-following-status]');
    var controls = doc.querySelector('[data-following-controls]');
    var empty = doc.querySelector('[data-following-empty]');
    var now = Date.now();

    if (state.ids.length === 0) {
      resetPage(doc, state);
      return;
    }
    if (empty) empty.hidden = true;
    if (!feed) return;

    if (state.index === null && !state.failed) {
      if (status) status.textContent = loadingText();
      return; // fetchPending renders again when the index lands
    }

    feed.textContent = '';
    if (state.failed) {
      if (status) status.textContent = errorText();
      return;
    }

    var merged = mergeStories(state.index, state.ids, state.league);
    var pageEl = doc.querySelector('[data-following-page]');
    var storiesBase = pageEl ? pageEl.getAttribute('data-stories-base') : null;
    // Issue #606 (HS-RD-17): story cards with team chips resolved from
    // the index's own teams array; the plain list stays as the
    // no-builder fallback.
    var cards = typeof window !== 'undefined' && window.HSStoryCards ? window.HSStoryCards : null;
    var list = cards ? null : el('ul', 'following-list');
    for (var i = 0; i < merged.items.length; i++) {
      var item = merged.items[i];
      if (cards) {
        feed.appendChild(cards.buildCard(doc, {
          id: item.i || '',
          href: item.s ? storyUrl(storiesBase, item.s) : '',
          title: item.t || '',
          league: item.lg || '',
          chips: cards.teamChips(item.ts, state.index.teams),
          when: ageLabel(item.at, now),
          source: '',
          // Issue #636 (HS-042): the compact image projection; the card
          // renders the home-listing thumbnail only when storyMedia()
          // finds an image the policy allows, text only otherwise.
          image: item.im || null
        }));
        continue;
      }
      var li = el('li', 'following-item');
      var link = el('a', 'following-link', item.t);
      link.href = storyUrl(storiesBase, item.s);
      li.appendChild(link);
      var meta = [];
      if (item.lg) meta.push(item.lg);
      var age = ageLabel(item.at, now);
      if (age) meta.push(age);
      if (meta.length) li.appendChild(el('span', 'following-meta', meta.join(' \u00b7 ')));
      list.appendChild(li);
    }
    if (list) feed.appendChild(list);

    if (status) {
      var notes = [];
      if (merged.items.length === 0) {
        notes.push('No recent stories from the teams you follow.');
      }
      if (merged.removed.length) notes.push(removedText(merged.removed.length));
      var store = prefs();
      if (store && !store.persistent) notes.push(sessionText());
      status.textContent = notes.join(' ');
    }

    // The controls row stays available while teams are followed (it
    // carries the clear button); the league filter inside it appears only
    // once the feed has stories in more than one league.
    if (controls) {
      controls.hidden = false;
      var filter = doc.querySelector('[data-following-league-filter]');
      var leagues = leagueOptions(mergeStories(state.index, state.ids, 'All').items);
      var select = doc.querySelector('[data-following-league]');
      if (select && filter && leagues.length > 1) {
        if (select.options.length !== leagues.length + 1) {
          select.textContent = '';
          var all = el('option', null, 'All leagues');
          all.value = 'All';
          select.appendChild(all);
          for (var j = 0; j < leagues.length; j++) {
            var option = el('option', null, leagues[j]);
            option.value = leagues[j];
            select.appendChild(option);
          }
          select.value = state.league || 'All';
        }
        filter.hidden = false;
      } else if (filter) {
        filter.hidden = true;
      }
    }
  }

  function fetchIndex(doc, state) {
    var page = doc.querySelector('[data-following-page]');
    var url = page ? page.getAttribute('data-following-index') : '';
    if (!url) {
      state.failed = true;
      renderFeed(doc, state);
      return;
    }
    fetch(url, { credentials: 'omit' })
      .then(function (response) {
        if (!response.ok) throw new Error('index ' + response.status);
        return response.json();
      })
      .then(function (index) {
        if (state.token !== fetchIndex.current) return; // a newer query won
        state.index = index;
        state.failed = false;
        renderFeed(doc, state);
      })
      .catch(function () {
        if (state.token !== fetchIndex.current) return;
        state.failed = true;
        renderFeed(doc, state);
      });
  }
  fetchIndex.current = 0;

  function initPage(doc, state) {
    var page = doc.querySelector('[data-following-page]');
    if (!page) return;
    state.page = true;

    var clear = page.querySelector('[data-following-clear]');
    if (clear) {
      clear.addEventListener('click', function () {
        clearAll(doc, state);
      });
    }
    // A failed fetch retries when the status line is activated (Enter or
    // Space while it is focused) — the error state stays useful.
    var status = page.querySelector('[data-following-status]');
    if (status) {
      status.addEventListener('click', function () {
        if (!state.failed) return;
        state.failed = false;
        show();
      });
    }
    var select = page.querySelector('[data-following-league]');
    if (select) {
      select.addEventListener('change', function () {
        state.league = select.value || 'All';
        renderFeed(doc, state);
      });
    }

    function show() {
      renderPanel(doc, state.ids);
      setStarStates(doc, state.ids);
      if (state.ids.length === 0) {
        resetPage(doc, state);
        return;
      }
      if (state.index === null && !state.failed) {
        fetchIndex.current += 1;
        state.token = fetchIndex.current;
        fetchIndex(doc, state);
      }
      renderFeed(doc, state);
    }
    state.show = show;
    show();
  }

  function initAll(doc) {
    var state = { ids: readIds(), league: 'All', index: null, failed: false, page: false };

    doc.addEventListener('click', function (event) {
      var star = event.target && event.target.closest ? event.target.closest('button[data-follow-star]') : null;
      if (star) {
        var slug = star.getAttribute('data-team-slug') || '';
        if (slug === '') return;
        var result = toggleId(state.ids, slug);
        state.ids = result.ids;
        writeIds(state.ids);
        setStarStates(doc, state.ids);
        renderPanel(doc, state.ids);
        if (state.page) {
          if (state.ids.length === 0) {
            resetPage(doc, state);
          } else if (state.index === null && !state.failed) {
            // First star pressed on the feed page: fetch once.
            fetchIndex.current += 1;
            state.token = fetchIndex.current;
            state.league = 'All';
            fetchIndex(doc, state);
          }
        }
        return;
      }
      var clear = event.target && event.target.closest ? event.target.closest('[data-following-clear]') : null;
      if (clear) clearAll(doc, state);
    });

    setStarStates(doc, state.ids);
    renderPanel(doc, state.ids);
    initPage(doc, state);
    return state;
  }

  return {
    MAX_FOLLOWED: MAX_FOLLOWED,
    parseStored: parseStored,
    serialize: serialize,
    toggleId: toggleId,
    mergeStories: mergeStories,
    leagueOptions: leagueOptions,
    storyUrl: storyUrl,
    sectionUrl: sectionUrl,
    ageLabel: ageLabel,
    loadingText: loadingText,
    emptyText: emptyText,
    errorText: errorText,
    removedText: removedText,
    sessionText: sessionText,
    starLabel: starLabel,
    initAll: initAll
  };
}));