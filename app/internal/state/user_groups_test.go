package state

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestSaveUserGroupsTransaction(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UpsertGroup(Group{Name: "family"}); err != nil {
		t.Fatal(err)
	}
	u := User{Name: "alex"}
	managed := map[string]bool{"family": true, "missing": true}
	if err := s.SaveUserGroups(u, []string{"family", "unmanaged"}, managed); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUserGroups(u, []string{"missing"}, managed); err == nil {
		t.Fatal("foreign key error expected")
	}
	groups, err := s.ListUserGroups(u.Name)
	if err != nil || !reflect.DeepEqual(groups, []string{"family"}) {
		t.Fatalf("old groups not preserved: %v, %v", groups, err)
	}
	if err := s.SaveUserGroups(User{Name: "new"}, []string{"missing"}, managed); err == nil {
		t.Fatal("foreign key error expected")
	}
	users, err := s.ListUsers()
	if err != nil || len(users) != 1 || users[0].Name != u.Name {
		t.Fatalf("failed transaction left a user: %v, %v", users, err)
	}
}
