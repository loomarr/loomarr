# How curation works

**For:** household admins who want to understand, or change, what a channel plays.
**You'll get:** what each part of a channel's policy does, and how the scheduler applies it.

Every channel carries a **policy**: the rules deciding what may play, in what order, and how
often. The model proposes one from your intent; the scheduler enforces it. You can edit every
part of it under **Programming** on the channel page.

Everything the model proposes is shown as an editable chip before anything runs.

## Scope — what's eligible

Which titles the channel may draw from: specific series, genres, a year range, or a media-server
collection. Anything outside scope is never scheduled.

A year range stretches to fit your own picks. Approve a proposal containing a 1979 space
horror film on a channel scoped to 1982 and later, and the range widens rather than dropping a
title you approved.

## Audience

A channel can cap ratings on the ladder
`TV-Y → TV-Y7 → TV-G/G → TV-PG/PG → TV-14/PG-13 → TV-MA/R/NC-17`. Anything above it is dropped.

Three things worth knowing:

- **A cap is for kids and teens, not a general default.** Unless your intent says something like
  "for the kids", "family" or "cartoons", any cap the model proposes is discarded. A channel
  about 1980s action heroes is meant to include the R-rated ones.
- **On a kids channel, unrated means excluded.** Missing rating metadata is common, so a kids
  channel treats unknown as unsafe. On other channels, unrated titles are allowed.
- **It's never relaxed.** When the pool runs thin, Loomarr relaxes other rules and will run a
  filler-heavy kids channel rather than a less-kids one.

Ratings come from your media server, at the series level — a mixed-rating series clears or fails
as a whole. Before you approve, the proposal shows what the policy removed ("14 items excluded:
11 over ceiling, 3 unrated").

## Separation and repetition

Minimum gaps between episodes of the same series, a cap on how many play back to back, and a
no-repeat window so something that just aired doesn't come straight back.

## Ordering

- **`sequential`** — S1E1 onward, looping. Good for a binge channel.
- **`shuffle`** — random, honoring the separation rules. Seeded, so it's reproducible.
- **`syndication`** — random without repeats until the pool is exhausted, then reshuffled. This
  is the weekday-rerun feel, and the default when a channel spans more than one series.

## Seasonality

A channel can restrict some content to a window of the year, so Halloween episodes appear in
October. An empty seasonal policy still varies with the calendar — the default is automatic,
not off.

A channel follows a holiday only where your country keeps it. Ask for a Thanksgiving channel in
Britain and you still get the Thanksgiving episodes, but the channel plays them all year, since
that season never comes; the proposal says so before you approve it. The model is offered only
the holidays your country keeps.

## When the pool runs dry

A small library plus a tight scope plus a long no-repeat window can leave nothing eligible.
Loomarr loosens only the rule the pool can't keep, only as far as it has to, and records what it
did on the channel:

- **No-repeat windows** shorten to how long the channel's titles take to air once through.
- **The series gap** narrows to the widest gap the titles allow.
- **The back-to-back cap** rises to the shortest run the titles allow.

A channel that can't keep its series gap keeps its no-repeat window, and the reverse. The audience
cap, your series choices and the channel's years are never relaxed.

## Filler in the breaks

Filler follows the same idea as programming: the channel's policy decides, and the scheduler
applies it the same way every time. [Set up filler](../guides/filler.md) covers the steps.

### What Loomarr knows about a clip

Matching a clip to a channel needs several separate facts:

- **Kind:** commercial, bumper, station ID, PSA, trailer or interstitial. Kind decides where a
  clip may play.
- **Era** and **audience:** scheduling facts, each checked on its own.
- **Brand:** shown only when the clip's own text or picture supports it.
- **Geography:** national or local, with a country. A local clip also names the TV station it
  aired on. Unknown means it still needs review; it never means local.
- **Tags:** what the clip is about (products and topics, format, seasonal and audience cues),
  from the vocabulary under **Filler → Manage**.

A tag describes; apart from a holiday tag (below), it doesn't change where a clip may play. Tags form a hierarchy, so picking a
broad tag such as Food also matches clips tagged Cereal. A clip stores only the tags chosen for
it, so reshaping the hierarchy later never rewrites old decisions.

When an AI model is set up, Loomarr uses it to fill in facts the clip's own details don't answer.
It can pick only tags that already exist; it can't invent one. It can also look up a clip's
likely era and place in public sources; [Privacy](privacy.md) lists what that sends.

### Safety comes first

- **Unknown audience is never safe for children.** Commercials with no tags are a last resort,
  and only on general and late-night channels. Kids and family channels never get them.
- **A new channel starts from its own policy.** A channel created from a proposal draws filler
  matching its era and audience: a kids channel starts from kids-safe filler, and any other
  channel from general-audience filler. Loomarr doesn't guess product categories from the
  shows' genres.
- **Geography is never loosened.** A channel set to a US city takes US-national clips and the
  local clips of stations within the local radius of that city, plus the national clips of any
  country in your region preference. Clips from other countries or other cities' stations stay
  in the library but never enter that channel's pool, whatever the fallback. A channel follows
  your household's location unless you give it its own, which may be another country: a channel
  of British shows can take British commercials, and British station clips once you give it a
  British city. Loomarr never works a location out from the shows, and the guide's time zone
  only changes how times are shown; it never sets a country.
- **Language is never loosened either.** Each channel has a commercial language, your household's
  unless you give it its own, and it is separate from the channel's audio language: an anime
  channel can play Japanese audio with English commercials. A break plays clips in that language
  and clips with no speech; when those run out, the channel's card plays instead. A clip whose
  language Loomarr couldn't work out plays only on channels using your household's language.
  New clips are kept when they're in a language one of your channels uses, so adding a Spanish
  channel starts keeping Spanish commercials without changing a setting.

### Holidays

A clip tagged with a holiday, such as Christmas or Halloween, plays only in that holiday's season
as your country keeps it, on your guide's time zone. Out of season it stays in the library but
never plays, bumpers and station IDs included. Loomarr keeps enough commercials for each holiday to
fill an evening on every channel, those from the channel's own years first, then those you've seen
least. The others it downloaded are deleted after a week, or sooner when it needs the room. In season, a break includes a holiday
commercial when one that fits hasn't aired recently, and holiday commercials fill at most half of
a break while other commercials can fill the rest, so the season doesn't crowd out everything else.
When nothing else fits, holiday commercials fill the break rather than leaving it to the channel's
card. A holiday tag with no dates yet is just
a tag: its clips play all year. A clip you pin to a channel plays whatever the season or its language.
