package health

import (
	"strings"
	"testing"
	"time"
)

func TestNewUnknownTypeFails(t *testing.T) {
	err := New("TCP")("127.0.0.1:4222", time.Second)
	if err == nil || !strings.Contains(err.Error(), "TCP") {
		t.Fatalf("无法识别的类型应失败并带上原类型，得到 %v", err)
	}
	if err := New("none")("", time.Second); err != nil {
		t.Fatalf("none 应通过，得到 %v", err)
	}
	if err := New("")("", time.Second); err != nil {
		t.Fatalf("空类型应通过，得到 %v", err)
	}
}

func TestProbeRejectsEmptyTarget(t *testing.T) {
	if err := TCP("", time.Second); err == nil {
		t.Fatal("空 TCP 目标应失败")
	}
	if err := HTTP("", time.Second); err == nil {
		t.Fatal("空 HTTP 目标应失败")
	}
}
