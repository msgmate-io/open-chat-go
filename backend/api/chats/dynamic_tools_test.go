package chats

import (
	"errors"
	"testing"
)

func TestAttachDynamicToolSnapshotsAttachesRegisteredTools(t *testing.T) {
	requested := []string{}
	config := map[string]interface{}{
		"tools": []interface{}{"lw_email_auth_pin", "coder_bash", "unknown_tool"},
	}
	resolve := func(name string) (map[string]interface{}, bool, error) {
		requested = append(requested, name)
		if name == "lw_email_auth_pin" {
			return map[string]interface{}{"name": name}, true, nil
		}
		return nil, false, nil
	}
	if err := attachDynamicToolSnapshots(config, resolve); err != nil {
		t.Fatalf("attachDynamicToolSnapshots: %v", err)
	}
	snapshots, ok := config["dynamic_tools"].(map[string]interface{})
	if !ok {
		t.Fatalf("dynamic_tools not attached: %#v", config)
	}
	if _, ok := snapshots["lw_email_auth_pin"]; !ok {
		t.Fatalf("registered tool missing from snapshot: %#v", snapshots)
	}
	if _, ok := snapshots["coder_bash"]; ok {
		t.Fatalf("static tool must not become a dynamic snapshot: %#v", snapshots)
	}
	if len(requested) != 3 {
		t.Fatalf("resolver calls = %v, want every configured name", requested)
	}
}

func TestAttachDynamicToolSnapshotsKeepsExplicitSnapshot(t *testing.T) {
	explicit := map[string]interface{}{"name": "explicit"}
	config := map[string]interface{}{
		"tools":         []string{"lw_email_auth_pin"},
		"dynamic_tools": map[string]interface{}{"lw_email_auth_pin": explicit},
	}
	called := false
	resolve := func(string) (map[string]interface{}, bool, error) {
		called = true
		return map[string]interface{}{"name": "replacement"}, true, nil
	}
	if err := attachDynamicToolSnapshots(config, resolve); err != nil {
		t.Fatalf("attachDynamicToolSnapshots: %v", err)
	}
	if called {
		t.Fatal("an explicit snapshot must not be resolved again")
	}
	snapshots := config["dynamic_tools"].(map[string]interface{})
	if got := snapshots["lw_email_auth_pin"].(map[string]interface{})["name"]; got != "explicit" {
		t.Fatalf("explicit snapshot overwritten: %#v", got)
	}
}

func TestAttachDynamicToolSnapshotsNoToolsIsANoop(t *testing.T) {
	config := map[string]interface{}{}
	if err := attachDynamicToolSnapshots(config, func(string) (map[string]interface{}, bool, error) {
		t.Fatal("resolver must not run without configured tools")
		return nil, false, nil
	}); err != nil {
		t.Fatalf("attachDynamicToolSnapshots: %v", err)
	}
	if _, ok := config["dynamic_tools"]; ok {
		t.Fatalf("unexpected dynamic_tools: %#v", config)
	}
}

func TestAttachDynamicToolSnapshotsPropagatesResolverError(t *testing.T) {
	config := map[string]interface{}{"tools": []string{"lw_email_auth_pin"}}
	want := errors.New("database down")
	err := attachDynamicToolSnapshots(config, func(string) (map[string]interface{}, bool, error) {
		return nil, false, want
	})
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestDynamicToolTableMissingOnlyMatchesTheIntegrationTable(t *testing.T) {
	cases := []struct {
		message string
		want    bool
	}{
		{"SQL logic error: no such table: dynamic_rest_tools (1)", true},
		{`ERROR: relation "dynamic_rest_tools" does not exist`, true},
		{`ERROR: relation "dynamic_rest_tools" undefined table`, true},
		{"SQL logic error: no such table: users (1)", false},
		{"connection refused", false},
	}
	for _, test := range cases {
		if got := dynamicToolTableMissing(errors.New(test.message)); got != test.want {
			t.Errorf("dynamicToolTableMissing(%q) = %v, want %v", test.message, got, test.want)
		}
	}
	if dynamicToolTableMissing(nil) {
		t.Error("nil error must not report a missing table")
	}
}
