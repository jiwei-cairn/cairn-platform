package supervisor

import (
	"testing"
	"time"

	"github.com/jiwei-cairn/cairn-platform/internal/store"
	"github.com/jiwei-cairn/cairn-platform/internal/supervisor/health"
)

func TestParsePolicyKeepsUnknownHealthType(t *testing.T) {
	p := ParsePolicy(store.Service{HealthCheck: []byte(`{"type":"TCP","target":"127.0.0.1:4222","intervalSec":15}`)})
	if p.HealthType != "TCP" {
		t.Fatalf("无法识别的类型应原样保留，得到 %q", p.HealthType)
	}
	if p.IntervalSec != 15 {
		t.Fatalf("间隔应保留，得到 %d", p.IntervalSec)
	}
	if err := health.New(p.HealthType)("127.0.0.1:4222", time.Second); err == nil {
		t.Fatal("无法识别的类型应探测失败，而不是当成不探测")
	}

	none := ParsePolicy(store.Service{HealthCheck: []byte(`{"type":"none"}`)})
	if none.HealthType != "none" {
		t.Fatalf("none 应保持不探测，得到 %q", none.HealthType)
	}
	if err := health.New(none.HealthType)("", time.Second); err != nil {
		t.Fatalf("不探测应通过，得到 %v", err)
	}

	tcp := ParsePolicy(store.Service{HealthCheck: []byte(`{"type":"tcp","target":"127.0.0.1:4222"}`)})
	if tcp.HealthType != "tcp" || tcp.HealthTarget != "127.0.0.1:4222" {
		t.Fatalf("tcp 探测未解析: %+v", tcp)
	}
}
