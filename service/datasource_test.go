// Copyright (c) 2022-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package service

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mattermost/rtcd/service/store"

	"github.com/mattermost/mattermost/server/public/shared/mlog"
	"github.com/stretchr/testify/require"
)

func TestPrepareDataSource(t *testing.T) {
	log := mlog.CreateConsoleTestLogger(t)

	t.Run("creates missing directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "b")
		require.NoError(t, doPrepareDataSource(dir, "/nonexistent/default", filepath.Join(t.TempDir(), "legacy"), log))
		info, err := os.Stat(dir)
		require.NoError(t, err)
		require.True(t, info.IsDir())
		require.Equal(t, os.FileMode(0700), info.Mode().Perm())
	})

	t.Run("unwritable parent fails with actionable error", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission checks do not apply")
		}
		parent := t.TempDir()
		require.NoError(t, os.Chmod(parent, 0500))
		defer func() { _ = os.Chmod(parent, 0700) }()

		dir := filepath.Join(parent, "rtcd")
		err := doPrepareDataSource(dir, "/nonexistent/default", filepath.Join(t.TempDir(), "legacy"), log)
		require.Error(t, err)
		require.ErrorIs(t, err, os.ErrPermission)
		require.Contains(t, err.Error(), "sudo mkdir -p "+dir)
		require.Contains(t, err.Error(), "RTCD_STORE_DATASOURCE")
	})

	t.Run("default data source migrates legacy store", func(t *testing.T) {
		legacy := makeStore(t, filepath.Join(t.TempDir(), "legacy"), "clientA", "secretA")
		dir := filepath.Join(t.TempDir(), "rtcd")
		require.NoError(t, doPrepareDataSource(dir, dir, legacy, log))

		s, err := store.New(dir)
		require.NoError(t, err)
		defer s.Close()
		val, err := s.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "secretA", val)

		// The legacy store is left in place.
		hasStore, err := dirHasStore(legacy)
		require.NoError(t, err)
		require.True(t, hasStore)
	})

	t.Run("default data source with existing store is not overwritten", func(t *testing.T) {
		legacy := makeStore(t, filepath.Join(t.TempDir(), "legacy"), "clientA", "legacySecret")
		dir := makeStore(t, filepath.Join(t.TempDir(), "rtcd"), "clientA", "currentSecret")
		require.NoError(t, doPrepareDataSource(dir, dir, legacy, log))

		s, err := store.New(dir)
		require.NoError(t, err)
		defer s.Close()
		val, err := s.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "currentSecret", val)
	})

	t.Run("default data source without legacy store starts empty", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "rtcd")
		require.NoError(t, doPrepareDataSource(dir, dir, filepath.Join(t.TempDir(), "legacy"), log))
		hasStore, err := dirHasStore(dir)
		require.NoError(t, err)
		require.False(t, hasStore)
	})

	t.Run("non-default data source is not migrated", func(t *testing.T) {
		legacy := makeStore(t, filepath.Join(t.TempDir(), "legacy"), "clientA", "secretA")
		dir := filepath.Join(t.TempDir(), "rtcd")
		require.NoError(t, doPrepareDataSource(dir, "/nonexistent/default", legacy, log))
		hasStore, err := dirHasStore(dir)
		require.NoError(t, err)
		require.False(t, hasStore)
	})
}

func TestDirHasStore(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		hasStore, err := dirHasStore(filepath.Join(t.TempDir(), "missing"))
		require.NoError(t, err)
		require.False(t, hasStore)
	})

	t.Run("empty", func(t *testing.T) {
		hasStore, err := dirHasStore(t.TempDir())
		require.NoError(t, err)
		require.False(t, hasStore)
	})

	t.Run("lock file only", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, storeLockFile), nil, 0600))
		hasStore, err := dirHasStore(dir)
		require.NoError(t, err)
		require.False(t, hasStore)
	})

	t.Run("store", func(t *testing.T) {
		dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "k", "v")
		hasStore, err := dirHasStore(dir)
		require.NoError(t, err)
		require.True(t, hasStore)
	})
}

func TestCopyStore(t *testing.T) {
	t.Run("copied store is readable", func(t *testing.T) {
		src := makeStore(t, filepath.Join(t.TempDir(), "src"), "clientA", "secretA")
		dst := t.TempDir()
		require.NoError(t, copyStore(src, dst))

		_, err := os.Stat(filepath.Join(dst, storeLockFile))
		require.ErrorIs(t, err, os.ErrNotExist)

		s, err := store.New(dst)
		require.NoError(t, err)
		defer s.Close()
		val, err := s.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "secretA", val)
	})

	t.Run("failure leaves no partial store", func(t *testing.T) {
		src := makeStore(t, filepath.Join(t.TempDir(), "src"), "clientA", "secretA")
		dst := t.TempDir()
		entries, err := os.ReadDir(src)
		require.NoError(t, err)
		// Pre-create the last copied file so that copying it fails.
		var last string
		for _, e := range entries {
			if e.Type().IsRegular() && e.Name() != storeLockFile {
				last = e.Name()
			}
		}
		require.NotEmpty(t, last)
		require.NoError(t, os.WriteFile(filepath.Join(dst, last), nil, 0600))

		require.Error(t, copyStore(src, dst))

		// Only the pre-existing file remains: copied files were removed and
		// the file the copy did not create was left alone.
		entries, err = os.ReadDir(dst)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, last, entries[0].Name())
	})
}

func TestIsTempPath(t *testing.T) {
	require.True(t, isTempPath("/tmp"))
	require.True(t, isTempPath("/tmp/rtcd_db"))
	require.True(t, isTempPath("/tmp/../tmp/rtcd_db"))
	require.True(t, isTempPath(filepath.Join(os.TempDir(), "x")))
	require.False(t, isTempPath("/tmpfoo/rtcd_db"))
	require.False(t, isTempPath("/var/lib/rtcd"))
	require.False(t, isTempPath("/opt/rtcd/data/db"))
}

func makeStore(t *testing.T, dir string, key, value string) string {
	t.Helper()
	s, err := store.New(dir)
	require.NoError(t, err)
	require.NoError(t, s.Set(key, value))
	require.NoError(t, s.Close())
	return dir
}
