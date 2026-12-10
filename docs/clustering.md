# Story clustering: how it works and how it is measured

Issue #268 (NEWS-07). Clustering groups articles from different feeds into
*stories*. Its tuning is chosen by measurement against a labelled corpus of
real articles, not by trial and error.

## Contents

- [The algorithm](#the-algorithm)
- [Configuration: `conf/clustering.yaml`](#configuration-confclusteringyaml)
- [The labelled corpus](#the-labelled-corpus)
- [Measurements](#measurements)
- [Re-measuring](#re-measuring)
- [Stability](#stability)

## The algorithm

`domain.Clusterer` (`internal/domain/clustering.go`) processes articles
oldest first (ties broken by article ID, so the result does not depend on the
order the database returns rows in). Each article joins the best-scoring
existing group or opens a new one. Against a group it is checked in this
order:

1. **Window**: the article must be within `TemporalWindow` (48h,
   `HSC_CLUSTER_WINDOW`) of the group's first article.
2. **Entity gate**: if both the article and the group's first article carry
   teams and share none, it never joins (disjoint teams are a hard negative).
3. **URL fast path**: the same canonical URL joins (with the entity
   conditions of issue #25).
4. **Competition gate** (issue #311): past the URL fast path, the article's
   leagues (the primary and related competitions of its membership) must
   intersect the leagues of the group's articles. An article or a group
   without league evidence (legacy rows, an unclassified article of a
   multi-league source) is neutral. A shared nickname ("Lions" of Detroit
   and BC, NCAA "Wildcats" of FBS and FCS), a person who played in both
   leagues or topic words never join two single-league stories; a genuine
   cross-league event (a CFL-to-NFL transaction) joins because one of its
   reports concerns both leagues, and stays one canonical story listed in
   both league sections. Canonical-URL deduplication (step 3) stays global.
   An editor can still merge or split any stories with correction rules.
   Blocked joins report `incompatible-competitions`.
5. **Entity affinity floor**: when both carry teams, team-set Jaccard must be
   at least `EntityAffinityMin` (0.5, `HSC_CLUSTER_ENTITY_AFFINITY`).
   The team sets compared here are the attributed teams plus the background
   team mentions ("former 49ers WR", issue #336, see
   [team-attribution.md](team-attribution.md)): a clustering hint only, never
   a team page or importance-score input.
6. **Score**:
   - title score = `(1 - bigram_weight) * unigram Jaccard + bigram_weight *
     bigram Jaccard`, over tokens from the configured tokenizer, plus
     `person_boost` when both articles name the same person (people from
     NEWS-03), capped at 1;
   - summary score = token Jaccard of the summaries;
   - combined = `0.70 * title + 0.30 * summary`; with identical or neutral
     teams the score is `max(combined, summary)`; with partially overlapping
     teams the title alone must clear the threshold;
   - the score is multiplied by `0.5^(gap / time_decay_half_life)`;
   - it joins when the score is at least `similarity_threshold`.

`huddlescope cluster eval` prints these values for every misclassified pair
(`JoinExplanation`), along with the `JoinDecision` that placed the article.

## Configuration: `conf/clustering.yaml`

| Key | Value | Meaning |
|-----|-------|---------|
| `similarity_threshold` | `0.35` | minimum merge score; `HSC_SIMILARITY_THRESHOLD` wins when set |
| `stem` | `true` | light rule-based stemming ("suspends"/"suspended" -> "suspend") |
| `bigram_weight` | `0.3` | share of the title score taken from word-bigram overlap |
| `person_boost` | `0.30` | added to the title score when both articles name the same person |
| `time_decay_half_life` | `24h` | the score halves for every 24h after the story's first article |
| `title_stopwords` | list | words ignored in titles and summaries (replaces the built-in list) |

The path is `HSC_CLUSTERING_FILE` (default `conf/clustering.yaml`). Without
the file the clusterer runs exactly as before #268: built-in stopwords,
threshold 0.50, no stemming, no bigrams, no person signal and no decay.

## The labelled corpus

`internal/clustereval/testdata/corpus.json`: 85 cases, 693 articles,
2,651 labelled pairs (617 same-story).

Case `evid05-shough-incident` (issue #344, EVID-05) is the Tyler Shough
injury of 2026-12-01 from the evidence golden corpus
([evidence-golden.md](evidence-golden.md)): every report of the injury is
one story, and an unrelated stat line and the game recap are separate. The
configured clusterer misses one pair family: FOX 8's surname-only headline.
With it the corpus scores precision 0.8119, recall 0.5105, F1 0.6269
against a baseline of 0.8010 / 0.2545 / 0.3862. The measurement tables
below were taken on the 84 original cases.

- **Source**: the production site snapshot exported from Turso on 2026-12-01
  (the `site-snapshot-*` artifact of the refresh workflow), articles
  published 2026-11-20 to 2026-11-30. Each article has its real title, source,
  URL and publication time. The export only carries a summary for the first
  article of each published story, so 467 of the 683 articles have one.
  Production articles nearly always have a summary, so the summary signal is
  under-represented here.
- **Cases**: each case is a neighbourhood of articles within 48h of each
  other: 39 seeded from stories the production clusterer had merged (to catch
  wrong merges), 30 from pairs with moderate title overlap that it had kept
  apart (to catch missed merges), and 15 from high-overlap pairs it had kept
  apart. Each case is labelled exhaustively. Pairs from different cases are
  never compared.
- **Labelling rules** (same story = same `story` label):
  - The same specific news event is one story: a transaction, injury,
    suspension, firing, award, announcement, or a game's result. This
    includes its immediate coverage and direct reactions to that event (e.g.
    the T.J. Lang quotes about Aaron Rodgers) and its follow-up developments
    within the window ("expected to release" and "released").
  - The same piece syndicated under another headline is one story (a blog
    post and its Yahoo copy, usually published at the same minute).
  - A game's injury report or inactives on a given day are one story, for
    both teams.
  - Recurring editorial pieces are separate stories unless they are the same
    piece: previews, predictions, picks, odds, how-to-watch, live chats,
    rankings, playoff pictures, grades, takeaways, winners and losers, and
    news roundups. Two outlets' previews of the same game are two stories.
  - Analysis or explainer pieces that follow an event ("who is the new DC?",
    "QB options after the injury") are separate from the event.

### Pairwise metrics

Each case is clustered on its own. Every within-case pair is then counted as
TP (same label, same cluster), FP (different labels, same cluster: a wrong
merge), FN (same label, split: a missed merge) or TN. Precision is
TP/(TP+FP), recall is TP/(TP+FN), and F1 is their harmonic mean.

## Measurements

The baseline is the pre-#268 clusterer: threshold 0.50, built-in stopwords,
no stemming, bigrams, people or decay.

| Configuration | Precision | Recall | F1 | FP | FN |
|---|---|---|---|---|---|
| **baseline** | 0.7801 | 0.2530 | 0.3821 | 42 | 440 |
| + larger stopword list (YAML) | 0.8587 | 0.2683 | 0.4088 | 26 | 431 |
| + light stemming | 0.8418 | 0.2801 | 0.4204 | 31 | 424 |
| + bigram weight 0.3 | 0.9643 | 0.2292 | 0.3704 | 5 | 454 |
| + person boost 0.25 | 0.8565 | 0.3243 | 0.4704 | 32 | 398 |
| + threshold 0.35, boost 0.30 (no decay) | 0.6680 | 0.5467 | 0.6013 | 160 | 267 |
| same, with a 24h window instead of decay | 0.6978 | 0.5450 | 0.6120 | 139 | 268 |
| **chosen**: threshold 0.35, boost 0.30, decay 24h | **0.7967** | **0.4992** | **0.6138** | 75 | 295 |

Lowering the threshold is what buys recall. Bigram overlap and time decay are
what keep precision above the baseline at that threshold: on their own they
mostly trade recall for precision.

Leave-one-out from the chosen configuration (each row removes one feature):

| Without | Precision | Recall | F1 | Verdict |
|---|---|---|---|---|
| larger stopword list | 0.7796 | 0.4805 | 0.5945 | keep: lower F1 and precision |
| stemming | 0.7910 | 0.4754 | 0.5938 | keep: lower F1 |
| bigrams | 0.7133 | 0.5450 | 0.6179 | keep: precision would fall below the baseline |
| person boost | 0.8356 | 0.3192 | 0.4619 | keep: F1 falls by 0.15 |
| time decay | 0.6680 | 0.5467 | 0.6013 | keep: precision would fall below the baseline |

A tighter 24h window was also measured as an alternative to decay. It scores
about the same F1 (0.6120) but 0.70 precision, so decay was kept.

Overfitting check: the even- and odd-numbered cases, scored separately, both
keep precision at or above their own baseline (even 0.819 vs 0.790; odd
0.780 vs 0.769) while F1 rises in both (0.668 vs 0.486; 0.578 vs 0.308).

The remaining false merges are mostly recurring editorial pieces with
near-identical titles (rankings, live chats, odds). The remaining missed
merges are mostly paraphrased headlines about the same event that share few
words.

## Re-measuring

```sh
make build
./dist/huddlescope cluster eval                 # summary + first 20 error pairs
./dist/huddlescope cluster eval --errors -1     # every error pair
./dist/huddlescope cluster eval -o json         # machine-readable
```

To try a change, edit a copy of `conf/clustering.yaml` and point
`HSC_CLUSTERING_FILE` at it. Keep the change only if F1 rises and precision
does not fall. Then update the tables above.

CI runs `cluster eval --gate`, and `go test ./internal/clustereval` runs
`TestCommittedCorpus_TunedBeatsBaseline`. Both fail when the configured
clusterer has a lower F1 or a lower precision than the baseline.

To extend the corpus, add cases rather than editing labels to fit the
algorithm. Take articles from a newer snapshot, keep each case a closed
48h neighbourhood, and label every article by the rules above.

## Stability

- Clustering is deterministic. The same articles produce the same groups and
  group IDs in any input order (`TestCluster_OrderInvariant`,
  `TestCommittedCorpus_Deterministic`). Before #268, tied timestamps made the
  result depend on row order.
- A story's slug and ID come from its earliest article, so they do not
  change while the group keeps that article. Deploying the new tuning
  re-partitions some stories once: stories that now merge keep the earliest
  article's slug, and pages of stories absorbed into another stop being
  generated. After that, slugs are as stable as before. The slug and ID
  stability tests (`internal/domain/story_test.go`, `storypage_test.go`)
  are unchanged and pass.
- Group IDs are unique within a partition. The ID hashes the titles and the
  earliest publication time, so two groups the clusterer keeps apart with the
  same headline and timestamp used to share an ID, and the snapshot listed one
  story twice. Syndicated copies (same normalized title and instant) now join
  the original's group, and `EnsureUniqueGroupIDs` runs after clustering and
  after correction rules: the first group keeps a colliding ID and each later
  one gets an ID derived from it and its own article IDs. A unique ID never
  changes, so correction rules and ranking history keep resolving
  (`TestEnsureUniqueGroupIDs`, `TestApplyCorrections_KeepsIDsUnique`).
