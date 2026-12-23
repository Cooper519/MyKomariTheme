package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigAndPublicLabels(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	if _, err := loadSource(""); err == nil {
		t.Fatal("不能自动读取工作目录中的配置")
	}
	if _, err := loadSource("source.example.json"); err == nil {
		t.Fatal("示例文件不能作为真实凭证运行")
	}
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	dir := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	path := filepath.Join(dir, "source.json")
	save := func(s source) {
		t.Helper()
		b, err := json.Marshal(s)
		if err != nil || os.WriteFile(path, b, 0600) != nil {
			t.Fatal("测试配置写入失败")
		}
	}
	cfg.Labels = []label{{Name: "Edge A", Region: "West", Flag: "fr"}, {Name: "Edge B", Region: "East", RegionZH: "东区"}}
	save(cfg)
	s, err := loadSource("")
	if err != nil || s.Labels[0].RegionZH != "West" || s.Labels[0].Flag != "FR" {
		t.Fatal("凭证目录或标签解析不正确", err)
	}
	m := monitor{labels: s.Labels}
	m.observe(0, now.Add(-time.Minute), offline)
	v := m.buildView(now, s.Nodes, rows, nil)
	if v.Summary["all"].Names != "Edge A · Edge B" || v.Events[0].Node.Name != "Edge A" {
		t.Fatal("摘要和事件应共用公开别名")
	}
	srv := server{publicHost: s.PublicHost}
	srv.publish(now, v)
	body := string(srv.latest.Load().body)
	for _, term := range []string{"status.example.org", "Edge A", "Edge B", "东区", "flag-svg"} {
		if !strings.Contains(body, term) {
			t.Fatalf("缺少公开字段 %q", term)
		}
	}
	for _, term := range []string{s.Token, s.Nodes[0], s.Nodes[1], s.origin(), "demo-label", "<footer"} {
		if strings.Contains(body, term) {
			t.Fatal("展示内容超出公开范围")
		}
	}
	for _, edit := range []func(*source){
		func(s *source) { s.Token = "" },
		func(s *source) { s.Nodes = []string{"a", "a"} },
		func(s *source) { s.KomariPort = 0 },
		func(s *source) { s.PublicHost = "status.example.org/path" },
		func(s *source) { s.PublicHost = "user@status.example.org" },
		func(s *source) { s.Labels = []label{{Name: "only one"}} },
		func(s *source) { s.Labels = []label{{Name: "same"}, {Name: "same"}} },
	} {
		bad := cfg
		edit(&bad)
		save(bad)
		if _, err := loadSource(path); err == nil || strings.Contains(err.Error(), cfg.Token) {
			t.Fatal("异常配置必须拒绝，且不回显私有内容")
		}
	}
}

func TestDemoHistory(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 15, 0, time.UTC)
	recovery := now.Add(-8 * time.Hour).Truncate(time.Minute)
	records := archive{demoHistory(0, now, recovery), demoHistory(1, now, recovery)}
	rows := map[string]report{"a": demoReport(0, now), "b": demoReport(1, now)}
	var m monitor
	v := m.buildView(now, []string{"a", "b"}, rows, &records)
	if v.Summary["all"].Online != 2 || v.Cards[0].minutes != perDay-2 || v.Cards[1].minutes != perDay ||
		v.Charts[0].Empty || v.Charts[1].Empty || v.Charts[2].Empty || v.Summary["all"].RouteCount != 2 {
		t.Fatal("演示数据未覆盖双机、网络和延迟，或错误填补了缺口")
	}
}
