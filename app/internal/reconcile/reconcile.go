package reconcile

import (
	"errors"
	"fmt"

	"github.com/florianibach/samba-admin-ui/internal/samba"
	"github.com/florianibach/samba-admin-ui/internal/state"
)

type Result struct {
	Actions []string
}

// Apply restores independent records even when one entry cannot be reconciled.
func Apply(store *state.Store) (*Result, error) {
	res := &Result{}
	groups, err := store.ListGroups()
	if err != nil {
		return res, err
	}
	users, err := store.ListUsers()
	if err != nil {
		return res, err
	}
	memberships, err := store.ListMemberships()
	if err != nil {
		return res, err
	}
	var failures []error
	failedGroups, failedUsers := map[string]bool{}, map[string]bool{}
	for _, group := range groups {
		if err := ensureGroup(store, res, group); err != nil {
			failures = append(failures, fmt.Errorf("restore group %s: %w", group.Name, err))
			failedGroups[group.Name] = true
		}
	}
	for _, user := range users {
		if err := ensureUser(store, res, user); err != nil {
			failures = append(failures, fmt.Errorf("restore user %s: %w", user.Name, err))
			failedUsers[user.Name] = true
		}
	}
	for _, membership := range memberships {
		if failedGroups[membership.Group] || failedUsers[membership.User] {
			continue
		}
		present, err := samba.IsUserInGroup(membership.User, membership.Group)
		if err == nil && !present {
			err = samba.AddUserToGroup(membership.User, membership.Group)
			if err == nil {
				res.Actions = append(res.Actions, "add "+membership.User+" to "+membership.Group)
			}
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("restore membership %s in %s: %w", membership.User, membership.Group, err))
		}
	}
	return res, errors.Join(failures...)
}

func ensureGroup(store *state.Store, res *Result, group state.Group) error {
	if !samba.LinuxGroupExists(group.Name) {
		if err := samba.CreateLinuxGroup(group.Name, group.GID); err != nil {
			return err
		}
		res.Actions = append(res.Actions, "create group "+group.Name)
	}
	gid, err := samba.GetLinuxGroupGID(group.Name)
	if err != nil {
		return err
	}
	if group.GID != nil {
		if *group.GID != *gid {
			return fmt.Errorf("Linux GID %d differs from stored GID %d", *gid, *group.GID)
		}
		return nil
	}
	return store.UpdateGroupGID(group.Name, *gid)
}

func ensureUser(store *state.Store, res *Result, user state.User) error {
	if !samba.LinuxUserExists(user.Name) {
		if err := samba.CreateLinuxUser(user.Name, user.UID, user.GID); err != nil {
			return err
		}
		res.Actions = append(res.Actions, "create user "+user.Name)
	}
	uid, gid, err := samba.GetLinuxUserUIDGID(user.Name)
	if err != nil {
		return err
	}
	if uid < 1000 || user.Name == "nobody" {
		return fmt.Errorf("not a manageable Linux user")
	}
	if (user.UID != nil && *user.UID != uid) || (user.GID != nil && *user.GID != gid) {
		return fmt.Errorf("Linux UID/GID differs from stored UID/GID")
	}
	if user.UID == nil || user.GID == nil {
		return store.UpdateUserIDs(user.Name, uid, gid)
	}
	return nil
}
