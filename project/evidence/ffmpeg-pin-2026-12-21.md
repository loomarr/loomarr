# FFmpeg pin n9.1-55-g7b14643730

Written by `scripts/ffmpeg-pin-refresh.sh` when it published the source release. Release acceptance
is separate: the pin's PR runs `make test-ffmpeg` and the image build.

| Artifact | Identity | SHA256 |
| --- | --- | --- |
| Linux amd64 binary archive | BtbN `autobuild-2026-12-21-12-44`, `n9.1-55-g7b14643730` | `5275b84d8a028681a927140c44e28d0d46fb9f2f15a9894bceb1daa074f1b211` |
| Linux arm64 binary archive | Same release/build | `93b5b18e3aba8dd2e50c265d66ae923f3f57d597f2634d0a94f830d45129deda` |
| FFmpeg source archive | `7b146437302f8fa39c94e26a088cc1b9ca0483fc` (55 commits after `n9.1`) | `af45dfc68d3d1c63fdbe2822210ff13ddcd929072caf61d7cdfc14f0b8605a77` |
| BtbN build recipe archive | `ffcad35d070bd4931eca7d11357d5bf17a106f5a` (built by run `50797209390`) | `2ce0c13f725354eac646664aad24fec389b70054fb354da8a0c93a7ec65cb810` |
| Original dependency download cache | Run `50797209390`, artifact `17435929100`, 2257421581 bytes | `f2a844e2e4789be4748ba09ee749165457e09eb073915713e583ff3d5b07ca3d` |

- **Build selection.** `autobuild-2026-12-21-12-44` was BtbN's newest autobuild, and `n9.1-55-g7b14643730` its newest release-series
  (`9.1`) GPL build. Both binary digests match BtbN's `checksums.sha256` and GitHub's asset digests.
- **Provenance.** Run [`50797209390`](https://github.com/BtbN/FFmpeg-Builds/actions/runs/50797209390) built
  `Build ffmpeg (linux64, gpl 9.1)` and `Build ffmpeg (linuxarm64, gpl 9.1)` from recipe
  `ffcad35d070bd4931eca7d11357d5bf17a106f5a`, and its `Publish release` job created the release. The release tag points at `ffcad35d070bd4931eca7d11357d5bf17a106f5a`,
  BtbN's master when the release was published.
- **Source archives.** These are GitHub's archives of the two commits; two downloads of each agreed byte
  for byte before publication. The cache is the run's own `download-cache` artifact, matched against
  GitHub's artifact digest.
- **Publication.** Everything is published in [third-party-sources-2026-12-21](https://github.com/loomarr/loomarr/releases/tag/third-party-sources-2026-12-21), together with both binary archives.
  The Dockerfile downloads the binaries from that release, and
  [source-distribution-2026-12-21.json](source-distribution-2026-12-21.json) binds every asset's URL, size
  and digest to it.
