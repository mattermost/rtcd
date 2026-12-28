// Copyright (c) 2022-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package service

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mattermost/rtcd/service/store"

	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// DefaultStoreDataSource is the default location of the persistent
	// data store holding registered client credentials.
	DefaultStoreDataSource = "/var/lib/rtcd"
	// legacyStoreDataSource is the default location used by older versions.
	// It is only consulted to migrate an existing store to the new default.
	legacyStoreDataSource = "/tmp/rtcd_db"
	// storeLockFile is the name of the lock file bitcask keeps in the store
	// directory. It must not be copied when migrating.
	storeLockFile = "lock"
)

// prepareDataSource makes sure the configured store directory is usable
// before the store is opened.
//
// When dataSource is the built-in default and holds no store, an existing
// store at the legacy default location is copied over so that upgrading
// does not lose registered client credentials.
//
// Any failure is returned as an error carrying the action needed to fix it:
// we deliberately never fall back to a temporary location, as a store kept
// there is silently lost on the next temp cleanup.
func prepareDataSource(dataSource string, log mlog.LoggerIFace) error {
	return doPrepareDataSource(dataSource, DefaultStoreDataSource, legacyStoreDataSource, log)
}

func doPrepareDataSource(dataSource, defaultDataSource, legacyDataSource string, log mlog.LoggerIFace) error {
	if isTempPath(dataSource) {
		log.Warn("service: data store is located in a temporary directory: it may be deleted by the OS, breaking authentication for all clients. Set store.data_source (RTCD_STORE_DATASOURCE) to a persistent location such as "+DefaultStoreDataSource,
			mlog.String("DataSource", dataSource))
	}

	if err := os.MkdirAll(dataSource, 0700); err != nil {
		return dataSourceError(dataSource, err)
	}

	if filepath.Clean(dataSource) != filepath.Clean(defaultDataSource) {
		return nil
	}

	hasStore, err := dirHasStore(dataSource)
	if err != nil {
		return dataSourceError(dataSource, err)
	}
	if hasStore {
		return nil
	}

	hasLegacy, err := dirHasStore(legacyDataSource)
	if err != nil {
		return fmt.Errorf("failed to check for a legacy data store at %s: %w", legacyDataSource, err)
	}
	if !hasLegacy {
		return nil
	}

	// Open the legacy store before copying it. This takes its lock, so a
	// store still in use by another process (e.g. an older rtcd instance) is
	// neither copied mid-write nor renamed from under it.
	legacyStore, err := store.New(legacyDataSource)
	if errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("cannot migrate legacy data store at %s to %s: %w. Another process, most likely an older rtcd instance, is still using it. Stop that process and start rtcd again. Nothing was copied or modified",
			legacyDataSource, dataSource, err)
	} else if err != nil {
		// A legacy store that can't be opened is still copied: opening the
		// copy then reports it as corrupt, with the steps to recover.
		log.Warn("service: failed to open legacy data store before migrating it", mlog.String("path", legacyDataSource), mlog.Err(err))
		legacyStore = nil
	}

	err = copyStore(legacyDataSource, dataSource)
	if legacyStore != nil {
		if cerr := legacyStore.Close(); cerr != nil {
			log.Warn("service: failed to close legacy data store", mlog.Err(cerr))
		}
	}
	if err != nil {
		return fmt.Errorf("failed to migrate legacy data store from %s to %s: %w. Copy its contents manually, or set store.data_source (RTCD_STORE_DATASOURCE) to %s", legacyDataSource, dataSource, err, legacyDataSource)
	}

	// Rename the legacy store so that it is not imported again, for example
	// after an operator moves a corrupt migrated copy aside to recover.
	migrated := legacyDataSource + ".migrated-" + time.Now().UTC().Format("20060102T150405")
	if err := os.Rename(legacyDataSource, migrated); err != nil {
		log.Warn("service: migrated data store from legacy temporary location, but failed to rename the old copy. Remove it manually: it is imported again if the data store directory is ever emptied",
			mlog.String("from", legacyDataSource), mlog.String("to", dataSource), mlog.Err(err))
		return nil
	}

	log.Warn("service: migrated data store from legacy temporary location; the old copy was renamed and can be removed once rtcd works",
		mlog.String("from", legacyDataSource), mlog.String("to", dataSource), mlog.String("oldCopy", migrated))

	return nil
}

// openStore opens the store at dataSource and verifies that every entry can
// be read. A store that exists but cannot be opened or read is reported as
// corrupt, separately from permission problems, with the steps to recover.
func openStore(dataSource string, log mlog.LoggerIFace) (store.Store, error) {
	hadStore, err := dirHasStore(dataSource)
	if err != nil {
		return nil, dataSourceError(dataSource, err)
	}

	st, err := store.New(dataSource)
	if errors.Is(err, store.ErrLocked) {
		return nil, lockedStoreError(dataSource, err)
	} else if err != nil {
		if !hadStore || errors.Is(err, fs.ErrPermission) {
			return nil, dataSourceError(dataSource, err)
		}
		return nil, corruptStoreError(dataSource, err)
	}

	n, err := st.Check()
	if err != nil {
		if cerr := st.Close(); cerr != nil {
			log.Warn("service: failed to close data store", mlog.Err(cerr))
		}
		return nil, corruptStoreError(dataSource, err)
	}

	switch {
	case !hadStore:
		log.Info("service: created new data store, clients will need to register", mlog.String("DataSource", dataSource))
	case n == 0:
		log.Warn("service: data store contains no registered clients. If clients were registered before, the store was reset or lost and they need to register again: this is automatic if api.security.allow_self_registration is enabled, otherwise register them through the admin API",
			mlog.String("DataSource", dataSource))
	default:
		log.Info("service: opened data store", mlog.String("DataSource", dataSource), mlog.Int("clients", n))
	}

	return st, nil
}

func lockedStoreError(dataSource string, err error) error {
	return fmt.Errorf("data store at %s is in use: %w. Another process, most likely another rtcd instance using the same store.data_source, has it open. Stop that process, or give each rtcd instance its own data_source. The store has not been modified",
		dataSource, err)
}

func corruptStoreError(dataSource string, err error) error {
	return fmt.Errorf("data store at %s is corrupt or incomplete: %w. Its files may have been partially deleted, for example by temporary directory cleanup. To recover, stop rtcd, move the directory aside (mv %s %s.bak) and start rtcd again to create an empty store. Clients then need to register again: this is automatic if api.security.allow_self_registration is enabled, otherwise register them through the admin API",
		dataSource, err, dataSource, dataSource)
}

func dataSourceError(dataSource string, err error) error {
	return fmt.Errorf("cannot use data store directory %s: %w. Create it and make it writable by the user running rtcd (e.g. sudo mkdir -p %s && sudo chown <rtcd-user> %s), or set store.data_source (RTCD_STORE_DATASOURCE) to a writable persistent directory",
		dataSource, err, dataSource, dataSource)
}

// isTempPath reports whether path is inside the system temporary directory.
// Relative paths are resolved against the working directory.
func isTempPath(path string) bool {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	for _, tmp := range []string{"/tmp", filepath.Clean(os.TempDir())} {
		if path == tmp || strings.HasPrefix(path, tmp+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// dirHasStore reports whether dir contains any store files. A missing
// directory is not an error.
func dirHasStore(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Type().IsRegular() && e.Name() != storeLockFile {
			return true, nil
		}
	}
	return false, nil
}

// copyStore copies the regular files of the src store into dst, skipping the
// lock file. On failure, files created by the copy are removed so that dst
// is left without a partial store.
func copyStore(src, dst string) (err error) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	var copied []string
	defer func() {
		if err != nil {
			for _, p := range copied {
				os.Remove(p)
			}
		}
	}()

	for _, e := range entries {
		if !e.Type().IsRegular() || e.Name() == storeLockFile {
			continue
		}
		dstPath := filepath.Join(dst, e.Name())
		if err := copyFile(filepath.Join(src, e.Name()), dstPath); err != nil {
			return err
		}
		copied = append(copied, dstPath)
	}

	return nil
}

// copyFile copies src to dst, which must not exist. If the copy fails after
// dst was created, dst is removed.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
