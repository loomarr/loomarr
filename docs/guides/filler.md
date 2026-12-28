# Set up filler

**For:** household admins who want commercials, bumpers or station IDs between shows.
**You'll get:** clips arriving, checked and filed, and playing in the right channels' breaks.

Filler is what plays between programs: commercials, bumpers, station IDs. It's optional. Without
it, channels leave the gaps empty and play fine. For how Loomarr picks a clip for a break, see
[How curation works](../explanation/curation.md#filler-in-the-breaks).

## 1. Set your area

Open **Settings → Your location** and fill in **Your area and language**: your country, or
your city if you want local news, weather and adverts. A local clip airs only when its TV station
is within the local radius of your city (100 km unless you change it). Channels inherit all of
this. Once it's set, Loomarr fetches only from sources in your country.

## 2. Add clips

There are three ways in, and all go through the same checks.

- **Let Loomarr choose.** Under **Filler → Settings → Automatic downloads**, turn on **Let Loomarr
  choose sources**. Loomarr then downloads from the sources on its own list that suit your channels'
  years and country, and only what the channels are short of. It's off until you turn it on. The list
  includes YouTube channels, and YouTube's terms don't allow downloading, so the choice is yours. A
  source you switch off stays off.
- **Drop files** into the drop folder (`filler.watch_dir`, by default `_watch` inside the clip
  library at `/data/filler`). Loomarr empties it at least every 15 minutes.
- **Add a source** under **Filler → Sources**: a folder, a media library, a YouTube playlist or
  an Archive.org collection. Give each source a country. Use
  **Fetch now** to check one source straight away; otherwise enabled sources are checked every
  6 hours.

Filler never lives in your Emby or Jellyfin library, so a commercial can't turn up as a program.
If you use Tunarr, Loomarr registers the clip folder with it for you.

## 3. Watch clips arrive

**Filler → Incoming** shows each clip moving through the checks: measured, tagged, filed. Most
clips need nothing from you. A clip Loomarr can't identify confidently waits there for your
decision, and can't play until you approve it.

A file holding many adverts back to back is a **recording**, not a clip. Loomarr finds the cuts
inside it and files the segments it's sure of. Cuts it isn't sure of wait in Incoming, with the
whole recording to look at. Only its segments ever play. A recording Loomarr downloaded is deleted
once every segment cut from it is on air or turned down, so it stops taking space; the segments
keep their link to it. Any recording whose leftover cuts wait unreviewed longer than the review
window (30 days unless you change it) is deleted too, once it has given you some segments.

## 4. Check a channel's breaks

Open a channel's **Filler** section. The commercial-break preview shows exactly what would play
in its breaks, using the same rules as the scheduler. If a themed channel falls back to bumpers,
the clips it should use are missing tags: open a clip in **Filler → Library** and fix its kind,
era, audience or tags.

On the same section you can change how often the channel breaks, and which clips it draws from.
Once you edit that choice, it's yours: later refinements don't overwrite it.

Political ads and news and weather segments stay off every channel until you tick them under
**Clip kinds**. They still download and get checked, so ticking one takes effect at once. A nearby
station's own news is the exception: it plays wherever that station's idents play.

## If a clip gets stuck

Each check retries on its own, with backoff. To retry now, fix the cause, then expand the clip's
row in **Filler → Incoming** and retry that step. Earlier work and your own tags are kept, and the
retry survives a restart. Don't delete and re-import the clip.

Removing a clip from the library stops it being scheduled, but never deletes the file.

## Fresh commercials

A commercial Loomarr downloaded makes way for a new one after you've watched it about 5 times. It
goes only once a new one of the same kind is ready, so your breaks stay full, and then its file is
deleted. Commercials you pinned to a channel always stay, and so do those whose files you added
yourself. To change how fast this happens, use **How often commercials change** in the automatic
download settings.

On channels that play through Tunarr, Loomarr can't see what you've watched. There a commercial makes way
after about four weeks: eight if commercials change slowly, and two and a half if they change quickly.

When your sources have nothing new to offer, a commercial that made way six months ago may be downloaded
again. That is a year if commercials change slowly, and four months if they change quickly.

Holiday commercials stay all year, ready for their season. One makes way only when its holiday has more
than your channels need, starting with those you've seen most.

New ones need room beside the old. If your storage limit is too small for what your channels need,
commercials stay as they are until you raise it.

## Limits

Automatic fetching keeps to a clip count and a storage size. At either limit, clips your channels don't
need make way for ones they do. If that isn't enough, the **Filler** page names the limit that is too
small: raise it, or remove clips you don't want. Clips you add by hand, and pulls you approve, still
work at the clip limit.

| Setting | Default | What it does |
| --- | --- | --- |
| `filler.breaks_per_hour` | 4 | Breaks per hour for channels that don't set their own; 0 turns breaks off |
| `filler.pod_max` | 4 | Preferred clips per break; exceeded when short clips need more slots |
| `filler.cooldown_seconds` | 1800 | Preferred gap before a commercial airs again |
| `filler.source.automatic` | off | Let Loomarr switch on sources that suit your channels |
| `filler.fetch.every` | 6h | How often enabled sources are checked |
| `filler.fetch.max_per_run` | 10 | Most new clips per source per check |
| `filler.fetch.max_catalog_clips` | 2000 | Most clips Loomarr keeps when it downloads on its own |
| `filler.freshness` | normal | How soon a commercial you've seen several times makes way for a new one |

All of them, and the storage limit, are in the
[settings reference](https://mantonx.github.io/loomarr/reference/settings/).
