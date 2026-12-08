+++
title = "About HuddleScope"
description = "An independent, non-commercial football news aggregator that sends you to the publishers who did the reporting."
+++

HuddleScope gathers football headlines from public news feeds into one site, groups
reports about the same story together and links you straight to the original
articles.

## How it works

**Aggregated RSS.** HuddleScope reads the public RSS feeds of national
outlets, team sites and other football publishers. The full list, with each feed's
current health, is on the [Sources](/sources/) page.

**Grouped stories.** When several publishers report the same news, their
headlines are grouped into one story so you can compare coverage instead of
scrolling past the same headline five times.

**Ranking.** Stories are ordered by a 0–100 relevance score. It weighs how
recent the reporting is, how many independent publishers cover it, how many
teams and players it involves and how quickly new reports arrive. Unverified
claims count for less. The score is calculated automatically: nobody picks or
promotes stories by hand, and no publisher pays for placement.

**Refreshed about every 30 minutes.** A scheduled job reads the feeds roughly
twice an hour and republishes the site. Each page shows when its data was
generated. HuddleScope is not a live or real-time service, and the
[feed status](/status/feeds/) page shows how the latest run went.

## Direct links to publishers

HuddleScope shows headlines, publisher names, dates and, at most, the short
description a publisher puts in its own feed. It never copies full articles. A
publisher's logo appears only on the [sources](/sources/) page, and only when
the publisher's own feed declares it and HuddleScope has documented
permission to show it. A headline from a single publisher links
directly to the publisher's site, where the full story lives. A story covered
by several publishers opens its HuddleScope story page, which credits and
links every original article; each publisher link opens the publisher's site.

## Independence

HuddleScope is an independent project. It is not affiliated with, endorsed by
or sponsored by the National Football League, its teams or any of the
publishers it links to. Team names are used only to describe the news.

## Privacy

There are no accounts, ads, tracking scripts or external analytics. Your
browsing is not monitored or collected.

## Editorial policy and removal requests

Our [editorial and source policy](https://github.com/HuddleScope/huddlescope.github.io/blob/main/docs/editorial-policy.md)
covers what we publish, why RSS availability is not blanket permission
(each source carries its own licence and acceptable-use notes), how often we
poll feeds, and how data deletion and opt-out requests work.

If you publish a feed and want it removed, see the
[feed disable procedure](https://github.com/HuddleScope/huddlescope.github.io/blob/main/docs/ops-runbook.md#feed-disable-procedure)
and [data deletion](https://github.com/HuddleScope/huddlescope.github.io/blob/main/docs/editorial-policy.md#data-deletion-and-opt-out-requests).

## Open source

The code is open source at
[github.com/HuddleScope/huddlescope.github.io](https://github.com/HuddleScope/huddlescope.github.io).
