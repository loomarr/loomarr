package playout

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loomarr/loomarr/internal/playout/ffargs"
)

// The kernel ships inside the binary and is written, content-named, where ffmpeg can read it.
func TestWriteBlendKernel(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteBlendKernel(dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir || !ffargs.SafeGraphPath.MatchString(path) || !strings.HasPrefix(filepath.Base(path), "blend-bug-") {
		t.Errorf("kernel path %q", path)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != blendKernel || !strings.Contains(blendKernel, "__kernel void blend_bug(") {
		t.Fatalf("written kernel differs from the shipped one: %v", err)
	}
	if again, err := WriteBlendKernel(dir); err != nil || again != path {
		t.Errorf("a second write moved the kernel: %q %v", again, err)
	}
}
