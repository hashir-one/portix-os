package dbmanager

import "testing"

func TestSQLiteManagerLifecycle(t *testing.T) {
	mgr := NewSQLiteManager(t.TempDir())

	if err := mgr.CreateDatabase("../bad"); err == nil {
		t.Fatal("expected traversal name rejected")
	}
	if err := mgr.CreateDatabase("test_app"); err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if _, err := mgr.RunQuery("test_app", "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT);"); err != nil {
		t.Fatalf("create table failed: %v", err)
	}
	if _, err := mgr.RunQuery("test_app", "INSERT INTO items (name) VALUES ('portix');"); err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	dbs, err := mgr.ListDatabases()
	if err != nil || len(dbs) != 1 || dbs[0].Name != "test_app" || dbs[0].Tables != 1 {
		t.Fatalf("unexpected dbs: %+v err=%v", dbs, err)
	}
	res, err := mgr.RunQuery("test_app", "SELECT id, name FROM items;")
	if err != nil || len(res.Rows) != 1 || res.Rows[0][1] != "portix" {
		t.Fatalf("unexpected query result: %+v err=%v", res, err)
	}
	if err := mgr.DropDatabase("test_app"); err != nil {
		t.Fatalf("drop failed: %v", err)
	}
}
