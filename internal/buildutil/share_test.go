package buildutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseShareRO(t *testing.T) {
	base := t.TempDir()
	dirWithSpace := filepath.Join(base, "Epic Games")
	require.NoError(t, os.Mkdir(dirWithSpace, 0o755))
	resolvedSpace, err := filepath.EvalSymlinks(dirWithSpace)
	require.NoError(t, err)

	dir2 := filepath.Join(base, "dir2")
	require.NoError(t, os.Mkdir(dir2, 0o755))
	resolved2, err := filepath.EvalSymlinks(dir2)
	require.NoError(t, err)

	regularFile := filepath.Join(base, "file.txt")
	require.NoError(t, os.WriteFile(regularFile, []byte("x"), 0o600))

	symlinkDir := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(dir2, symlinkDir))

	t.Run("empty", func(t *testing.T) {
		got, err := ParseShareRO(nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("valid paths including spaces", func(t *testing.T) {
		got, err := ParseShareRO([]string{dirWithSpace + ":ue", dir2 + ":extra_1.0-a"})
		require.NoError(t, err)
		assert.Equal(t, []ShareSpec{
			{HostPath: resolvedSpace, Tag: "ue"},
			{HostPath: resolved2, Tag: "extra_1.0-a"},
		}, got)
	})

	t.Run("too many shares", func(t *testing.T) {
		_, err := ParseShareRO([]string{dir2 + ":a", dir2 + ":b", dir2 + ":c", dir2 + ":d"})
		assert.ErrorContains(t, err, "at most 3")
	})

	t.Run("missing colon or empty side", func(t *testing.T) {
		for _, bad := range []string{dir2, ":ue", dir2 + ":"} {
			_, err := ParseShareRO([]string{bad})
			assert.ErrorContains(t, err, "<hostPath>:<tag>")
		}
	})

	t.Run("invalid tags", func(t *testing.T) {
		for _, tag := range []string{".", "..", "a/b", "has space", "a:b"} {
			_, err := ParseShareRO([]string{dir2 + ":" + tag})
			assert.Error(t, err)
		}
	})

	t.Run("duplicate tag", func(t *testing.T) {
		_, err := ParseShareRO([]string{dirWithSpace + ":ue", dir2 + ":ue"})
		assert.ErrorContains(t, err, "duplicate tag")
	})

	t.Run("relative path", func(t *testing.T) {
		_, err := ParseShareRO([]string{"relative/path:ue"})
		assert.ErrorContains(t, err, "must be absolute")
	})

	t.Run("parent traversal", func(t *testing.T) {
		_, err := ParseShareRO([]string{dir2 + "/../dir2:ue"})
		assert.ErrorContains(t, err, "..")
	})

	t.Run("root directory refused", func(t *testing.T) {
		_, err := ParseShareRO([]string{"/:root"})
		assert.ErrorContains(t, err, "root directory")
	})

	t.Run("symlink refused", func(t *testing.T) {
		_, err := ParseShareRO([]string{symlinkDir + ":ue"})
		assert.ErrorContains(t, err, "symlink")
	})

	t.Run("regular file refused", func(t *testing.T) {
		_, err := ParseShareRO([]string{regularFile + ":ue"})
		assert.ErrorContains(t, err, "not a directory")
	})

	t.Run("missing directory refused", func(t *testing.T) {
		_, err := ParseShareRO([]string{filepath.Join(base, "missing") + ":ue"})
		assert.Error(t, err)
	})
}
