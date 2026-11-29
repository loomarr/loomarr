// Package mediaassets builds, resolves and publishes the media files a filler clip folder
// retains beside its playable file, for both the transcode and the split stages.
//
// An evidence derivative is encoded from the retained source master, verified, and published
// below the hidden media-asset tree under its content digest, so a split proposal bound to it
// keeps meaning the same bytes when the playable rendition changes. Resolving a split source
// re-reads those bytes and refuses any drift from the binding. Staged media becomes visible by
// hard link, so an existing final name refuses the publication; a hidden media pair links its
// sidecar before its media, so a reader never finds the media without its metadata.
package mediaassets
