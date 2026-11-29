package mediaassets

import (
	"errors"
	"fmt"
	"os"

	"github.com/loomarr/loomarr/internal/media/tools"
)

// PublishHiddenMediaPair links the final sidecar before atomically making the media name visible.
// Both paths must share a filesystem; callers stage below the filler root to guarantee that fact.
func PublishHiddenMediaPair(stagedMedia, finalMedia string) error {
	if stagedMedia == finalMedia {
		return nil
	}
	if err := prepareHiddenSidecar(stagedMedia, finalMedia); err != nil {
		return err
	}
	if err := PublishStagedMedia(stagedMedia, finalMedia); err != nil {
		_ = os.Remove(tools.SidecarPathFor(finalMedia))
		return err
	}
	return nil
}

func prepareHiddenSidecar(stagedMedia, finalMedia string) error {
	stagedSidecar, finalSidecar := tools.SidecarPathFor(stagedMedia), tools.SidecarPathFor(finalMedia)
	if err := os.Link(stagedSidecar, finalSidecar); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	if _, err := os.Stat(finalMedia); err == nil || !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("final sidecar already belongs to published or unreadable media")
	}
	staged, stagedErr := os.ReadFile(stagedSidecar)
	final, finalErr := os.ReadFile(finalSidecar)
	if stagedErr != nil || finalErr != nil || string(staged) != string(final) {
		return fmt.Errorf("orphan final sidecar does not match staged metadata")
	}
	return nil
}

// PublishStagedMedia hard-links the staged media to its final name, then removes the staged media
// and its sidecar. An existing final name refuses the link.
func PublishStagedMedia(stagedMedia, finalMedia string) error {
	if err := os.Link(stagedMedia, finalMedia); err != nil {
		return err
	}
	stagedSidecar := tools.SidecarPathFor(stagedMedia)
	_ = os.Remove(stagedSidecar)
	_ = os.Remove(stagedMedia)
	return nil
}
