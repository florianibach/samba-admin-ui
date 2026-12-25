package main

import (
	"errors"
	"fmt"

	"github.com/florianibach/samba-admin-ui/internal/samba"
	"github.com/florianibach/samba-admin-ui/internal/state"
)

func persistAfter(apply, persist, undo func() error) error {
	if err := apply(); err != nil {
		return err
	}
	if err := persist(); err != nil {
		if undoErr := undo(); undoErr != nil {
			return errors.Join(err, fmt.Errorf("rollback failed: %w", undoErr))
		}
		return err
	}
	return nil
}

func (a *App) createAccount(name, password string, uid, gid *int) error {
	created := !samba.LinuxUserExists(name)
	if created {
		if err := samba.CreateLinuxUser(name, uid, gid); err != nil {
			return err
		}
	}
	cleanup := func() error {
		if created {
			return samba.DeleteLinuxUser(name)
		}
		return nil
	}
	actualUID, actualGID, err := samba.GetLinuxUserUIDGID(name)
	if err != nil {
		return errors.Join(err, cleanup())
	}
	if actualUID < 1000 || name == "nobody" || (uid != nil && *uid != actualUID) || (gid != nil && *gid != actualGID) {
		return errors.Join(fmt.Errorf("Linux account is not manageable or does not match the requested UID/GID"), cleanup())
	}
	if err := samba.CreateSambaUser(name, password); err != nil {
		return errors.Join(err, cleanup())
	}
	if err := a.store.UpsertUser(state.User{Name: name, UID: &actualUID, GID: &actualGID}); err != nil {
		return errors.Join(err, samba.DeleteSambaUser(name), cleanup())
	}
	return nil
}

func (a *App) createGroup(name string, gid *int) error {
	if samba.LinuxGroupExists(name) {
		return fmt.Errorf("Linux group already exists; refusing to take ownership of it")
	}
	return persistAfter(
		func() error { return samba.CreateLinuxGroup(name, gid) },
		func() error {
			actualGID, err := samba.GetLinuxGroupGID(name)
			if err != nil {
				return err
			}
			return a.store.UpsertGroup(state.Group{Name: name, GID: actualGID})
		},
		func() error { return samba.DeleteLinuxGroup(name) },
	)
}
