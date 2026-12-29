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

		// The legacy store is renamed so that it is not imported again.
		_, err = os.Stat(legacy)
		require.ErrorIs(t, err, os.ErrNotExist)
		matches, err := filepath.Glob(legacy + ".migrated-*")
		require.NoError(t, err)
		require.Len(t, matches, 1)
		hasStore, err := dirHasStore(matches[0])
		require.NoError(t, err)
		require.True(t, hasStore)
	})

	t.Run("legacy store in use by another process is not migrated", func(t *testing.T) {
		legacy := makeStore(t, filepath.Join(t.TempDir(), "legacy"), "clientA", "secretA")
		held, err := store.New(legacy)
		require.NoError(t, err)
		defer held.Close()

		dir := filepath.Join(t.TempDir(), "rtcd")
		err = doPrepareDataSource(dir, dir, legacy, log)
		require.Error(t, err)
		require.ErrorIs(t, err, store.ErrLocked)
		require.Contains(t, err.Error(), "older rtcd instance")
		require.Contains(t, err.Error(), "Nothing was copied or modified")

		// Nothing was copied and the legacy store was not renamed.
		hasStore, err := dirHasStore(dir)
		require.NoError(t, err)
		require.False(t, hasStore)
		val, err := held.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "secretA", val)
		_, err = os.Stat(legacy)
		require.NoError(t, err)
	})

	t.Run("corrupt migrated store can be recovered by moving it aside", func(t *testing.T) {
		legacy := makeStore(t, filepath.Join(t.TempDir(), "legacy"), "clientA", "secretA")
		require.NoError(t, os.Truncate(filepath.Join(legacy, "config.json"), 0))
		dir := filepath.Join(t.TempDir(), "rtcd")

		require.NoError(t, doPrepareDataSource(dir, dir, legacy, log))
		_, err := openStore(dir, log)
		require.Error(t, err)
		require.Contains(t, err.Error(), "is corrupt or incomplete")

		// Follow the recovery instructions.
		require.NoError(t, os.Rename(dir, dir+".bak"))

		require.NoError(t, doPrepareDataSource(dir, dir, legacy, log))
		st, err := openStore(dir, log)
		require.NoError(t, err)
		defer st.Close()
		n, err := st.Check()
		require.NoError(t, err)
		require.Zero(t, n)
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

	t.Run("relative path inside temp directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		require.True(t, isTempPath("db"))
	})
}

func makeStore(t *testing.T, dir string, key, value string) string {
	t.Helper()
	s, err := store.New(dir)
	require.NoError(t, err)
	require.NoError(t, s.Set(key, value))
	require.NoError(t, s.Close())
	return dir
}

func TestOpenStore(t *testing.T) {
	log := mlog.CreateConsoleTestLogger(t)

	t.Run("new store", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "db")
		require.NoError(t, os.MkdirAll(dir, 0700))
		st, err := openStore(dir, log)
		require.NoError(t, err)
		require.NoError(t, st.Close())
	})

	t.Run("healthy store", func(t *testing.T) {
		dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "clientA", "secretA")
		st, err := openStore(dir, log)
		require.NoError(t, err)
		defer st.Close()
		val, err := st.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "secretA", val)
	})

	t.Run("existing store with no entries", func(t *testing.T) {
		dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "clientA", "secretA")
		require.NoError(t, os.Truncate(filepath.Join(dir, "index"), 0))
		st, err := openStore(dir, log)
		require.NoError(t, err)
		defer st.Close()
		n, err := st.Check()
		require.NoError(t, err)
		require.Zero(t, n)
	})

	corruptCases := []struct {
		name    string
		corrupt func(t *testing.T, dir string)
	}{
		{
			// The store cannot be opened.
			name: "empty config file",
			corrupt: func(t *testing.T, dir string) {
				require.NoError(t, os.Truncate(filepath.Join(dir, "config.json"), 0))
			},
		},
		{
			name: "empty meta file",
			corrupt: func(t *testing.T, dir string) {
				require.NoError(t, os.Truncate(filepath.Join(dir, "meta.json"), 0))
			},
		},
		{
			name: "garbage index",
			corrupt: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "index"), []byte("garbage"), 0600))
			},
		},
		{
			// The store opens but its entries cannot be read.
			name: "empty data file",
			corrupt: func(t *testing.T, dir string) {
				require.NoError(t, os.Truncate(filepath.Join(dir, "000000000.data"), 0))
			},
		},
		{
			name: "missing data file",
			corrupt: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "000000000.data")))
			},
		},
	}

	for _, tc := range corruptCases {
		t.Run("corrupt store: "+tc.name, func(t *testing.T) {
			dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "clientA", "secretA")
			tc.corrupt(t, dir)
			st, err := openStore(dir, log)
			require.Error(t, err)
			require.Nil(t, st)
			require.Contains(t, err.Error(), "is corrupt or incomplete")
			require.Contains(t, err.Error(), "mv "+dir+" "+dir+".bak")
			require.Contains(t, err.Error(), "allow_self_registration")
		})
	}

	t.Run("store in use by another process reports lock, not corruption", func(t *testing.T) {
		dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "clientA", "secretA")
		st, err := openStore(dir, log)
		require.NoError(t, err)
		defer st.Close()

		_, err = openStore(dir, log)
		require.Error(t, err)
		require.ErrorIs(t, err, store.ErrLocked)
		require.Contains(t, err.Error(), "is in use")
		require.NotContains(t, err.Error(), "corrupt")
		require.NotContains(t, err.Error(), "mv ")

		// The store is untouched.
		val, err := st.Get("clientA")
		require.NoError(t, err)
		require.Equal(t, "secretA", val)
	})

	t.Run("unreadable existing store reports permissions, not corruption", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission checks do not apply")
		}
		dir := makeStore(t, filepath.Join(t.TempDir(), "db"), "clientA", "secretA")
		require.NoError(t, os.Chmod(filepath.Join(dir, "config.json"), 0000))
		defer func() { _ = os.Chmod(filepath.Join(dir, "config.json"), 0600) }()
		_, err := openStore(dir, log)
		require.Error(t, err)
		require.ErrorIs(t, err, os.ErrPermission)
		require.NotContains(t, err.Error(), "corrupt")
		require.Contains(t, err.Error(), "sudo chown")
	})
}
