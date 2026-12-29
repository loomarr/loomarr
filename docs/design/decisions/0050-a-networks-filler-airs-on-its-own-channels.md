# 0050. A network's branded filler airs only on channels of that network

- **Date:** 2026-11-21
- **Status:** accepted

## Context

A network's own station ID aired on a channel of a show from another network. On the
maintainer's install that day, one network's station IDs aired 19–27 times a day on at least
four channels, two of them carrying only another network's shows. Nothing linked a filler piece
to a network: no clip had one recorded, and break selection never read the field (#4432).

Most filler that names a network is not that network's: an ad taped off a network affiliate says
only where the tape was made. A station ID, a network bumper or a network's promo for its own show
carries the network's identity on screen, and on any other network's channel it reads as wrong.

## Decision

- **A piece that presents a network airs only on that network's channels** (maintainer,
  2026-11-21). A channel's network is the one most of its lineup's series premiered on: each
  series counts its first network in the Library once, a movie counts nothing, and a tie gives
  none. A channel with no network airs no network's pieces.
- **An ad only taped off a network is neutral** and airs anywhere. A clip records a network only
  when the piece itself presents it.
- **It is a boundary, like geography.** It is applied before pins and the ladder, so a pinned
  piece of another network does not air either, and a clip that fits no channel because of it is
  idle like any other. A per-clip fit says `network`.
- The channel's network has no setting: it is read from the lineup. Each series' networks are
  stamped onto its lineup entry at every reconcile, as its collections are, so choosing filler does
  no library I/O and a corrected match reaches the channel. A series the Library names no network
  for keeps its last stamp, because its details can arrive after its files.
- **A network's block is the network.** The Library can list a series under a network's children's
  block or its fuller name, so Fox Kids is Fox, PBS Kids is PBS and Kids' WB is The WB.
- **A network that may still change lets nothing go.** While enough of a channel's series have no
  network on record to put another network ahead (their details have not arrived, or the channel is
  paused), the channel airs what its known series say, but a network's piece it would air as that
  network's channel is not idle on its account.
- **A break already planned follows the channel.** One that holds another network's piece is planned
  again.

## Consequences

- A channel whose series have no network on record airs no network's pieces, so on a new library
  those pieces wait until TMDB's details arrive.
- A piece whose network no channel airs is let go after a week like any idle clip, and is not
  fetched again: no ad set counts a network's piece, so none would ask for it.
- "Most" is the network more of the series share than any other, not more than half: a channel of
  five Fox, three CBS and three NBC series is a Fox channel.
- A channel mixing networks evenly carries none of their identities. A real station carries one
  network's, so that is the honest answer.
