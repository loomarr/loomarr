package scan

import (
	"reflect"

	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
	"github.com/loomarr/loomarr/internal/library/scan/naming"
)

// namedKey is all naming.EmbeddedRecord reads of a file its folder's videos say nothing of together.
type namedKey struct {
	rel  string
	part int
	sole bool
}

type namedRecord struct {
	record    mp.Record
	seriesDir string
}

// namedOnce is naming.EmbeddedRecord, answered once per file name for as long as the name stands. A file
// a pass knows only from its row, as a folder pass knows every other file of its root, comes with
// no folder notes; one with notes is named afresh, as they may have changed.
func (im *Importer) namedOnce(file naming.File) (mp.Record, string) {
	if !reflect.ValueOf(file.Notes).IsZero() {
		// A full pass sees the file still there: what a folder pass named it by its row stands.
		bare := namedKey{rel: file.Rel}
		if got, ok := im.named[bare]; ok && im.namedNow != nil {
			im.namedNow[bare] = got
		}
		return naming.EmbeddedRecord(file)
	}
	key := namedKey{rel: file.Rel, part: file.Part, sole: file.Sole}
	got, ok := im.named[key]
	if !ok {
		got.record, got.seriesDir = naming.EmbeddedRecord(file)
		if im.named == nil {
			im.named = map[namedKey]namedRecord{}
		}
		im.named[key] = got
	}
	if im.namedNow != nil {
		im.namedNow[key] = got
	}
	return got.record, got.seriesDir
}
