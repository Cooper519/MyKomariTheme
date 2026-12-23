package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

// 同时提供两种 getRecords 结构，故意混入额外节点、地址和任务备注。
func mockHistory(t *testing.T, cfg source, now time.Time, scenario string) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var call struct {
			Method string
			Params struct {
				Type, UUID      string
				Hours, MaxCount int
				Start           *time.Time
			}
		}
		if r.Method != "POST" || r.URL.String() != cfg.origin()+"/api/rpc2" || r.Header.Get("Origin") != cfg.origin() ||
			r.Header.Get("Authorization") != "Bearer "+cfg.Token || json.NewDecoder(r.Body).Decode(&call) != nil ||
			call.Method != "common:getRecords" || call.Params.Hours != 24 || call.Params.MaxCount != recordLimit {
			t.Error("历史请求不符合回环只读约束")
		}
		id := call.Params.UUID
		if id != cfg.Nodes[0] && id != cfg.Nodes[1] {
			t.Error("请求了其他节点")
		}
		var result any
		switch call.Params.Type {
		case "load":
			if call.Params.Start == nil || call.Params.Start.Second() != 0 {
				t.Error("未对齐历史窗口起点")
			}
			rows := []map[string]any{
				{"client": id, "time": now.Add(-time.Minute), "ram": 2000000000, "ram_total": 8000000000, "cpu": 25, "net_in": 2048, "net_out": 0, "load": 0.3},
				{"client": "private-other", "time": now.Add(-time.Minute * 2), "cpu": 84.88},
				{"client": id, "time": now.Add(-time.Minute * 3), "cpu": 0, "net_in": 1024, "load": 0.1},
			}
			result = map[string]any{"records": map[string]any{id: rows, "private-other": rows}}
			if scenario == "partial" && id == cfg.Nodes[0] {
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("private-err"))}, nil
			}
		case "ping":
			records := []map[string]any{}
			tasks := []map[string]any{}
			if id == cfg.Nodes[0] && scenario != "removed" {
				tasks = append(tasks, map[string]any{
					"id": 900777, "interval": 60, "name": "private-name 192.0.2.44", "type": "icmp", "target": "internal-name", "total": 4,
					"latest": 30, "avg": 20, "min": 10, "max": 30, "loss": 25, "p50": 20, "p99": 30,
				})
				for i, v := range []int{10, 20, -1, 30} {
					records = append(records, map[string]any{"task_id": 900777, "time": now.Add(time.Duration(i-3) * time.Minute), "value": v, "client": id})
				}
				records = append(records, map[string]any{"task_id": 900777, "time": now, "value": 848848, "client": "private-other"},
					map[string]any{"task_id": 123456, "time": now, "value": 848848, "client": id})
			}
			result = map[string]any{"tasks": tasks, "records": records}
			if scenario == "broken" {
				result = map[string]any{"records": records}
			}
		default:
			t.Error("意外的记录类型")
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
}

func TestHistoryContractAndPrivacy(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	cfg, rows := sampleReports(t, now)
	var srv server
	if msg := srv.pollHistory(cfg, mockHistory(t, cfg, now, "ok")); msg != "双机历史读取正常" {
		t.Fatal(msg)
	}
	hist := srv.archive.Load()
	if len(hist[0].load) != 2 || len(hist[0].ping) != 1 || len(hist[0].ping[0].points) != 4 || len(hist[1].ping) != 0 {
		t.Fatal("历史记录没有按节点和任务过滤")
	}
	var m monitor
	view := m.buildView(now, cfg.Nodes, rows, hist)
	if view.Charts[1].Hidden || !view.Charts[2].Hidden || view.Charts[1].Empty {
		t.Fatal("有延迟时默认展示延迟图")
	}
	r := view.Cards[0].Routes[0]
	if r.RTT != "30.0 ms" || r.P95 != "29.0 ms" || r.Jitter != "10.0 ms" || r.Loss != "25.00%" || r.P50 != "20.0 ms" || r.P99 != "30.0 ms" {
		t.Fatal("丢包、分位数、抖动统计错误", r)
	}
	if view.Summary["n2"].RouteCount != 0 || view.Summary["n1"].P50 != "20" || view.Summary["all"].RTT != "30.0 ms" {
		t.Fatal("延迟汇总未按节点筛选")
	}
	s := view.Telemetry["1h"]
	if *s["n1-cpu"][57] != 0 || *s["n1-ram"][59] != 25 || s["n1-in"][58] != nil || s["n1-rtt"][59] != nil {
		t.Fatal("曲线缺测、丢包、零值未区分")
	}
	body := string(render(t, view))
	for _, bad := range []string{"private-", "900777", "8000000000", "848848", "192.0.2.", "internal-name", "icmp", "Proto", "task_id", "ram_total", "TEST-KEY", "ZgotmplZ"} {
		if strings.Contains(body, bad) {
			t.Fatal("历史或任务信息泄露", bad)
		}
	}
	if strings.Count(view.Charts[0].Lines[0].Path, "M") != 2 || !strings.Contains(body, "29.0 ms") {
		t.Fatal("无脚本曲线不应跨缺口连线，表格应包含历史统计")
	}
	old := hist[0].loadAt
	msg := srv.pollHistory(cfg, mockHistory(t, cfg, now, "partial"))
	if !strings.Contains(msg, "HTTP 503") || strings.Contains(msg, "private-") || !srv.archive.Load()[0].loadAt.Equal(old) || len(srv.archive.Load()[0].load) != 2 {
		t.Fatal("单次历史失败应保留该项缓存且不得记录上游报文")
	}
	srv.pollHistory(cfg, mockHistory(t, cfg, now, "broken"))
	if len(srv.archive.Load()[0].ping) != 1 {
		t.Fatal("结构损坏的响应不应清空缓存")
	}
	late := m.buildView(now.Add(3*time.Minute), cfg.Nodes, rows, srv.archive.Load())
	if late.Summary["all"].History != "cached" || late.Cards[0].Routes[0].RTT != "—" || late.Charts[1].Empty {
		t.Fatal("缓存可显示历史，不能显示过期 RTT")
	}
	srv.pollHistory(cfg, mockHistory(t, cfg, now, "removed"))
	if len(srv.archive.Load()[0].ping) != 0 || len(hist[0].ping) != 1 {
		t.Fatal("删除任务未生效或原缓存被原地修改")
	}
}

func TestCoverageAndSampling(t *testing.T) {
	now := time.Date(2026, 12, 23, 16, 34, 32, 0, time.UTC)
	cfg, rows := sampleReports(t, now)
	var m monitor
	var a archive
	end := now.Truncate(time.Minute).Unix()
	for i := 0; i < perDay; i++ {
		if (i >= 60 && i < 120) || (i >= 120 && i < 150) {
			continue
		}
		p := sample{at: end - 86400 + int64(i)*60, down: 1024, up: 2048, cpu: 20, ram: 25, load: 0.3}
		a[0].load = append(a[0].load, p, p)
	}
	v := m.buildView(now, cfg.Nodes, rows, &a)
	c := v.Cards[0]
	if c.minutes != 1350 || c.Coverage != "93.75%" || c.Segments[0].Count != 60 || c.Segments[0].Range != "00:34–01:34" ||
		c.Segments[1].Tone != "none" || c.Segments[1].Ratio != "—" || c.Segments[2].Ratio != "50.0%" || v.Cards[1].Coverage != "—" {
		t.Fatal("分钟去重、缺测小时或 UTC+8 分段不正确", c.minutes, c.Coverage, c.Segments[:3])
	}
	for _, w := range windows {
		if len(v.Telemetry[w.key]) != 10 || len(v.Telemetry[w.key]["n1-in"]) != int(w.duration/w.step+1) {
			t.Fatal("时间窗缺少序列或桶数错误", w.key)
		}
	}
	if *v.Telemetry["24h"]["n1-in"][0] != 1024 || v.Telemetry["24h"]["n1-in"][6] != nil {
		t.Fatal("未按真实时间降采样")
	}
	if c.PeakDown != "1.5 KiB/s" || c.PeakUp != "2.0 KiB/s" {
		t.Fatal("历史峰值统计错误")
	}
	var live ring
	for i := 0; i <= 200; i++ {
		p := sample{at: now.Unix() - int64(200-i)*5, down: 5, up: 50, cpu: 10, ram: 50}
		live.record(p)
		live.record(p)
	}
	if live.size != 201 {
		t.Fatal("重复上报不能补点")
	}
	chart := make(telemetry)
	chart.collect(now, &c, &live, a[0], nil)
	if len(chart["15m"]["n1-in"]) != 61 || *chart["15m"]["n1-in"][0] != 5 || *chart["1h"]["n1-in"][58] != 5 {
		t.Fatal("实时环与分钟历史混合时重复计权")
	}
	for i := 0; i < len(live.points); i++ {
		live.record(sample{at: now.Unix() + int64(i+1)*5})
	}
	if live.size != len(live.points) {
		t.Fatal("实时缓冲没有按天限长")
	}
}

func TestPartialReadings(t *testing.T) {
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	r := rows[cfg.Nodes[1]]
	r.Down = nil
	r.Swap = ptr(int64(2))
	r.SwapTotal = 8
	r.UDP = ptr(int64(900))
	r.CPU = ptr(123.0)
	r.RAM = ptr(int64(-1))
	r.Uptime = ptr(int64(61*86400 + 4*3600))
	rows[cfg.Nodes[1]] = r
	var m monitor
	v := m.buildView(now, cfg.Nodes, rows, nil)
	c := v.Cards[1]
	if c.TCP != "0" || c.Meters[0].Value != "—" || c.Meters[1].Value != "—" || c.Meters[3].Value != "25.0%" ||
		v.Summary["all"].Down != "—" || v.Summary["n1"].Down != "1.5 KiB/s" || v.Summary["all"].Uptime != "61d 04h" {
		t.Fatal("字段缺失、分母校验或双机汇总不正确")
	}
}

func TestPingLossAndRepresentative(t *testing.T) {
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	var m monitor
	var records archive
	records[0].pingAt = now
	records[0].ping = []probe{
		{task: pingTask{ID: 1, Total: 1, Latest: ptr(99), P50: ptr(99.0)}, points: []latency{{now.Unix() - 7200, 99}}},
		{task: pingTask{ID: 2, Total: 2, Latest: ptr(9), P50: ptr(9.0), Loss: ptr(50.0)}, points: []latency{{now.Unix() - 60, 9}, {now.Unix(), -1}}},
		{task: pingTask{ID: 3, Total: 1, Latest: ptr(0), P50: ptr(0.0), Loss: ptr(100.0)}, points: []latency{{now.Unix(), -1}}},
	}
	v := m.buildView(now, cfg.Nodes, rows, &records)
	if v.Summary["n1"].P50 != "9" || v.Charts[1].Lines[0].Name != "N1 RTT #02" || v.Charts[1].Hidden {
		t.Fatal("有近期响应的线路才应作为默认延迟曲线")
	}
	for _, row := range v.Cards[0].Routes {
		if row.RTT != "—" {
			t.Fatal("丢包或过期时不能回填上一次成功值")
		}
	}
	lost := v.Cards[0].Routes[2]
	if lost.Loss != "100.00%" || lost.P50 != "—" || lost.Jitter != "—" {
		t.Fatal("全丢包不代表零延迟")
	}
}

func TestConcurrentHistoryRead(t *testing.T) {
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	var srv server
	client := mockHistory(t, cfg, now, "ok")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 12; i++ {
			srv.pollHistory(cfg, client)
		}
	}()
	var m monitor
	for i := 0; i < 12; i++ {
		v := m.buildView(now, cfg.Nodes, rows, srv.archive.Load())
		srv.latest.Store(&snapshot{now, render(t, v)})
		if v.Summary["all"].Online != 2 {
			t.Fatal("历史轮询影响实时状态")
		}
	}
	<-done
}
