# FFmpeg pin n9.1-7-gb19b76de55

Written by `scripts/ffmpeg-pin-refresh.sh` when it published the source release. Release acceptance
is separate: the pin's PR runs `make test-ffmpeg` and the image build.

| Artifact | Identity | SHA256 |
| --- | --- | --- |
| Linux amd64 binary archive | BtbN `autobuild-2026-12-02-15-56`, `n9.1-7-gb19b76de55` | `900dc7b96a32cc496324da075a03a99bb01fb59853a014e8d5ed7165cd064659` |
| Linux arm64 binary archive | Same release/build | `9c7c45ee535621465b4fe7ce13307ce00dae2bd899f2930a0cc7ee7fb6f1922a` |
| FFmpeg source archive | `b19b76de5528db185d0887a931957afbb16d3194` (7 commits after `n9.1`) | `aab7b57247ee1720666494eb857fe779e43ff41284c897ac08f9b64de5b0b3e5` |
| BtbN build recipe archive | `451e14d68f79cb7aa7916ff7f50961fc306ffb1f` (built by run `46878723714`) | `5be93bc3eb7be9bb2000ef2094dc53ac0e05232bae72e26bab094549b3b52c54` |
| Original dependency download cache | Run `46878723714`, artifact `15602128300`, 2257452834 bytes | `b8893c4f6f1d26b31966c3fb257a6f43e16135d41d862f3bf44f6170fb550ca1` |

- **Build selection.** `autobuild-2026-12-02-15-56` was BtbN's newest autobuild, and `n9.1-7-gb19b76de55` its newest release-series
  (`9.1`) GPL build. Both binary digests match BtbN's `checksums.sha256` and GitHub's asset digests.
- **Provenance.** Run [`46878723714`](https://github.com/BtbN/FFmpeg-Builds/actions/runs/46878723714) built
  `Build ffmpeg (linux64, gpl 9.1)` and `Build ffmpeg (linuxarm64, gpl 9.1)` from recipe
  `451e14d68f79cb7aa7916ff7f50961fc306ffb1f`, and its `Publish release` job created the release. The release tag points at `451e14d68f79cb7aa7916ff7f50961fc306ffb1f`,
  BtbN's master when the release was published.
- **Source archives.** These are GitHub's archives of the two commits; two downloads of each agreed byte
  for byte before publication. The cache is the run's own `download-cache` artifact, matched against
  GitHub's artifact digest.
- **Publication.** Everything is published in [third-party-sources-2026-12-07](https://github.com/loomarr/loomarr/releases/tag/third-party-sources-2026-12-07), together with both binary archives.
  The Dockerfile downloads the binaries from that release, and
  [source-distribution-2026-12-07.json](source-distribution-2026-12-07.json) binds every asset's URL, size
  and digest to it.
