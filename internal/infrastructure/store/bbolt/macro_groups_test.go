package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

func TestMacroGroupsMigrateLegacyMacrosToDefaultGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		if err := meta.Put([]byte(metaSchemaVersion), []byte("3")); err != nil {
			return err
		}
		macros, err := tx.CreateBucketIfNotExists([]byte(bucketMacros))
		if err != nil {
			return err
		}
		for i, macro := range []model.Macro{
			{ID: "m1", Name: "one", Command: "pwd"},
			{ID: "m2", Name: "two", Command: "ls"},
		} {
			if err := putJSONBytes(macros, orderKey(i), macro); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	groups, err := s.MacroGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].ID != model.DefaultGroupID || groups[0].Name != model.DefaultGroupName || !groups[0].IsDefault {
		t.Fatalf("seeded macro groups = %+v", groups)
	}
	macros, err := s.Macros()
	if err != nil {
		t.Fatal(err)
	}
	if len(macros) != 2 || macros[0].ID != "m1" || macros[1].ID != "m2" {
		t.Fatalf("migrated macros = %+v", macros)
	}
	for _, macro := range macros {
		if macro.GroupID != model.DefaultGroupID {
			t.Fatalf("legacy macro group = %q, want %q", macro.GroupID, model.DefaultGroupID)
		}
	}
	if err := s.db.View(func(tx *bolt.Tx) error {
		if got := string(tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))); got != "4" {
			t.Fatalf("schema = %q, want 4", got)
		}
		if tx.Bucket([]byte(bucketMacroGroups)) == nil {
			t.Fatal("macro_groups bucket was not created")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMacroGroupDefaultProtectionAndDeletionModes(t *testing.T) {
	s, _ := openTestStore(t)
	seeded, err := s.MacroGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(seeded) != 1 || seeded[0].ID != model.DefaultGroupID || !seeded[0].IsDefault {
		t.Fatalf("seeded macro groups = %+v", seeded)
	}
	first := model.Group{ID: "mg1", Name: "first", Sort: 1}
	second := model.Group{ID: "mg2", Name: "second", Sort: 2}
	for _, group := range []model.Group{first, second} {
		if err := s.PutMacroGroup(group); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDefaultMacroGroup(first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMacroGroupWithMove(first.ID, second.ID); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("move-delete default error = %v, want ErrDefaultGroup", err)
	}
	if err := s.RemoveMacroGroupWithDelete(first.ID); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("cascade-delete default error = %v, want ErrDefaultGroup", err)
	}

	macros := []model.Macro{
		{ID: "m1", GroupID: second.ID, Name: "one", Command: "pwd"},
		{ID: "m2", GroupID: second.ID, Name: "two", Command: "ls"},
		{ID: "m3", GroupID: first.ID, Name: "three", Command: "df -h"},
	}
	if err := s.SaveMacros(macros); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMacroGroupWithMove(second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Macros()
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Macro{
		{ID: "m1", GroupID: first.ID, Name: "one", Command: "pwd"},
		{ID: "m2", GroupID: first.ID, Name: "two", Command: "ls"},
		{ID: "m3", GroupID: first.ID, Name: "three", Command: "df -h"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("macros after move = %+v, want %+v", got, want)
	}

	third := model.Group{ID: "mg3", Name: "third", Sort: 3}
	if err := s.PutMacroGroup(third); err != nil {
		t.Fatal(err)
	}
	macros = append(got, model.Macro{ID: "m4", GroupID: third.ID, Name: "four", Command: "whoami"})
	if err := s.SaveMacros(macros); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMacroGroupWithDelete(third.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.Macros()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("macros after cascade = %+v", got)
	}
	for _, macro := range got {
		if macro.GroupID == third.ID || macro.ID == "m4" {
			t.Fatalf("deleted group macro remained: %+v", got)
		}
	}
	groups, err := s.MacroGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group.ID == third.ID || group.ID == second.ID {
			t.Fatalf("deleted macro group remained: %+v", groups)
		}
	}
}

func TestMacroDefaultGroupPersistsAndDeletedBuiltinIsNotResurrected(t *testing.T) {
	s, path := openTestStore(t)
	custom := model.Group{ID: "mg-custom", Name: "custom", Sort: 1}
	if err := s.PutMacroGroup(custom); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultMacroGroup(custom.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMacroGroupWithMove(model.DefaultGroupID, custom.ID); err != nil {
		t.Fatalf("deleting non-default seeded macro group: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	groups, err := reopened.MacroGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			t.Fatalf("deleted built-in macro group was resurrected: %+v", groups)
		}
		if group.ID == custom.ID && !group.IsDefault {
			t.Fatalf("custom macro default changed after reopen: %+v", group)
		}
	}
}
