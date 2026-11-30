// market_test.go — 市场目录端点（M2-9）测试：hub 静态清单 → 前端契约形状。
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"

	goruntime "runtime"
)

// serveMarketHub 模拟 hub 的三份静态清单（根 + 服务 + 产品）。
func serveMarketHub(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/market/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema":1,"generatedAt":"2026-11-20T07:00:00Z",` +
			`"domains":{"services":{"index":"services/index.json"},"products":{"index":"products/index.json"}}}`))
	})
	svcIdx := &pack.ServicesIndex{Schema: 1, GeneratedAt: time.Now().UTC(), Packages: []pack.IndexEntry{
		{Name: "demo", Version: "1.0.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
			URL: "demo/demo-1.0.0.cairnpkg", Sha256: "x", DisplayName: "演示服务",
			ReleasedAt: time.Now()},
		{Name: "demo", Version: "1.1.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
			URL: "demo/demo-1.1.0.cairnpkg", Sha256: "x",
			DisplayName: "演示服务", Author: "cairn", Tags: []string{"iot"}, Deps: []string{"nats"}},
		{Name: "other-os", Version: "1.0.0", Os: "otheros", Arch: "otherarch", URL: "x", Sha256: "x"},
	}}
	mux.HandleFunc("/v1/market/services/index.json", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(svcIdx)
		_, _ = w.Write(raw)
	})
	prodIdx := &pack.ProductsIndex{Schema: 1, GeneratedAt: time.Now().UTC(), Products: []pack.ProductEntry{
		{Name: "energy-suite", Version: "1.0.0", URL: "energy-suite/energy-suite-1.0.0.cairnproduct",
			Sha256: "x", DisplayName: "能源套件",
			Services: []pack.ProductServiceRef{{Name: "demo", Version: "1.1.0"}}},
	}}
	mux.HandleFunc("/v1/market/products/index.json", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(prodIdx)
		_, _ = w.Write(raw)
	})
	return httptest.NewServer(mux)
}

func TestMarketEndpoints(t *testing.T) {
	hub := serveMarketHub(t)
	defer hub.Close()
	s := newTestServer(t)

	// 未配置远程服务器 → 409。
	rec := httptest.NewRecorder()
	s.MarketCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/market/catalog", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("未配置应 409，实际 %d", rec.Code)
	}

	// 配置 hub → 目录：分组取最新 + 平台过滤 + 字段映射。
	cfg := s.Settings.Get()
	cfg.OTA.ServerURL = hub.URL
	if err := s.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.MarketCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/market/catalog", nil))
	var resp struct {
		Code int                  `json:"code"`
		Data []marketCatalogEntry `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != 0 || len(resp.Data) != 1 {
		t.Fatalf("目录应 1 条（同名分组 + 平台过滤），实际 code=%d len=%d", resp.Code, len(resp.Data))
	}
	e := resp.Data[0]
	if e.Name != "demo" || e.Version != "1.1.0" {
		t.Fatalf("应取最新版 1.1.0，实际 %s@%s", e.Name, e.Version)
	}
	if e.ServiceType != "native" || e.Display != "演示服务" || e.DisplayName != "演示服务" {
		t.Fatalf("展示字段映射不符: %+v", e)
	}
	if len(e.Deps) != 1 || e.Deps[0] != "nats" || len(e.Tags) != 1 {
		t.Fatalf("依赖/标签不符: %+v", e)
	}

	// 产品套件：形状与服务引用。
	rec = httptest.NewRecorder()
	s.MarketProducts(rec, httptest.NewRequest(http.MethodGet, "/api/market/products", nil))
	var presp struct {
		Code int             `json:"code"`
		Data []marketProduct `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &presp); err != nil {
		t.Fatal(err)
	}
	if presp.Code != 0 || len(presp.Data) != 1 {
		t.Fatalf("产品应 1 条，实际 code=%d len=%d", presp.Code, len(presp.Data))
	}
	p := presp.Data[0]
	if p.Name != "energy-suite" || len(p.Services) != 1 || p.Services[0].Name != "demo" || p.Services[0].Version != "1.1.0" {
		t.Fatalf("产品条目不符: %+v", p)
	}

	// 不可达 → 502（前端呈现错误态 + 重试）。
	cfg.OTA.ServerURL = "http://127.0.0.1:1"
	if err := s.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	s.MarketCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/market/catalog", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("不可达应 502，实际 %d", rec.Code)
	}
}
