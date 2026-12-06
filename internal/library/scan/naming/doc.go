// Package naming reads a library root's folder tree and what its paths say. The walk lists a
// root, or some of its folders, into Files: each video with its stat, its sidecars (subtitles,
// artwork, NFOs, EDLs) and the notes its folders give it, leaving out by-products, disc
// structures, extras and anything under an .ignore. The readers then say what a File names: the
// catalog ids embedded in it, the show it belongs to, its season and episode, its part, edition
// or air date, the shelf it sits on, and the search words and year of its title.
//
// Nothing here reads or writes the store or asks a catalog (it borrows only the store's sort key,
// so a name compares as the library sorts it): the scan's importer builds records from what these
// readers say, and decides between them when they disagree.
package naming
