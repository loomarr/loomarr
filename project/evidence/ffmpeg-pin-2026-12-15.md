# FFmpeg pin n9.1-34-g0cad0744d7

Written by `scripts/ffmpeg-pin-refresh.sh` when it published the source release. Release acceptance
is separate: the pin's PR runs `make test-ffmpeg` and the image build.

| Artifact | Identity | SHA256 |
| --- | --- | --- |
| Linux amd64 binary archive | BtbN `autobuild-2026-12-10-15-30`, `n9.1-34-g0cad0744d7` | `5f0ee55e020e5dcefe44215957bd1d05502f98e82a01bd82d0d7de04420ff238` |
| Linux arm64 binary archive | Same release/build | `b3b9f203fa54d3f3ca6dbaf3457ea2c5fde90b296f84a7c5626d18d256ffe647` |
| FFmpeg source archive | `0cad0744d7b8346c4100412f72cf338f814862d9` (34 commits after `n9.1`) | `d1f72aa47f67254791d5ce6920745e8eb2d27c4931511de2d35301ce5b7d65e9` |
| BtbN build recipe archive | `572b5a81cf03f3b5cee8763e21d8bac1201edf0b` (built by run `48561951709`) | `857aeddbd608832a924b1256b85ef6dff43a55e3f6d7e6a49608ff2f9ce58348` |
| Original dependency download cache | Run `48561951709`, artifact `16411439803`, 2257452263 bytes | `77047ef19ebca2997d60ba9ef4b3561e1f1672cae9b393209f0ed59761222be8` |

- **Build selection.** `autobuild-2026-12-10-15-30` was BtbN's newest autobuild, and `n9.1-34-g0cad0744d7` its newest release-series
  (`9.1`) GPL build. Both binary digests match BtbN's `checksums.sha256` and GitHub's asset digests.
- **Provenance.** Run [`48561951709`](https://github.com/BtbN/FFmpeg-Builds/actions/runs/48561951709) built
  `Build ffmpeg (linux64, gpl 9.1)` and `Build ffmpeg (linuxarm64, gpl 9.1)` from recipe
  `572b5a81cf03f3b5cee8763e21d8bac1201edf0b`, and its `Publish release` job created the release. The release tag points at `572b5a81cf03f3b5cee8763e21d8bac1201edf0b`,
  BtbN's master when the release was published.
- **Source archives.** These are GitHub's archives of the two commits; two downloads of each agreed byte
  for byte before publication. The cache is the run's own `download-cache` artifact, matched against
  GitHub's artifact digest.
- **Publication.** Everything is published in [third-party-sources-2026-12-15](https://github.com/loomarr/loomarr/releases/tag/third-party-sources-2026-12-15), together with both binary archives.
  The Dockerfile downloads the binaries from that release, and
  [source-distribution-2026-12-15.json](source-distribution-2026-12-15.json) binds every asset's URL, size
  and digest to it.
