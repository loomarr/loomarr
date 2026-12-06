package releaseverify

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var exactNodeVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// VerifyDockerfileNodePin requires every node image stage in the Dockerfile to carry the exact Node
// version in .node-version. CI's setup-node steps read that file, while the image build names its
// own tag, and Renovate leaves the Dockerfile's node image alone, so this check is what keeps the
// release image on the Node the gates tested.
func VerifyDockerfileNodePin(root string) error {
	data, err := os.ReadFile(filepath.Join(root, ".node-version"))
	if err != nil {
		return fmt.Errorf("read .node-version: %w", err)
	}
	pin := strings.TrimSpace(string(data))
	if !exactNodeVersion.MatchString(pin) {
		return fmt.Errorf(".node-version %q is not an exact major.minor.patch version", pin)
	}
	dockerfile, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		return fmt.Errorf("read Dockerfile: %w", err)
	}
	stages := 0
	for _, instruction := range dockerfileInstructions(string(dockerfile)) {
		image, ok := dockerfileFromImage(instruction)
		if !ok || !isNodeImage(image) {
			continue
		}
		stages++
		reference, _, _ := strings.Cut(image, "@")
		_, tag, tagged := strings.Cut(reference, ":")
		if !tagged || tag == "" {
			return fmt.Errorf("dockerfile image %q names no Node version tag", image)
		}
		version, _, _ := strings.Cut(tag, "-")
		if version != pin {
			return fmt.Errorf("dockerfile image %q is Node %s, but .node-version pins %s", image, version, pin)
		}
	}
	if stages == 0 {
		return fmt.Errorf("dockerfile has no node image stage")
	}
	return nil
}

// isNodeImage reports whether an image reference names Docker Hub's official node image, spelled
// bare (`node:26`), under its library namespace (`library/node:26`) or with the registry host
// (`docker.io/library/node:26`).
func isNodeImage(image string) bool {
	name, _, _ := strings.Cut(image, "@")
	name, _, _ = strings.Cut(name, ":")
	name = strings.TrimPrefix(name, "docker.io/")
	name = strings.TrimPrefix(name, "index.docker.io/")
	name = strings.TrimPrefix(name, "library/")
	return name == "node"
}

// dockerfileFromImage returns the image reference of a FROM instruction, skipping its flags.
func dockerfileFromImage(instruction string) (string, bool) {
	fields := strings.Fields(instruction)
	if len(fields) < 2 || !strings.EqualFold(fields[0], "FROM") {
		return "", false
	}
	for _, field := range fields[1:] {
		if !strings.HasPrefix(field, "--") {
			return field, true
		}
	}
	return "", false
}
