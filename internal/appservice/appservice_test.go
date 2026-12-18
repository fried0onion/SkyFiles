package appservice

import (
	"encoding/json"
	"testing"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

func decodeEnvelope(t *testing.T, raw string) (bool, json.RawMessage, *apiError) {
	t.Helper()
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *apiError       `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("invalid envelope %q: %v", raw, err)
	}
	return env.OK, env.Result, env.Error
}

func TestAppInfoAndInvalidJSON(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	svc := New(layout)
	ok, result, apiErr := decodeEnvelope(t, svc.Call("app.info", ""))
	if !ok || apiErr != nil {
		t.Fatalf("app.info failed: %+v", apiErr)
	}
	var info map[string]any
	_ = json.Unmarshal(result, &info)
	if info["sessionId"] == "" || info["dataRoot"] != layout.Root || info["platform"] == nil {
		t.Fatalf("app.info = %+v", info)
	}
	ok, _, apiErr = decodeEnvelope(t, svc.Call("files.list", "{not json"))
	if ok || apiErr == nil || apiErr.Code != "invalid_request" {
		t.Fatalf("invalid JSON should fail cleanly: ok=%v err=%+v", ok, apiErr)
	}
}

func TestUninstallPlanViaService(t *testing.T) {
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	layout := paths.New(root)
	store, err := config.Open(layout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddAccount("local", "Docs", "", map[string]string{"root": t.TempDir()}, nil); err != nil {
		t.Fatal(err)
	}
	svc := New(layout)
	ok, result, apiErr := decodeEnvelope(t, svc.Call("uninstall.plan", `{"mode":"keep-settings"}`))
	if !ok || apiErr != nil {
		t.Fatalf("uninstall.plan failed: %+v", apiErr)
	}
	var plan struct {
		Root  string `json:"root"`
		Items []struct {
			Name   string `json:"name"`
			Action string `json:"action"`
		} `json:"items"`
	}
	_ = json.Unmarshal(result, &plan)
	if plan.Root != layout.Root || len(plan.Items) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
}
