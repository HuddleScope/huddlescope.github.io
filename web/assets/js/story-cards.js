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
// Issue #638 (HS-044) adds the /saved/ page to this contract. The saved
// listing resolves its IDs against the shared search index, which carries
// no image data on purpose (it is fetched by the search dialog on every
// page), so the saved page resolves each story's own shell page
// (/stories/<slug>/) and reads the already-rendered story-media figure
// from it: mediaFromFigure() turns that figure back into an "im"-shaped
// projection (the shell only renders figures the policy allows, so the
// figure itself is the eligibility decision) and cloneCaption() clones
// the credit figcaption's validated nodes for byte-faithful attribution.
// A shell without a figure (a light stub, issue #624) or a failed fetch
// keeps the text-only card.
//
// The pure helpers (teamChips, storyMedia, parseSrcset, mediaFromFigure)
// are exported for the Node unit tests.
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

  // Parse an HTML srcset attribute into [{ p, w }] records (path and
  // width descriptor), keeping only the "<url> <n>w" entries the server
  // emits. Pure: no DOM.
  function parseSrcset(srcset) {
    var out = [];
    var parts = String(srcset == null ? '' : srcset).split(',');
    for (var i = 0; i < parts.length; i++) {
      var tokens = parts[i].trim().split(/\s+/);
      if (tokens.length < 2 || tokens[0] === '') continue;
      var m = /^(\d+)w$/.exec(tokens[1]);
      if (!m) continue;
      var w = parseInt(m[1], 10);
      if (w > 0) out.push({ p: tokens[0], w: w });
    }
    return out;
  }

  // Read an already-rendered story-media figure (the /saved/ page fetches
  // the story's own shell, issue #638) back into an "im"-shaped image
  // projection: an https src is the remote delivery (the pixel sizes ride
  // the img attributes), a site-relative src is local and the srcset
  // carries the variants (the shell keeps them smallest first, so storyMedia() picks
  // the same thumbnail the card would). The story-media-crop class maps
  // back to the projection's crop flag. Returns null when the figure
  // carries no usable image — never a placeholder. Duck-typed on the DOM
  // interface, so the Node unit tests can pin it with a stub.
  function mediaFromFigure(figure) {
    if (!figure || typeof figure.querySelector !== 'function') return null;
    var img = figure.querySelector('img');
    if (!img || typeof img.getAttribute !== 'function') return null;
    var src = str(img.getAttribute('src'));
    var w = parseInt(img.getAttribute('width') || '', 10);
    var h = parseInt(img.getAttribute('height') || '', 10);
    var proj = null;
    if (src.indexOf('https://') === 0) {
      proj = { d: 'remote', u: src };
      if (w > 0) proj.w = w;
      if (h > 0) proj.h = h;
    } else if (src.charAt(0) === '/') {
      var variants = parseSrcset(img.getAttribute('srcset'));
      var found = false;
      for (var i = 0; i < variants.length; i++) {
        if (variants[i].p === src) found = true;
      }
      if (!found) variants.unshift({ p: src, w: w > 0 ? w : 0 });
      // The heights ride along, derived from the figure's own
      // width/height attributes, so the thumbnail reserves the same
      // aspect-ratio space the shell renders (storyMedia reads the
      // first variant's h).
      if (w > 0 && h > 0) {
        for (var j = 0; j < variants.length; j++) {
          variants[j].h = Math.round(variants[j].w * h / w);
        }
      }
      proj = { d: 'local', v: variants };
    }
    if (proj && figure.classList && figure.classList.contains('story-media-crop')) {
      proj.cr = true;
    }
    return proj;
  }

  // The tags and attributes the credit figcaption may contain
  // (partials/story-media.html renders only anchors, spans and text).
  var CAPTION_TAGS = { A: 1, SPAN: 1 };

  // Clone one caption node through a strict allowlist: element names,
  // attributes and text only — a fetched page can never inject markup
  // beyond what the shell's own figcaption guarantees. Anchors keep their
  // href only when it is an https article URL; spans keep their class
  // (the screen-reader note). Returns null for anything else.
  function cloneCaptionNode(doc, node) {
    if (!node) return null;
    if (node.nodeType === 3) return doc.createTextNode(node.textContent || '');
    if (node.nodeType !== 1 || !CAPTION_TAGS[node.nodeName]) return null;
    var out = doc.createElement(node.nodeName.toLowerCase());
    if (node.nodeName === 'A') {
      var href = node.getAttribute('href') || '';
      if (href.indexOf('https://') === 0) {
        out.setAttribute('href', href);
        out.setAttribute('rel', 'noopener nofollow');
      }
      if (node.getAttribute('aria-label')) out.setAttribute('aria-label', node.getAttribute('aria-label'));
    } else if (node.className) {
      out.setAttribute('class', node.className);
    }
    var kids = node.childNodes || [];
    for (var i = 0; i < kids.length; i++) {
      var clone = cloneCaptionNode(doc, kids[i]);
      if (clone) out.appendChild(clone);
    }
    return out;
  }

  // Clone the shell figure's credit figcaption (issue #638) into a
  // validated node the card can append as-is: the attribution, credit and
  // source wording (and its article link) stay byte-faithful to the
  // server-rendered figure instead of being reconstructed from parsed
  // text. Returns null when the figure has no caption or nothing
  // survives the allowlist.
  function cloneCaption(doc, figcaption) {
    if (!figcaption || !figcaption.childNodes || !figcaption.childNodes.length) return null;
    var out = doc.createElement('figcaption');
    out.className = 'story-media-credit';
    var kept = false;
    for (var i = 0; i < figcaption.childNodes.length; i++) {
      var clone = cloneCaptionNode(doc, figcaption.childNodes[i]);
      if (clone) {
        out.appendChild(clone);
        kept = true;
      }
    }
    return kept ? out : null;
  }

  // Build the thumbnail <figure> (issue #636), mirroring the thumb-role
  // markup of partials/story-media.html: lazy-loaded img with empty alt
  // (the photo illustrates the adjacent headline and is never described),
  // srcset/sizes and width/height for layout-space reservation, the linked
  // photo kept out of the tab order (tabindex="-1", aria-hidden) because
  // it repeats the headline link, and the credit figcaption linking to
  // the article the image belongs to. Everything is createElement/
  // textContent — an index field can never inject markup. The optional
  // caption (issue #638: a cloned figcaption from the story's own shell)
  // replaces the reconstructed credit when present.
  function buildMedia(doc, media, href, title, caption) {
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

    if (caption) {
      figure.appendChild(caption);
      return figure;
    }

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
  //            (issue #636), or the projection mediaFromFigure() reads
  //            off a fetched story shell (issue #638)
  //   caption  an optional cloned credit figcaption (issue #638) that
  //            replaces the reconstructed credit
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
    var figure = figureFor(doc, m);
    if (figure) {
      article.setAttribute('data-has-media', '');
      body.appendChild(figure);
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

  // The card's thumbnail figure, or null when the model carries no
  // eligible image. Shared by buildCard and applyMedia so both render
  // the identical markup.
  function figureFor(doc, m) {
    var media = m.image ? storyMedia(m.image) : null;
    if (!media) return null;
    return buildMedia(doc, media, m.href, m.title, m.caption || null);
  }

  // Attach the thumbnail to a card that is already in the DOM
  // (issue #638: the /saved/ page resolves the story shells after the
  // cards render, so the figure arrives late). The media step is the
  // same one buildCard runs; the photo links the card's own headline and
  // takes the top slot of the body. Cards that already carry media, or
  // whose image is not eligible, stay text-only.
  function applyMedia(doc, article, image, caption) {
    if (!article || article.hasAttribute('data-has-media')) return false;
    var titleLink = article.querySelector ? article.querySelector('.story-title a') : null;
    var figure = figureFor(doc, {
      image: image,
      caption: caption,
      href: titleLink ? titleLink.getAttribute('href') || '' : '',
      title: titleLink ? titleLink.textContent || '' : ''
    });
    if (!figure) return false;
    var body = article.querySelector ? article.querySelector('.story-body') : null;
    if (!body) return false;
    body.insertBefore(figure, body.firstChild);
    article.setAttribute('data-has-media', '');
    return true;
  }

  return {
    teamChips: teamChips,
    storyMedia: storyMedia,
    parseSrcset: parseSrcset,
    mediaFromFigure: mediaFromFigure,
    cloneCaption: cloneCaption,
    buildCard: buildCard,
    applyMedia: applyMedia
  };
}));