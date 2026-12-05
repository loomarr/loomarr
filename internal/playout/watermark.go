package playout

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"os"
	"path/filepath"
)

// The VAAPI family's bug and subtitle blend kernel. The graphs that run it are assembled in
// internal/playout/ffargs; this file ships the kernel's source and puts it on disk, because
// program_opencl reads its source from a file.

// blendKernel is the VAAPI family's blend (watermark.cl), shipped inside the binary.
//
//go:embed watermark.cl
var blendKernel string

// WriteBlendKernel writes the blend kernel into dir, named by its content, and returns its path:
// program_opencl reads its source from a file. A kernel already there is left alone, so a running
// ffmpeg never reads a half-written file, and a new release's kernel never shadows an old one.
func WriteBlendKernel(dir string) (string, error) {
	sum := sha256.Sum256([]byte(blendKernel))
	path := filepath.Join(dir, "blend-bug-"+hex.EncodeToString(sum[:4])+".cl")
	if b, err := os.ReadFile(path); err == nil && string(b) == blendKernel {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".blend-bug-*")
	if err != nil {
		return "", err
	}
	if _, err := tmp.WriteString(blendKernel); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}
