// Story cards for the client-rendered listings (issue #606 / HS-RD-17):
// the /saved/ page and the /following/ feed build their story cards from
// the public index records (search/index.json, following/index.json) with
// this shared builder, so those listings carry the same story-card markup
// contract as the server-rendered home, league and archive cards
// (partials/story-card.html): league labels, team chips, relative time,
// headline, publisher attribution and the hidden bookmark slot.
//
// Progressive enhancement. This script only builds cards; without it
// saved.js and following.js keep their plain-list rendering. Everything
// is built with createElement/textContent — an index headline can never
// inject markup — and the card never reproduces an article body.
//
// Markup contract (mirrors partials/story-card.html):
//   article.story-card[data-story][data-evidence]
//     div.story-body
//       ul.league-labels > li > span.league-label   (when the record
//           carries a league short name; no page URL in the indexes, so
//           the label is plain text)
//       ul.team-chips > li > a.team-chip            (when the record
//           names teams with pages; the chips carry the team page URL)
//       p.story-when                                (the relative-age
//           label the caller computes)
//       header.story-header > h3.story-title > a    (the canonical
//           story page URL the caller resolves)
//       p.story-source-single                       ("From <publisher>",
//           plain text: the indexes carry no publisher URLs)
//       div.story-bookmark[data-story-bookmark]     (hidden until
//           assets/js/saved.js reveals and syncs its toggle; the same
//           button markup as partials/bookmark-toggle.html)
//
// The pure helpers (teamChips) are exported for the Node unit tests.
(function (root, factory) {
  'use strict';
  var api = factory();
  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  }
  if (typeof window !== 'undefined') {
    window.HSStoryCards = api;
  }
}(this, function () {
  'use strict';

  // Resolve story team slugs (the record's "ts") against the index
  // "teams" array into chip records. Teams the index does not know (no
  // page) are skipped, exactly like partials/team-chips.html. The chip
  // label is the abbreviation when there is one; issue #313's rule
  // carries over: when two chips would read the same short label, both
  // show the full team name instead, so a cross-league story stays
  // readable. Output: [{ label, title, url }] (url "" when the record
  // carries no page URL).
  function teamChips(slugs, teams) {
    var bySlug = {};
    var list = teams || [];
    for (var i = 0; i < list.length; i++) {
      var t = list[i];
      if (t && typeof t.s === 'string' && t.s !== '' && !bySlug[t.s]) bySlug[t.s] = t;
    }
    var chips = [];
    var counts = {};
    var seen = {};
    for (i = 0; i < (slugs || []).length; i++) {
      var slug = slugs[i];
      var team = bySlug[slug];
      if (!team || seen[slug]) continue;
      seen[slug] = true;
      var name = typeof team.n === 'string' ? team.n : '';
      var short = typeof team.a === 'string' && team.a !== '' ? team.a : name;
      if (short === '' && name === '') continue;
      counts[short] = (counts[short] || 0) + 1;
      chips.push({ slug: slug, short: short, title: name, url: typeof team.u === 'string' ? team.u : '' });
    }
    var out = [];
    for (i = 0; i < chips.length; i++) {
      out.push({
        label: counts[chips[i].short] > 1 ? chips[i].title : chips[i].short,
        title: chips[i].title,
        url: chips[i].url
      });
    }
    return out;
  }

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text != null) node.textContent = text;
    return node;
  }

  // Build one story card from the model. Input:
  //   id       the stable story ID ("" omits data-story and the slot)
  //   href     the canonical story page URL ("" renders plain text)
  //   title    the headline
  //   league   the league short name ("" renders no label)
  //   chips    team chip records from teamChips()
  //   when     the relative-age label ("" renders no time)
  //   source   the publisher name ("" renders no attribution)
  function buildCard(doc, model) {
    var m = model || {};
    var article = el('article', 'story-card');
    article.setAttribute('data-evidence', 'unknown');
    if (m.id) article.setAttribute('data-story', m.id);
    var body = el('div', 'story-body');

    if (m.league) {
      var labels = el('ul', 'league-labels');
      labels.setAttribute('aria-label', 'Leagues');
      var labelItem = el('li');
      labelItem.appendChild(el('span', 'league-label', m.league));
      labels.appendChild(labelItem);
      var overline = el('div', 'story-overline');
      overline.appendChild(labels);
      body.appendChild(overline);
    }

    var chips = m.chips || [];
    if (chips.length) {
      var chipList = el('ul', 'team-chips');
      chipList.setAttribute('aria-label', 'Teams');
      for (var i = 0; i < chips.length; i++) {
        var chipItem = el('li');
        var chip = chips[i];
        if (chip.url) {
          var chipLink = el('a', 'team-chip', chip.label);
          chipLink.href = chip.url;
          chipLink.title = chip.title;
          chipItem.appendChild(chipLink);
        } else {
          var chipText = el('span', 'team-chip', chip.label);
          chipText.title = chip.title;
          chipItem.appendChild(chipText);
        }
        chipList.appendChild(chipItem);
      }
      body.appendChild(chipList);
    }

    if (m.when) body.appendChild(el('p', 'story-when', m.when));

    var header = el('header', 'story-header');
    var title = el('h3', 'story-title');
    if (m.href) {
      var link = el('a', null, m.title);
      link.href = m.href;
      title.appendChild(link);
    } else {
      title.textContent = m.title || '';
    }
    header.appendChild(title);
    body.appendChild(header);

    if (m.source) body.appendChild(el('p', 'story-source-single', 'From ' + m.source));

    // The bookmark slot: hidden until saved.js reveals it, the same
    // button markup as partials/bookmark-toggle.html, so the toggle
    // sync (aria-pressed, mark, label) is the one the rest of the site
    // uses. No stable ID, no slot.
    if (m.id) {
      var slot = el('div', 'story-bookmark');
      slot.setAttribute('data-story-bookmark', '');
      slot.hidden = true;
      var button = el('button', 'bookmark-toggle');
      button.type = 'button';
      button.setAttribute('data-bookmark', '');
      button.setAttribute('data-story-id', m.id);
      button.setAttribute('data-story-title', m.title || '');
      button.setAttribute('aria-pressed', 'false');
      button.hidden = true;
      button.appendChild(el('span', 'bookmark-mark', '+')).setAttribute('data-bookmark-mark', '');
      button.lastChild.setAttribute('aria-hidden', 'true');
      button.appendChild(document.createTextNode(' '));
      var markLabel = el('span', null, 'Save');
      markLabel.setAttribute('data-bookmark-label', '');
      button.appendChild(markLabel);
      slot.appendChild(button);
      body.appendChild(slot);
    }

    article.appendChild(body);
    return article;
  }

  return {
    teamChips: teamChips,
    buildCard: buildCard
  };
}));