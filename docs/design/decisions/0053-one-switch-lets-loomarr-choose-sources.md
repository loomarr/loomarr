# 0053. One household switch lets Loomarr choose its filler sources

- **Date:** 2026-12-28
- **Status:** accepted
- **Supersedes:** [0045](0045-loomarr-recommends-curated-youtube-channels.md)'s rule that switching
  each curated source on is the consent to fetch from it. The rest of 0045 stands.

## Context

Loomarr knows which commercials its channels are short of (#3838) and ships a vetted list of sources
that hold them (0045). The two did not meet: every entry arrives switched off, so a household gets
nothing from the list until someone opens **Filler → Sources**, reads a dozen names and guesses which
of them suit the channels. Filler that looks after itself needs Loomarr to make that choice.

Switching a source on is a consent, because Loomarr then downloads from it unattended. For a YouTube
channel that consent also accepts that YouTube's Terms of Service do not permit it. Loomarr can't
assume either.

## Decision

`filler.source.automatic` ("Let Loomarr choose sources") is one switch for the household, **off by
default**. Turning it on is the consent for every curated source, the YouTube channels included. The
setting's own text says so.

- While it is on, Loomarr switches on each curated source that **suits** the household: some channel
  airs ads of the source's years, from its country. A source that doesn't state its years or country
  is not ruled out by them. Paused channels count and detached ones don't.
- It switches one back off when no channel can use it any more, and all of them when the setting is
  turned off.
- **The operator's switch wins.** A source they switch on or off, add by hand or delete is theirs from
  then on, whatever the setting says.
- Only the vetted list is eligible. Loomarr never adds a source it found itself.

## Alternatives

- **Switch a source on while a set is short of its ads, and off when the set fills.** The fetcher
  already does this per check: when nothing is short it asks no source, and it takes only what a set
  lacks. Moving the switch as well would make the Sources page change by itself every few days
  and say nothing the operator could act on.
- **On by default.** Rejected: it would download from YouTube without anyone having agreed to it.

## Consequences

- 0045's accepted trade-off on YouTube's terms now rests on one consent rather than one per channel.
- Suiting is about years and country only. A source whose material turns out poor for a household is
  still limited by the per-check caps, the defect floor and the storage allowance, and the operator
  can switch it off for good.
- An install that upgrades keeps every switch as it was. A curated source is Loomarr's to switch only
  when it is plainly untouched: off, never checked, and first added by the list. Any other counts as
  the operator's choice. That includes a nearby station's source Loomarr itself switched off after a
  move, because the old record can't tell the two apart.
