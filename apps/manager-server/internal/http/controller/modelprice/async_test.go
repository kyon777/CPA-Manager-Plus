package modelprice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/app"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	adminauthsvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/adminauth"
	pricesvc "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/service/modelprice"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestAsyncPriceHTTPSeparatesSavedAndActive(t *testing.T) {
	cfg := testutil.NewConfig(t)
	cfg.DerivedDBPath = filepath.Join(cfg.DataDir, "derived.sqlite")
	cfg.DerivedStorageMode = config.DerivedStorageSeparate
	st := testutil.NewStore(t, cfg)
	ctx := context.Background()
	if err := st.ConfigureDerivedStorage(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveModelPrices(ctx, map[string]store.ModelPrice{"base": {Prompt: 1, Source: "manual"}}); err != nil {
		t.Fatal(err)
	}
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"vendor":{"models":{"base":{"cost":{"input":5,"output":2}},"extra":{"cost":{"input":7,"output":2}}}}}`))
	}))
	defer catalog.Close()
	url := catalog.URL
	svc := pricesvc.NewMultiSourceWithModelsDev(st, &url, nil, nil)
	handler := &Handler{App: &app.Context{Config: cfg, AdminAuthService: adminauthsvc.New(cfg, st), ModelPriceService: svc}}
	request := func(method, path, body string, status int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/v0/management/model-prices"+path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+testutil.AdminKey)
		w := httptest.NewRecorder()
		handler.Handle(w, r)
		if w.Code != status {
			t.Fatalf("status=%d want=%d body=%s", w.Code, status, w.Body.String())
		}
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	initial := request("GET", "", "", 200)
	saved := request("POST", "/sync", `{"models":["base","extra"]}`, 202)
	if saved["proposal"] == nil || saved["proposal"].(map[string]any)["status"] != "pending" {
		t.Fatalf("missing pending result: %#v", saved)
	}
	if _, exists := saved["prices"].(map[string]any)["extra"]; exists {
		t.Fatal("draft leaked into active prices")
	}
	if saved["proposal"].(map[string]any)["prices"].(map[string]any)["base"].(map[string]any)["prompt"] != float64(1) {
		t.Fatal("sync overwrote manual price")
	}
	reread := request("GET", "", "", 200)
	if reread["revision"] == nil || reread["revision"] != saved["revision"] || reread["proposal"] == nil {
		t.Fatal("proposal missing after refresh")
	}
	stale, _ := json.Marshal(map[string]any{"revision": initial["revision"], "prices": map[string]any{}})
	request("PUT", "", string(stale), 409)
	discard, _ := json.Marshal(map[string]any{"revision": saved["revision"], "prices": saved["prices"]})
	final := request("PUT", "", string(discard), 200)
	if final["proposal"] != nil || len(final["prices"].(map[string]any)) != 1 {
		t.Fatalf("discard=%v", final)
	}
}
