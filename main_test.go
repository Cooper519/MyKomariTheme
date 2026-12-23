package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sampleReports(t *testing.T, now time.Time) (source, map[string]report) {
	t.Helper()
	cfg := source{Token: "TEST-KEY", Nodes: []string{"private-a", "private-b"}, KomariPort: 9001, PublicHost: "status.example.org"}
	row := map[string]any{"online": true, "time": now, "cpu": 3.75, "ram": 3000000000, "ram_total": 8000000000, "disk": 10, "disk_total": 100,
		"net_in": 1536, "net_out": 202, "client": "private-a", "ip": "192.0.2.111", "hostname": "internal-name",
		"token": "private-data", "uptime": 452, "process": 10123, "connections": 210, "connections_udp": 26, "load": 0.42, "load5": 0.38, "load15": 0.31,
		"swap": 0, "swap_total": 0, "net_total_up": 848848, "system": "internal-test", "uuid": "aabbccdd-0123-4567-89ef-aabbccddeeff"}
	// 模拟上游增加字段和节点，访问者不能因上游变化而获得更多数据。
	result := map[string]any{"private-a": row, "private-b": row, "unexpected-c": map[string]any{"cpu": 99.5}}
	client := http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.String() != "http://127.0.0.1:9001/api/rpc2" || req.Header.Get("Authorization") != "Bearer TEST-KEY" {
			t.Fatal("RPC 必须使用配置指定的本机请求")
		}
		var call struct {
			Method string
			Params struct{ UUIDs []string }
		}
		if json.NewDecoder(req.Body).Decode(&call) != nil || call.Method != "common:getNodesLatestStatus" || strings.Join(call.Params.UUIDs, ",") != "private-a,private-b" {
			t.Fatal("RPC 方法或双机范围不符")
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	rows, err := cfg.poll(&client)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, rows
}

func render(t *testing.T, v dashboard) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := page.Execute(&b, v); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPublicPage(t *testing.T) {
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	var m monitor
	view := m.buildView(now, cfg.Nodes, rows, nil)
	if view.Summary["all"].Online != 2 || view.Summary["all"].Connections != "420" || view.Summary["n1"].Connections != "210" {
		t.Fatal("双机在线状态错误")
	}
	var srv server
	srv.latest.Store(&snapshot{now, render(t, view)})
	for _, u := range []string{"/", "/status.css", "/status.js", "/mark.svg"} {
		for _, method := range []string{"GET", "HEAD"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, u+"?node=private-visitor", nil)
			r.Header.Set("Cookie", "test=private-cookie")
			r.Header.Set("Authorization", "Bearer private-auth")
			srv.ServeHTTP(w, r)
			if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store, no-transform") || w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Set-Cookie") != "" {
				t.Fatal(u, "响应或隔离策略错误")
			}
			body := w.Body.String()
			if method == "HEAD" && body != "" {
				t.Fatal("HEAD 不应返回正文")
			}
			for _, forbidden := range []string{"private-", "internal-name", "unexpected-c", "192.0.2.111", "848848", "10123", "8000000000", "3000000000", "internal-test", "aabbccdd", "99.5%", "127.0.0.1", "TEST-KEY", "ZgotmplZ", "/api/", "/admin"} {
				if strings.Contains(body, forbidden) {
					t.Fatal(u, "出现非公开内容或错误转义", forbidden)
				}
			}
			if u == "/" && method == "GET" {
				for _, forbidden := range []string{"Proto", "FIG.", "<footer", "Document / Scope", "ALIASES ONLY", "<style", " style=", "fonts.googleapis", "javascript:", "<script>", "undefined", "NaN"} {
					if strings.Contains(body, forbidden) {
						t.Fatal("页面存在非预期内容", forbidden)
					}
				}
				if strings.Count(body, "<script") != 1 || strings.Count(body, "<table ") != 3 || strings.Count(body, `class="u-bar `) != 48 || strings.Count(body, `data-chart=`) != 3 {
					t.Fatal("无脚本首屏结构错误")
				}
				if !view.Charts[1].Hidden || view.Charts[2].Hidden || view.Cards[0].Meters[3].Value != "—" || view.Summary["all"].P50 != "—" {
					t.Fatal("无延迟任务或未启用交换区时不可虚构值")
				}
				for _, expected := range []string{`<html lang="en">`, "Node A", "Node B", "2 / 2 Online", "3.8%", "37.5%", "10.0%", "1.5 KiB/s", "202 B/s", "184 / 26", "0.42 / 0.38 / 0.31", "7m 32s", "NODES", "TELEMETRY", "DATA MATRIX", "No ping routes available", "No status changes observed", `<noscript><meta http-equiv="refresh" content="15">`, `<script defer src="/status.js"></script>`} {
					if !strings.Contains(body, expected) {
						t.Fatal("缺少展示内容", expected)
					}
				}
			}
		}
	}
	for _, u := range []string{"/admin", "/api/clients/v2/rpc", "/api/rpc2", "/api/login", "/api/admin/client/list", "/api/public", "/terminal", "/favicon.ico", "/source.json", "/index.html", "//", "/%73tatus.js"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", u, nil))
		if w.Code != 404 {
			t.Fatal("不允许的路径", u, w.Code)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "OPTIONS", "PATCH"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, "/", nil))
		if w.Code != 404 {
			t.Fatal("仅允许读取", method)
		}
	}
	srv.latest.Store(&snapshot{now.Add(-time.Minute), []byte("old")})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "old") {
		t.Fatal("不得显示过期快照")
	}
}

func TestHTTPS(t *testing.T) {
	srv := server{publicHost: "status.example.org"}
	srv.latest.Store(&snapshot{time.Now(), []byte("page")})
	for _, path := range []string{"/", "/status.js", "/admin"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path+"?ignored=1", nil)
		req.Host = "other.invalid"
		req.Header.Set("X-Forwarded-Proto", "http")
		srv.ServeHTTP(w, req)
		if path == "/admin" {
			if w.Code != 404 || w.Header().Get("Location") != "" {
				t.Fatal("不可重定向管理路径")
			}
		} else if w.Code != 308 || w.Body.Len() != 0 || w.Header().Get("Location") != "https://status.example.org"+path {
			t.Fatal("明文请求只能跳转到本站 HTTPS，且不携带附加参数")
		}
	}
}

func TestFailures(t *testing.T) {
	now := time.Now()
	cfg, rows := sampleReports(t, now)
	var m monitor
	m.buildView(now, cfg.Nodes, rows, nil)
	a, b := rows[cfg.Nodes[0]], rows[cfg.Nodes[1]]
	*a.Online = false
	b.Updated = now.Add(-21 * time.Second)
	rows[cfg.Nodes[0]], rows[cfg.Nodes[1]] = a, b
	v := m.buildView(now, cfg.Nodes, rows, nil)
	if v.Cards[0].State != offline || v.Cards[1].State != stale || v.Summary["all"].Online != 0 || strings.Contains(string(render(t, v)), "37.5%") {
		t.Fatal("离线与采样过期应分开显示，且隐藏旧数值")
	}
	for _, c := range v.Cards {
		if c.Meters[0].Value != "—" || c.Down != "—" || c.Uptime != "—" || c.TCP != "—" || c.Load != "—" {
			t.Fatal("失联不可填零")
		}
	}
	v = m.buildView(now, cfg.Nodes, nil, nil)
	if v.Summary["all"].Online != 0 || v.Cards[0].State != unknown || v.Cards[1].State != unknown || v.Summary["all"].Down != "—" {
		t.Fatal("上游错误不能当成真实离线")
	}
	b.Updated = now
	b.RAMTotal = 0
	b.Down = nil
	b.CPU = nil
	rows[cfg.Nodes[1]] = b
	v = m.buildView(now, cfg.Nodes, rows, nil)
	if v.Cards[1].Meters[0].Value != "—" || v.Cards[1].Meters[1].Value != "—" || v.Cards[1].Down != "—" || v.Cards[1].Up != "202 B/s" {
		t.Fatal("缺失值不得替换成零或污染其他指标")
	}
}

func TestRPCError(t *testing.T) {
	for _, body := range []string{`{"jsonrpc":"2.0","id":1,"error":{"message":"TEST-KEY"}}`, `{"jsonrpc":"2.0","id":9,"result":{}}`, `broken`} {
		cfg := source{Token: "test", Nodes: []string{"a", "b"}, KomariPort: 9001}
		client := http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		if _, err := cfg.poll(&client); err == nil || strings.Contains(err.Error(), "TEST-KEY") {
			t.Fatal("异常报文处理错误")
		}
	}
}

func TestFreshnessAndEvents(t *testing.T) {
	now := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	cfg, rows := sampleReports(t, now)
	var m monitor
	view := m.buildView(now, cfg.Nodes, rows, nil)
	if len(view.Events) != 0 {
		t.Fatal("启动时不能编造上线事件")
	}
	a := rows[cfg.Nodes[0]]
	for _, tc := range []struct {
		delta time.Duration
		want  state
	}{
		{-20 * time.Second, online}, {-21 * time.Second, stale}, {6 * time.Second, stale}, {time.Second, online},
	} {
		a.Updated = now.Add(tc.delta)
		if a.status(now) != tc.want {
			t.Fatal("时间边界错误", tc.delta)
		}
	}
	m.observe(0, now.Add(5*time.Second), stale)
	m.observe(0, now.Add(10*time.Second), offline)
	m.observe(0, now.Add(15*time.Second), offline)
	m.observe(0, now.Add(20*time.Second), online)
	if len(m.events) != 3 || m.events[0].State != recovered || m.events[0].Duration != "15s" || m.events[0].At != "2026-12-23 12:00:20" {
		t.Fatal("状态切换与恢复时长错误")
	}
	m.observe(1, now.Add(25*time.Second), unknown)
	if len(m.events) != 3 {
		t.Fatal("主控缺测不等于节点断开")
	}
	m.observe(1, now.Add(30*time.Second), online)
	if m.events[0].State != online || m.events[0].Duration != "—" {
		t.Fatal("未知后恢复采集不应估算离线时长")
	}
	for i := 0; i < 40; i++ {
		m.observe(0, now.Add(time.Duration(i+31)*time.Second), []state{offline, online}[i%2])
	}
	if len(m.events) != 30 || m.events[0].State != recovered || m.events[29].State != offline {
		t.Fatal("事件环形缓冲错误")
	}
}
