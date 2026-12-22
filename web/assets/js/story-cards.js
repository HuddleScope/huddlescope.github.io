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
//     figure.story-media.story-media-thumb           (issue #636 / HS-042:
//         when the record carries an eligible image projection ("im"),
//         the thumbnail the server-rendered cards get from
//         partials/story-media.html — the card then carries
//         data-has-media; without an eligible image the card stays
//         text only and reserves no space)
//
// The pure helpers (teamChips, storyMedia) are exported for the Node unit
// tests.
//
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

  function str(value) {
    return typeof value === 'string' ? value.trim() : '';
  }

  function positiveInt(value) {
    return typeof value === 'number' && value > 0 ? Math.floor(value) : 0;
  }

  // The thumb-role sizes of partials/story-media.html: card thumbnails are
  // 6-8rem wide.
  var THUMB_SIZES = '(min-width: 40rem) 8rem, 6rem';

  // Resolve the compact image projection (the record's "im", built by
  // web/layouts/following/list.followingindex.json under the rules of
  // docs/image-policy.md) into a renderable thumbnail record, the same
  // choice partials/story-media.html makes for the thumb role: a local
  // image starts from its smallest variant and srcset carries every
  // variant; a remote image is the publisher's own https url. Returns
  // null when the policy forbids showing the image (absent or unknown
  // delivery, local without usable variants, non-https remote url) —
  // never a placeholder. Pure: no DOM.
  function storyMedia(image) {
    var img = image;
    if (!img || typeof img !== 'object') return null;
    var media = {
      attribution: str(img.a),
      credit: str(img.c),
      source: str(img.sn),
      articleUrl: str(img.au),
      crop: img.cr === true,
      src: '',
      srcset: '',
      sizes: THUMB_SIZES,
      width: 0,
      height: 0
    };
    if (img.d === 'local') {
      var variants = img.v;
      if (!Array.isArray(variants) || !variants.length) return null;
      var parts = [];
      for (var i = 0; i < variants.length; i++) {
        var v = variants[i];
        var path = str(v && v.p);
        var w = positiveInt(v && v.w);
        if (path === '' || w === 0) continue;
        parts.push(path + ' ' + w + 'w');
        if (media.src === '') {
          media.src = path;
          media.width = w;
          media.height = positiveInt(v.h);
        }
      }
      if (media.src === '') return null;
      media.srcset = parts.join(', ');
    } else if (img.d === 'remote') {
      var url = str(img.u);
      if (url.indexOf('https://') !== 0) return null;
      media.src = url;
      media.width = positiveInt(img.w);
      media.height = positiveInt(img.h);
    } else {
      return null;
    }
    return media;
  }

  // Build the thumbnail <figure> (issue #636), mirroring the thumb-role
  // markup of partials/story-media.html: lazy-loaded img with empty alt
  // (the photo illustrates the adjacent headline and is never described),
  // srcset/sizes and width/height for layout-space reservation, the linked
  // photo kept out of the tab order (tabindex="-1", aria-hidden) because
  // it repeats the headline link, and the credit figcaption linking to
  // the article the image belongs to. Everything is createElement/
  // textContent — an index field can never inject markup.
  function buildMedia(doc, media, href, title) {
    var figure = el('figure', 'story-media story-media-thumb' + (media.crop ? ' story-media-crop' : ''));
    figure.setAttribute('data-story-media', '');
    var inner = figure;
    if (href) {
      var link = el('a', 'story-media-link');
      link.href = href;
      link.tabIndex = -1;
      link.setAttribute('aria-hidden', 'true');
      if (title) link.setAttribute('aria-label', title);
      figure.appendChild(link);
      inner = link;
    }
    var img = doc.createElement('img');
    img.src = media.src;
    if (media.srcset) {
      img.srcset = media.srcset;
      img.sizes = media.sizes;
    }
    if (media.width > 0 && media.height > 0) {
      img.width = media.width;
      img.height = media.height;
    }
    img.alt = '';
    img.decoding = 'async';
    img.loading = 'lazy';
    inner.appendChild(img);

    var attribution = media.attribution;
    var credit = media.credit;
    var source = media.source;
    var article = media.articleUrl;
    if (attribution === '' && credit === '' && source === '') return figure;
    var links = article.indexOf('https://') === 0;
    var named = source !== '' && attribution.indexOf(source) !== -1;
    var caption = el('figcaption', 'story-media-credit');
    var addLink = function (text) {
      var a = el('a', null, text);
      a.href = article;
      a.rel = 'noopener nofollow';
      a.appendChild(el('span', 'visually-hidden', ' (image source article)'));
      caption.appendChild(a);
    };
    if (attribution !== '') {
      if (links && named) addLink(attribution);
      else caption.appendChild(el('span', null, attribution));
    }
    if (credit !== '' && attribution.indexOf(credit) === -1) caption.appendChild(el('span', null, credit));
    if (source !== '' && !named) {
      if (links) addLink(source);
      else caption.appendChild(el('span', null, source));
    }
    figure.appendChild(caption);
    return figure;
  }

  // Build one story card from the model. Input:
  //   id       the stable story ID ("" omits data-story and the slot)
  //   href     the canonical story page URL ("" renders plain text)
  //   title    the headline
  //   league   the league short name ("" renders no label)
  //   chips    team chip records from teamChips()
  //   when     the relative-age label ("" renders no time)
  //   source   the publisher name ("" renders no attribution)
  //   image    the compact image projection ("im") from the index
  //            (issue #636); the card renders the thumbnail only when
  //            storyMedia() finds an image the policy allows
  function buildCard(doc, model) {
    var m = model || {};
    var article = el('article', 'story-card');
    article.setAttribute('data-evidence', 'unknown');
    if (m.id) article.setAttribute('data-story', m.id);
    var body = el('div', 'story-body');

    // Issue #636 (HS-042): the photograph sits at the top of the body,
    // exactly where the server-rendered compact cards place it
    // (partials/story-card.html). Stories without an eligible image keep
    // the text-only card with no reserved space, so image availability
    // never changes the feed order.
    var media = m.image ? storyMedia(m.image) : null;
    if (media) {
      article.setAttribute('data-has-media', '');
      body.appendChild(buildMedia(doc, media, m.href, m.title));
    }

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
    storyMedia: storyMedia,
    buildCard: buildCard
  };
}));