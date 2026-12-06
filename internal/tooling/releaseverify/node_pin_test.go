package releaseverify

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const nodePinDockerfileFixture = `# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:26.14.0-bookworm-slim@sha256:aaaa AS fe
RUN true
FROM golang:1.27-bookworm@sha256:bbbb AS build
FROM node:26.14.0-bookworm-slim@sha256:aaaa AS node-runtime
FROM debian:stable-slim@sha256:cccc
COPY --from=node-runtime /usr/local/bin/node /usr/local/bin/node
`

func TestRepositoryDockerfileNodeMatchesNodeVersion(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(source), "..", "..", "..")
	if err := VerifyDockerfileNodePin(root); err != nil {
		t.Fatalf("repository Dockerfile node pin: %v", err)
	}
}

func TestVerifyDockerfileNodePinRejectsDrift(t *testing.T) {
	cases := []struct {
		name        string
		nodeVersion string
		dockerfile  string
		want        string
	}{
		{name: "matching", nodeVersion: "26.14.0\n", dockerfile: nodePinDockerfileFixture},
		{
			name:        "build stage drifts",
			nodeVersion: "26.14.0\n",
			dockerfile:  strings.Replace(nodePinDockerfileFixture, "node:26.14.0-bookworm-slim@sha256:aaaa AS fe", "node:26.13.1-bookworm-slim@sha256:aaaa AS fe", 1),
			want:        `"node:26.13.1-bookworm-slim@sha256:aaaa" is Node 26.13.1, but .node-version pins 26.14.0`,
		},
		{
			name:        "runtime stage drifts",
			nodeVersion: "26.14.0\n",
			dockerfile:  strings.Replace(nodePinDockerfileFixture, "node:26.14.0-bookworm-slim@sha256:aaaa AS node-runtime", "node:22-bookworm-slim@sha256:aaaa AS node-runtime", 1),
			want:        `"node:22-bookworm-slim@sha256:aaaa" is Node 22, but .node-version pins 26.14.0`,
		},
		{
			name:        "registry-qualified runtime stage drifts",
			nodeVersion: "26.14.0\n",
			dockerfile:  strings.Replace(nodePinDockerfileFixture, "node:26.14.0-bookworm-slim@sha256:aaaa AS node-runtime", "docker.io/library/node:22-bookworm-slim AS node-runtime", 1),
			want:        `"docker.io/library/node:22-bookworm-slim" is Node 22, but .node-version pins 26.14.0`,
		},
		{
			name:        "library-namespaced runtime stage drifts",
			nodeVersion: "26.14.0\n",
			dockerfile:  strings.Replace(nodePinDockerfileFixture, "node:26.14.0-bookworm-slim@sha256:aaaa AS node-runtime", "library/node:22 AS node-runtime", 1),
			want:        `"library/node:22" is Node 22, but .node-version pins 26.14.0`,
		},
		{
			name:        "pin moves without the Dockerfile",
			nodeVersion: "26.15.0\n",
			dockerfile:  nodePinDockerfileFixture,
			want:        "is Node 26.14.0, but .node-version pins 26.15.0",
		},
		{
			name:        "no node stage",
			nodeVersion: "26.14.0\n",
			dockerfile:  "FROM debian:stable-slim@sha256:cccc\n",
			want:        "dockerfile has no node image stage",
		},
		{
			name:        "untagged node stage",
			nodeVersion: "26.14.0\n",
			dockerfile:  strings.Replace(nodePinDockerfileFixture, "node:26.14.0-bookworm-slim@sha256:aaaa AS fe", "node@sha256:aaaa AS fe", 1),
			want:        `"node@sha256:aaaa" names no Node version tag`,
		},
		{
			name:        "inexact pin",
			nodeVersion: "26\n",
			dockerfile:  nodePinDockerfileFixture,
			want:        `.node-version "26" is not an exact major.minor.patch version`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeNodePinFile(t, filepath.Join(root, ".node-version"), tc.nodeVersion)
			writeNodePinFile(t, filepath.Join(root, "Dockerfile"), tc.dockerfile)
			err := VerifyDockerfileNodePin(root)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("VerifyDockerfileNodePin: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("VerifyDockerfileNodePin error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func writeNodePinFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
