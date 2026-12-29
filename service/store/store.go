// Copyright (c) 2022-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"errors"
)

var (
	ErrNotFound = errors.New("error: not found")
	ErrEmptyKey = errors.New("error: empty key")
	ErrConflict = errors.New("error: conflict")
	// ErrLocked is returned by New when another process has the store open.
	ErrLocked = errors.New("error: store is locked by another process")
)

type Store interface {
	Put(key, value string) error
	Set(key, value string) error
	Get(key string) (string, error)
	Delete(key string) error
	// Check reads every entry in the store and returns how many there are.
	// It returns an error if any entry cannot be read, which means the
	// store is corrupt or incomplete.
	Check() (int, error)
	Close() error
}

func New(dataSource string) (Store, error) {
	return newBitcaskStore(dataSource)
}
