package buildutil

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxShareRO bounds how many host directories may be shared read-only with a build VM.
const MaxShareRO = 3

var shareTagRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ShareSpec is a validated read-only VirtioFS host directory share.
type ShareSpec struct {
	HostPath string // symlink-resolved absolute host directory path
	Tag      string // directory name under /Volumes/My Shared Files
}

// ParseShareRO validates --share-ro <hostPath>:<tag> flags.
// Each hostPath must be an absolute path to an existing directory (not "/", not a symlink,
// no ".." segments). Each tag must be unique and match [A-Za-z0-9._-]+ (not "." or "..").
func ParseShareRO(specs []string) ([]ShareSpec, error) {
	if len(specs) > MaxShareRO {
		return nil, fmt.Errorf("at most %d directories can be shared with --share-ro", MaxShareRO)
	}
	seen := make(map[string]bool, len(specs))
	out := make([]ShareSpec, 0, len(specs))
	for _, spec := range specs {
		idx := strings.LastIndex(spec, ":")
		if idx <= 0 || idx == len(spec)-1 {
			return nil, fmt.Errorf("--share-ro %q must be <hostPath>:<tag>", spec)
		}
		rawPath, tag := spec[:idx], spec[idx+1:]
		if tag == "." || tag == ".." || !shareTagRe.MatchString(tag) {
			return nil, fmt.Errorf("--share-ro %q: invalid tag %q", spec, tag)
		}
		if seen[tag] {
			return nil, fmt.Errorf("--share-ro: duplicate tag %q", tag)
		}
		seen[tag] = true

		if !filepath.IsAbs(rawPath) {
			return nil, fmt.Errorf("--share-ro %q: host path must be absolute", spec)
		}
		for _, part := range strings.Split(rawPath, string(filepath.Separator)) {
			if part == ".." {
				return nil, fmt.Errorf("--share-ro %q: '..' is not allowed", spec)
			}
		}
		clean := filepath.Clean(rawPath)
		if clean == string(filepath.Separator) {
			return nil, fmt.Errorf("--share-ro %q: sharing root directory is not allowed", spec)
		}
		fi, err := os.Lstat(clean)
		if err != nil {
			return nil, fmt.Errorf("--share-ro %q: %w", spec, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("--share-ro %q: host path %q is a symlink", spec, clean)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("--share-ro %q: host path %q is not a directory", spec, clean)
		}
		resolved, err := filepath.EvalSymlinks(clean)
		if err != nil {
			return nil, fmt.Errorf("--share-ro %q: %w", spec, err)
		}
		rfi, err := os.Lstat(resolved)
		if err != nil {
			return nil, fmt.Errorf("--share-ro %q: %w", spec, err)
		}
		if !rfi.IsDir() {
			return nil, fmt.Errorf("--share-ro %q: resolved path %q is not a directory", spec, resolved)
		}
		out = append(out, ShareSpec{HostPath: resolved, Tag: tag})
	}
	return out, nil
}
