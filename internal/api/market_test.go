// market_test.go — 市场目录端点（M2-9）测试：hub 静态清单 → 前端契约形状。
package api

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/pack"

	goruntime "runtime"
)

// serveMarketHub 模拟 hub 的三份静态清单（根 + 服务 + 产品）。
// 服务清单与产品清单都带签名：平台会用设置里导入的公钥核验。返回公钥供测试导入。
func serveMarketHub(t *testing.T) (*httptest.Server, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/market/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema":1,"generatedAt":"2026-11-20T07:00:00Z",` +
			`"domains":{"services":{"index":"services/index.json"},"products":{"index":"products/index.json"}}}`))
	})
	sum := strings.Repeat("a", 64)
	svcIdx := &pack.ServicesIndex{Schema: 1, GeneratedAt: time.Now().UTC(), Packages: []pack.IndexEntry{
		{Name: "demo", Version: "1.0.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
			URL: "demo/demo-1.0.0.cairnpkg", Sha256: sum, SizeBytes: 10, DisplayName: "演示服务",
			ReleasedAt: time.Now()},
		{Name: "demo", Version: "1.1.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
			URL: "demo/demo-1.1.0.cairnpkg", Sha256: sum, SizeBytes: 11,
			DisplayName: "演示服务", Author: "cairn", Tags: []string{"iot"}, Deps: []string{"nats"}},
		{Name: "other-os", Version: "1.0.0", Os: "otheros", Arch: "otherarch", URL: "x", Sha256: "x"},
	}}
	// 平台过滤掉与本机不符的条目；那一条字段不合规，签名前先移出清单。
	valid := &pack.ServicesIndex{Schema: 1, GeneratedAt: svcIdx.GeneratedAt, Packages: svcIdx.Packages[:2]}
	signIndexForTest(t, valid, &valid.Signature, priv, "content-test")
	svcIdx = valid
	mux.HandleFunc("/v1/market/services/index.json", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(svcIdx)
		_, _ = w.Write(raw)
	})
	prodIdx := &pack.ProductsIndex{Schema: 1, GeneratedAt: time.Now().UTC(), Products: []pack.ProductEntry{
		{Name: "energy-suite", Version: "1.0.0", URL: "energy-suite/energy-suite-1.0.0.cairnproduct",
			Sha256: sum, SizeBytes: 12, DisplayName: "能源套件",
			Services: []pack.ProductServiceRef{{Name: "demo", Version: "1.1.0"}}},
	}}
	signIndexForTest(t, prodIdx, &prodIdx.Signature, priv, "content-test")
	mux.HandleFunc("/v1/market/products/index.json", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(prodIdx)
		_, _ = w.Write(raw)
	})
	return httptest.NewServer(mux), pub
}

func TestMarketEndpoints(t *testing.T) {
	hub, pub := serveMarketHub(t)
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
	cfg.OTA.ContentKeyID = "content-test"
	cfg.OTA.ContentPublicKey = base64.StdEncoding.EncodeToString(pub)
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

// TestMarketRejectsUnsignedIndex 清单没有签名、或不是用已导入公钥签的，一律拒绝：
// 被篡改的清单不能被当成可信来源。
func TestMarketRejectsUnsignedIndex(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/market/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema":1,"generatedAt":"2026-11-20T07:00:00Z","domains":{"services":{"index":"services/index.json"},"products":{"index":"products/index.json"}}}`))
	})
	sum := strings.Repeat("a", 64)
	unsigned := &pack.ServicesIndex{Schema: 1, Packages: []pack.IndexEntry{{
		Name: "demo", Version: "1.0.0", Os: goruntime.GOOS, Arch: goruntime.GOARCH,
		URL: "demo/demo-1.0.0.cairnpkg", Sha256: sum, SizeBytes: 10}}}
	mux.HandleFunc("/v1/market/services/index.json", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := json.Marshal(unsigned)
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("/v1/market/products/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema":1,"generatedAt":"2026-11-20T07:00:00Z","products":[]}`))
	})
	hub := httptest.NewServer(mux)
	defer hub.Close()

	for name, withKey := range map[string]bool{"未导入公钥": false, "已导入公钥": true} {
		s := newTestServer(t)
		cfg := s.Settings.Get()
		cfg.OTA.ServerURL = hub.URL
		if withKey {
			pub, _, _ := ed25519.GenerateKey(nil)
			cfg.OTA.ContentKeyID = "content-test"
			cfg.OTA.ContentPublicKey = base64.StdEncoding.EncodeToString(pub)
		}
		if err := s.Settings.Save(cfg); err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		s.MarketCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/market/catalog", nil))
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s：没有签名的清单应被拒绝（502），得到 %d: %s", name, rec.Code, rec.Body.String())
		}
	}
}
